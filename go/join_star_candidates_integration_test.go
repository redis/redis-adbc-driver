// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

// With Flex, a snowflake's selective fact filter (lineitem's ship dates) and
// its orders branch's sub-fact filter discover their complete Search
// candidates once and split them across parallel workers
// (sharedFlexCandidates). Results match the eager join over the same
// snapshot, with NULL and duplicate keys. A broad fact filter over lowered
// budgets (TPC-H Q3's ship dates keep half of lineitem) is refused by row-ID
// windows before the shared fetch, and the fact reads exact-directory ranges.
// After an UPDATE and a DELETE the overlay's filters are not pushed to
// Search, so it keeps its existing plan; both plans still agree.
func TestSQLFlexSnowflakeSharedCandidates(t *testing.T) {
	h := newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "true", OptionStringQueryWorkers: "4", OptionStringQueryWorkerBudget: "4"})
	tables := []string{"it_fsc_lineitem", "it_fsc_orders", "it_fsc_customer"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	// One statement per table: a single published segment, plus the newer
	// one the UPDATE below adds.
	insert := func(table string, n int, row func(int) string) {
		var rows []string
		for i := 1; i <= n; i++ {
			rows = append(rows, row(i))
		}
		h.exec("INSERT INTO " + table + " VALUES " + strings.Join(rows, ","))
	}
	h.exec("CREATE TABLE it_fsc_customer (c_custkey BIGINT, c_nationkey INTEGER)")
	insert("it_fsc_customer", 300, func(c int) string {
		if c == 300 {
			return "(300,NULL)"
		}
		return fmt.Sprintf("(%d,%d)", c, c%7)
	})
	h.exec("CREATE TABLE it_fsc_orders (o_orderkey BIGINT, o_custkey BIGINT, o_orderdate DATE)")
	insert("it_fsc_orders", 2500, func(o int) string {
		cust := fmt.Sprint(o%301 + 1)
		if o%37 == 0 {
			cust = "NULL"
		}
		key := o
		if o%500 == 0 {
			key = 7 // duplicate order keys
		}
		return fmt.Sprintf("(%d,%s,'1994-%02d-%02d')", key, cust, o%12+1, o%28+1)
	})
	h.exec("CREATE TABLE it_fsc_lineitem (l_orderkey BIGINT, l_suppkey BIGINT, l_price BIGINT, l_shipdate DATE)")
	insert("it_fsc_lineitem", 6000, func(i int) string {
		order := fmt.Sprint(i%2600 + 1)
		if i%61 == 0 {
			order = "NULL"
		}
		return fmt.Sprintf("(%s,%d,%d,'1995-%02d-%02d')", order, i%62+1, i%113, i%12+1, i%28+1)
	})
	const query = `SELECT c_nationkey, COUNT(*), SUM(l_price) FROM it_fsc_lineitem, it_fsc_orders, it_fsc_customer
		WHERE l_orderkey = o_orderkey AND o_custkey = c_custkey
		AND l_shipdate BETWEEN DATE '1995-03-01' AND DATE '1995-06-30' AND o_orderdate >= DATE '1994-04-01'
		GROUP BY c_nationkey ORDER BY c_nationkey`
	run := func(query string, snowflake bool) ([]string, map[string]any) {
		t.Helper()
		oldFact, oldDim := snowflakeMinFactRows, snowflakeParallelDimensionRows
		snowflakeMinFactRows, snowflakeParallelDimensionRows = math.MaxInt64, math.MaxInt64
		if snowflake {
			snowflakeMinFactRows, snowflakeParallelDimensionRows = 1, 1
		}
		defer func() { snowflakeMinFactRows, snowflakeParallelDimensionRows = oldFact, oldDim }()
		path := filepath.Join(t.TempDir(), "plan.json")
		st, err := h.conn.NewStatement(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close(h.ctx)
		if err := st.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, path); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSqlQuery(h.ctx, query); err != nil {
			t.Fatal(err)
		}
		r, _, err := st.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		rows := snowflakeReaderRows(r)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var sample map[string]any
		if err := json.Unmarshal(b, &sample); err != nil {
			t.Fatal(err)
		}
		return rows, sample
	}
	planOf := func(sample map[string]any) map[string]any {
		plan, _ := sample["plan"].(map[string]any)
		return plan
	}
	sameSample := func(label, query string) map[string]any {
		t.Helper()
		eager, eagerSample := run(query, false)
		streamed, sample := run(query, true)
		if eagerPlan := planOf(eagerSample); eagerPlan["complete_flex_candidates"] == true {
			t.Fatalf("%s: eager baseline used shared candidates: %v", label, eagerPlan)
		}
		sort.Strings(eager)
		sort.Strings(streamed)
		if len(eager) == 0 || strings.Join(eager, "\n") != strings.Join(streamed, "\n") {
			t.Fatalf("%s: snowflake differs from eager join:\n%s\nwant:\n%s", label, strings.Join(streamed, "\n"), strings.Join(eager, "\n"))
		}
		return sample
	}
	same := func(label string) map[string]any { return planOf(sameSample(label, query)) }
	if plan := same("published"); plan["kind"] != "parallel_streaming_star_join" || plan["complete_flex_candidates"] != true || plan["snowflake"] != true {
		t.Fatalf("selective Flex snowflake fact did not split shared candidates: %v", plan)
	}

	// Six windows of 1,000 row IDs, and budgets in production's order: the
	// scan budget within the shared one (flexReaderPlan's over). Half of
	// lineitem, 3,000 rows, is over the 1,000-row shared budget; about three
	// windows prove it, without the fetch of 1,000 keys.
	windowRows, scan, shared, top := flexWindowRows, flexScanCandidates, flexSharedCandidates, flexSharedCandidatesMax
	t.Cleanup(func() {
		flexWindowRows, flexScanCandidates, flexSharedCandidates, flexSharedCandidatesMax = windowRows, scan, shared, top
	})
	flexWindowRows = 1000
	flexScanCandidates = flexCandidateBudget{rows: 500, bytes: scan.bytes}
	flexSharedCandidates = flexCandidateBudget{rows: 1000, bytes: shared.bytes}
	flexSharedCandidatesMax = flexSharedCandidates
	// Without an orders filter, orders' 2,500 keys exceed an unfiltered
	// dimension's 1,000-key demand, so the fact's Search filter is the ship
	// dates alone, as at SF1 (Q3's 727,000 orders exceed any key demand). A
	// key union would keep the exact count (flexWindowUnion).
	broad := strings.Replace(query, "l_shipdate BETWEEN DATE '1995-03-01' AND DATE '1995-06-30'", "l_shipdate >= DATE '1995-07-01'", 1)
	broad = strings.Replace(broad, " AND o_orderdate >= DATE '1994-04-01'", "", 1)
	if strings.Contains(broad, "BETWEEN") || strings.Contains(broad, "o_orderdate") {
		t.Fatal("fixture: the broad query keeps a selective filter")
	}
	sample := sameSample("broad", broad)
	plan := planOf(sample)
	if plan["kind"] != "parallel_streaming_star_join" || plan["exact_directory_ranges"] != true || plan["complete_flex_candidates"] == true {
		t.Fatalf("broad Flex snowflake fact did not read exact directories: %v", plan)
	}
	if refusals, counted := sample["flex_window_refusals"].(float64), sample["flex_window_counts"].(float64); refusals < 1 || counted < 2 || counted >= 6 {
		t.Fatalf("broad fact: %v window refusals after %v windows, want one before all 6", refusals, counted)
	}
	flexWindowRows, flexScanCandidates, flexSharedCandidates, flexSharedCandidatesMax = windowRows, scan, shared, top

	h.exec("UPDATE it_fsc_lineitem SET l_price = l_price + 1000 WHERE l_suppkey % 10 = 0")
	h.exec("DELETE FROM it_fsc_lineitem WHERE l_suppkey % 10 = 1")
	same("overlay")
}

// With Flex, a parallel star reader whose complete candidates exceed Search's
// result limit, as SSB SF1 Q3.1's 1.23M lineorder rows exceed 1,000,000
// (issue #801), reads them as batches of the supplier demand's key union
// instead of every fact row. The limits are scaled down 1,000× here, in the
// production order (flexSharedSplitFor). ASIA's 1,400 candidates, spread over
// 100 suppliers, are read as batches that each fit the limit, without first
// evaluating the whole demand. EUROPE's 1,500 fit the split budget, but one
// supplier holds 1,100 of them, so its batch exceeds the limit and the reader
// falls back to the exact directory. Both results equal the rows computed
// here, with NULL and missing supplier keys.
func TestSQLFlexStarSplitsCandidatesOverResultLimit(t *testing.T) {
	limit, scan, shared, top, split := flexSearchResultLimit, flexScanCandidates, flexSharedCandidates, flexSharedCandidatesMax, flexSharedCandidatesSplitMax
	flexSearchResultLimit = 1000
	flexScanCandidates = flexCandidateBudget{rows: 131, bytes: scan.bytes}
	flexSharedCandidates = flexCandidateBudget{rows: 1000, bytes: shared.bytes}
	flexSharedCandidatesMax = flexSharedCandidates
	flexSharedCandidatesSplitMax = flexCandidateBudget{rows: 2000, bytes: shared.bytes}
	t.Cleanup(func() {
		flexSearchResultLimit, flexScanCandidates, flexSharedCandidates, flexSharedCandidatesMax, flexSharedCandidatesSplitMax = limit, scan, shared, top, split
	})
	h := newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "true", OptionStringQueryWorkers: "4", OptionStringQueryWorkerBudget: "4"})
	// An index created as before TAG key mirrors (keyTagMirrors), as an older
	// driver's is: the key demand stays a NUMERIC union, whose batches this
	// test covers. TestSQLFlexTagKeyMirror covers mirrored indexes.
	defer func(v bool) { keyTagMirrors = v }(keyTagMirrors)
	keyTagMirrors = false
	tables := []string{"it_fsr_lineorder", "it_fsr_date", "it_fsr_supplier"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	insert := func(table string, rows []string) {
		h.exec("INSERT INTO " + table + " VALUES " + strings.Join(rows, ","))
	}
	var rows []string
	for d := 1; d <= 70; d++ {
		rows = append(rows, fmt.Sprintf("(%d,%d)", d, 1992+d%7))
	}
	h.exec("CREATE TABLE it_fsr_date (d_datekey INTEGER, d_year INTEGER)")
	insert("it_fsr_date", rows)
	const suppliers = 500
	regions := []string{"AFRICA", "AMERICA", "ASIA", "EUROPE", "MIDDLE EAST"}
	rows = nil
	for s := 1; s <= suppliers; s++ {
		rows = append(rows, fmt.Sprintf("(%d,'%s')", s, regions[s%5]))
	}
	h.exec("CREATE TABLE it_fsr_supplier (s_suppkey BIGINT, s_region VARCHAR)")
	insert("it_fsr_supplier", rows)
	type fact struct{ date, supp, revenue int } // supp 0: NULL
	var facts []fact
	add := func(supp, n int) {
		for range n {
			i := len(facts)
			facts = append(facts, fact{date: i%70 + 1, supp: supp, revenue: i % 997})
		}
	}
	for s := 1; s <= suppliers; s++ {
		switch regions[s%5] {
		case "ASIA":
			add(s, 14)
		default:
			add(s, 4)
		}
	}
	add(3, 1100) // a EUROPE supplier
	add(0, 50)
	add(suppliers+1, 50) // no such supplier
	rows = nil
	for _, f := range facts {
		supp := "NULL"
		if f.supp != 0 {
			supp = fmt.Sprint(f.supp)
		}
		rows = append(rows, fmt.Sprintf("(%d,%s,%d)", f.date, supp, f.revenue))
	}
	// One statement: a single published segment, whose filter is pushed to
	// Search.
	h.exec("CREATE TABLE it_fsr_lineorder (lo_orderdate INTEGER, lo_suppkey BIGINT, lo_revenue BIGINT)")
	insert("it_fsr_lineorder", rows)
	expect := func(region string) (string, int) {
		count, sum := map[int]int{}, map[int]int{}
		total := 0
		for _, f := range facts {
			if f.supp == 0 || f.supp > suppliers || regions[f.supp%5] != region {
				continue
			}
			y := 1992 + f.date%7
			count[y]++
			sum[y] += f.revenue
			total++
		}
		var out []string
		for y := 1992; y <= 1998; y++ {
			out = append(out, fmt.Sprintf("%d/int32|%d/int64|%d/decimal(38, 0)", y, count[y], sum[y]))
		}
		return strings.Join(out, "\n"), total
	}

	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Statements run on the connection's execution pool: hook a fresh one and
	// leave it idle, so every execution below reuses it.
	impl := st.(*statementImpl).conn
	hook := &searchQueryHook{}
	addTestHook(impl.store.client, hook)
	pool := impl.newExecutionPool(impl.timeouts)
	addTestHook(pool.client, hook)
	impl.store.idleExecution = pool
	if err := st.Close(h.ctx); err != nil {
		t.Fatal(err)
	}
	term := regexp.MustCompile(`@lo_suppkey:\[(\d+) (\d+)\]`)
	run := func(region string) (map[string]any, [][]string) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "plan.json")
		st, err := h.conn.NewStatement(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close(h.ctx)
		if err := st.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, path); err != nil {
			t.Fatal(err)
		}
		if err := st.SetSqlQuery(h.ctx, `SELECT d_year, COUNT(*), SUM(lo_revenue) FROM it_fsr_lineorder, it_fsr_date, it_fsr_supplier
			WHERE lo_orderdate = d_datekey AND lo_suppkey = s_suppkey AND s_region = '`+region+`'
			GROUP BY d_year ORDER BY d_year`); err != nil {
			t.Fatal(err)
		}
		hook.take()
		r, _, err := st.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Join(snowflakeReaderRows(r), "\n")
		if want, n := expect(region); got != want || n <= flexSearchResultLimit || int64(n) > flexSharedCandidatesSplitMax.rows {
			t.Fatalf("%s (%d candidates): got\n%s\nwant\n%s", region, n, got, want)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var sample map[string]any
		if err := json.Unmarshal(b, &sample); err != nil {
			t.Fatal(err)
		}
		plan, _ := sample["plan"].(map[string]any)
		// The fact queries, each as its supplier keys.
		var keys [][]string
		for _, q := range hook.take() {
			if !strings.Contains(q, "@lo_suppkey:") {
				continue
			}
			var ks []string
			for _, m := range term.FindAllStringSubmatch(q, -1) {
				if m[1] != m[2] {
					t.Fatalf("%s: supplier range %s: %.300s", region, m[0], q)
				}
				ks = append(ks, m[1])
			}
			keys = append(keys, ks)
		}
		return plan, keys
	}
	// batches are the fact queries of fewer than all 100 supplier keys, and
	// whole those of all of them. Between them, the batches hold each key
	// once: none is read twice.
	batches := func(region string, keys [][]string) (n, whole int) {
		t.Helper()
		in := map[string]int{}
		for _, ks := range keys {
			if len(ks) == suppliers/5 {
				whole++
				continue
			}
			n++
			for _, k := range ks {
				in[k]++
			}
		}
		for s := 1; n > 0 && s <= suppliers; s++ {
			want := 0
			if regions[s%5] == region {
				want = 1
			}
			if in[fmt.Sprint(s)] != want {
				t.Fatalf("%s: supplier %d in %d batches, want %d; queries %v", region, s, in[fmt.Sprint(s)], want, keys)
			}
		}
		return n, whole
	}
	plan, keys := run("ASIA")
	if plan["kind"] != "parallel_streaming_star_join" || plan["complete_flex_candidates"] != true {
		var lens []int
		for _, ks := range keys {
			lens = append(lens, len(ks))
		}
		t.Fatalf("ASIA did not read split candidates: %v; %d fact queries of %v keys", plan, len(keys), lens)
	}
	// The batches are the first evaluation: the whole demand is not
	// evaluated, then refused.
	if n, whole := batches("ASIA", keys); n < 2 || whole != 0 {
		t.Fatalf("ASIA read %d batches and %d whole demands; queries %v", n, whole, keys)
	}
	// After the refused batches, the whole demand is counted once, over
	// flexSharedFor, and the batches are not read again.
	plan, keys = run("EUROPE")
	if plan["kind"] != "parallel_streaming_star_join" || plan["complete_flex_candidates"] == true {
		t.Fatalf("EUROPE's batch over the limit kept its candidates: %v", plan)
	}
	if n, whole := batches("EUROPE", keys); n < 2 || whole != 1 {
		t.Fatalf("EUROPE read %d batches and %d whole demands; queries %v", n, whole, keys)
	}
}
