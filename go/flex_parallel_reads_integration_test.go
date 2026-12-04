// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

// flexPlan runs query and returns its rows and execution diagnostics.
func flexPlan(t *testing.T, h *sqlHarness, query string) ([]string, map[string]any) {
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
	if err := st.SetSqlQuery(h.ctx, query); err != nil {
		t.Fatal(err)
	}
	r, _, err := st.ExecuteQuery(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	rows := snowflakeReaderRows(r)
	for i, row := range rows {
		// Drop the reader's /type suffixes.
		cells := strings.Split(row, "|")
		for c, cell := range cells {
			if k := strings.LastIndex(cell, "/"); k >= 0 {
				cells[c] = cell[:k]
			}
		}
		rows[i] = strings.Join(cells, "|")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var diag map[string]any
	if err := json.Unmarshal(b, &diag); err != nil {
		t.Fatal(err)
	}
	return rows, diag
}

// With Flex, a grouped exact aggregate (TPC-H Q1's shape, including its
// date-minus-interval filter) used to run the serial aggregate, one row at a
// time (#636). It now uses the partitioned aggregate, each partition reading
// its exact row-ID directory range with the complete predicate checked on
// every row.
func TestSQLFlexPartitionedAggregate(t *testing.T) {
	h := newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "true", OptionStringQueryWorkers: "4", OptionStringQueryWorkerBudget: "4"})
	h.dropTables("it_fpa")
	t.Cleanup(func() { h.dropTables("it_fpa") })
	const n = 3*aggregatePartitionRows + 1000
	h.exec("CREATE TABLE it_fpa (id BIGINT, g INTEGER, v DECIMAL(12,2), q BIGINT, d DATE)")
	h.exec(fmt.Sprintf("INSERT INTO it_fpa SELECT i, i %% 5, CAST((i %% 1000) * 0.01 AS DECIMAL(12,2)), i %% 1000, DATE '1998-01-01' + (i %% 365) FROM generate_series(1,%d) AS s(i)", n))
	const limit = 2*aggregatePartitionRows + 77
	type group struct{ count, sum, min, max int64 }
	want := map[int64]*group{}
	for i := int64(1); i <= limit; i++ {
		// Q1's filter: d <= 1998-12-01 - 90 days = 1998-09-02, day 244.
		if i%365 > 244 {
			continue
		}
		g, cents := i%5, i%1000
		if want[g] == nil {
			want[g] = &group{min: math.MaxInt64}
		}
		w := want[g]
		w.count++
		w.sum += cents
		w.min, w.max = min(w.min, cents), max(w.max, cents)
	}
	cents := func(c int64) string { return fmt.Sprintf("%d.%02d", c/100, c%100) }
	var wantRows []string
	for g := int64(0); g < 5; g++ {
		w := want[g]
		wantRows = append(wantRows, fmt.Sprintf("%d|%d|%s|%d|%d|%d", g, w.count, cents(w.sum), w.sum, w.min, w.max))
	}
	// TPC-H Q1's shape: exact decimal sums and integer aggregates by group.
	rows, diag := flexPlan(t, h, fmt.Sprintf("SELECT g, COUNT(*), SUM(v), SUM(q), MIN(q), MAX(q) FROM it_fpa WHERE d <= DATE '1998-12-01' - INTERVAL '90' DAY AND id <= %d GROUP BY g ORDER BY g", limit))
	if strings.Join(rows, "\n") != strings.Join(wantRows, "\n") {
		t.Fatalf("Flex partitioned aggregate:\n%s\nwant:\n%s", strings.Join(rows, "\n"), strings.Join(wantRows, "\n"))
	}
	plan, _ := diag["plan"].(map[string]any)
	if plan["kind"] != "partitioned_exact" || plan["server_source_tuples"] != false || plan["client_compact_tuples"] != false {
		t.Fatalf("grouped Flex aggregate did not read exact partitions: %v", diag)
	}
	if grant, _ := diag["worker_grant"].(float64); grant < 2 {
		t.Fatalf("partitioned Flex aggregate ran on %v workers", diag["worker_grant"])
	}
}

// The partitioned aggregate's merge shards evaluate HAVING on goroutines of
// their own. When they shared the statement's cache, an OR chain (IN lists,
// as in TPC-DS Q48's ca_state IN ('CO','OH','TX')) or an untyped literal
// operand made every shard's first group write the cache at once: "fatal
// error: concurrent map writes", or groups lost to a half-built IN-list hash
// set. Each run is a new statement, so a new cache for its shards to fill. The
// 4,096 groups have 48 rows each and SUM(q) = 48g; the short list matches no
// group, the long one matches g = 0, 10, …, 310, and + '1' drops g = 0.
func TestSQLFlexPartitionedAggregateHavingInLists(t *testing.T) {
	h := newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "true", OptionStringQueryWorkers: "4", OptionStringQueryWorkerBudget: "4"})
	h.dropTables("it_fpa_having")
	t.Cleanup(func() { h.dropTables("it_fpa_having") })
	const groups, rows, runs = 4096, 3 * aggregatePartitionRows, 8
	h.exec("CREATE TABLE it_fpa_having (id BIGINT, g INTEGER, q BIGINT)")
	h.exec(fmt.Sprintf("INSERT INTO it_fpa_having SELECT i, i %% %d, i %% %d FROM generate_series(1,%d) AS s(i)", groups, groups, rows))
	var sums, wantRows []string
	for g := int64(0); g < 32*10; g += 10 {
		sums = append(sums, strconv.FormatInt(48*g, 10))
		if g > 0 {
			wantRows = append(wantRows, fmt.Sprintf("%d|%d|%d", g, rows/groups, 48*g))
		}
	}
	query := fmt.Sprintf("SELECT g, COUNT(*), SUM(q) FROM it_fpa_having GROUP BY g HAVING (COUNT(*) IN (1, 2, 3) OR SUM(q) IN (%s)) AND SUM(q) + '1' > 1 ORDER BY g", strings.Join(sums, ", "))
	for run := range runs {
		got, diag := flexPlan(t, h, query)
		if strings.Join(got, "\n") != strings.Join(wantRows, "\n") {
			t.Fatalf("run %d: Flex partitioned aggregate HAVING:\n%s\nwant:\n%s", run, strings.Join(got, "\n"), strings.Join(wantRows, "\n"))
		}
		if plan, _ := diag["plan"].(map[string]any); plan["kind"] != "partitioned_exact" {
			t.Fatalf("run %d: HAVING aggregate did not use the partitioned aggregate: %v", run, diag)
		}
	}
}

// With Flex, an eager join's large input (TPC-H Q19's lineitem) was read whole
// and serially (#636). It is now read by the parallel chunk readers, and the
// join's rows are unchanged, with NULL and duplicate keys.
func TestSQLFlexEagerJoinParallelInputs(t *testing.T) {
	h := newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "true", OptionStringQueryWorkers: "4", OptionStringQueryWorkerBudget: "4"})
	tables := []string{"it_fej_lineitem", "it_fej_part"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	var parts []string
	for p := 1; p <= 500; p++ {
		key := strconv.Itoa(p)
		if p == 500 {
			key = "NULL"
		}
		parts = append(parts, fmt.Sprintf("(%s,'B%d','C%d',%d)", key, p%5, p%4, p%50))
	}
	h.exec("CREATE TABLE it_fej_part (p_partkey BIGINT, p_brand VARCHAR, p_container VARCHAR, p_size INTEGER)")
	h.exec("INSERT INTO it_fej_part VALUES " + strings.Join(parts, ","))
	var lines []string
	for i := 1; i <= 6000; i++ {
		part := strconv.Itoa(i%520 + 1) // some keys have no part
		if i%97 == 0 {
			part = "NULL"
		}
		lines = append(lines, fmt.Sprintf("(%s,%d,%d,'%s')", part, i%50+1, i%113, []string{"AIR", "MAIL", "SHIP", "AIR REG"}[i%4]))
	}
	h.exec("CREATE TABLE it_fej_lineitem (l_partkey BIGINT, l_quantity INTEGER, l_price BIGINT, l_shipmode VARCHAR)")
	h.exec("INSERT INTO it_fej_lineitem VALUES " + strings.Join(lines, ","))
	// TPC-H Q19's shape: the join equality inside each OR branch keeps the
	// eager join, with per-table literal lists pushed into each scan.
	const query = `SELECT COUNT(*), SUM(l_price) FROM it_fej_lineitem, it_fej_part WHERE
		(p_partkey = l_partkey AND p_brand = 'B1' AND p_container IN ('C1','C2') AND l_quantity BETWEEN 1 AND 30 AND p_size BETWEEN 1 AND 40 AND l_shipmode IN ('AIR','AIR REG'))
		OR (p_partkey = l_partkey AND p_brand = 'B2' AND p_container IN ('C2','C3') AND l_quantity BETWEEN 10 AND 45 AND p_size BETWEEN 1 AND 45 AND l_shipmode IN ('AIR','AIR REG'))`
	run := func(parallel bool) ([]string, map[string]any) {
		t.Helper()
		old := snowflakeParallelDimensionRows
		snowflakeParallelDimensionRows = math.MaxInt64
		if parallel {
			snowflakeParallelDimensionRows = 1
		}
		defer func() { snowflakeParallelDimensionRows = old }()
		return flexPlan(t, h, query)
	}
	serial, serialDiag := run(false)
	parallel, diag := run(true)
	sort.Strings(serial)
	sort.Strings(parallel)
	if len(serial) != 1 || strings.HasPrefix(serial[0], "0|") || strings.Join(serial, "\n") != strings.Join(parallel, "\n") {
		t.Fatalf("parallel Flex eager join %v differs from the serial read %v", parallel, serial)
	}
	plan, _ := diag["plan"].(map[string]any)
	if kind, _ := plan["kind"].(string); kind == "parallel_streaming_star_join" || kind == "streaming_snowflake_join" {
		t.Fatalf("fixture no longer uses the eager join: %v", plan)
	}
	if g, _ := serialDiag["worker_grant"].(float64); g != 0 {
		t.Fatalf("serial baseline used %v workers", g)
	}
	if g, _ := diag["worker_grant"].(float64); g < 2 {
		t.Fatalf("eager Flex join inputs were not read in parallel: %v", diag)
	}
}

// With Flex, a partitioned aggregate's filter used to be checked on every row
// of the table's directory, and a HAVING with an uncorrelated scalar subquery
// kept the serial aggregate (TPC-DS Q44: four reads of all of store_sales for
// a sixth of it). The partitions now read the filter's complete Search
// candidates when they fit the shared budget, and HAVING filters the merged
// groups. Over the budget they read the directory, as before. Both return the
// RAM path's rows.
func TestSQLFlexPartitionedAggregateCandidates(t *testing.T) {
	h := newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "true", OptionStringQueryWorkers: "4", OptionStringQueryWorkerBudget: "4"})
	ram := newSQLHarness(t)
	h.dropTables("it_fpc")
	ram.dropTables("it_fpc_ram")
	t.Cleanup(func() { h.dropTables("it_fpc"); ram.dropTables("it_fpc_ram") })
	const n = 2*aggregatePartitionRows + 500
	for _, c := range []struct {
		h     *sqlHarness
		table string
	}{{h, "it_fpc"}, {ram, "it_fpc_ram"}} {
		c.h.exec("CREATE TABLE " + c.table + " (id BIGINT, s INTEGER, item INTEGER, v DECIMAL(7,2), a INTEGER)")
		c.h.exec(fmt.Sprintf(`INSERT INTO %s SELECT i, i %% 6, i %% 300, CAST((i %% 1000) * 0.01 - 3 AS DECIMAL(7,2)),
			CASE WHEN i %% 7 = 0 THEN NULL ELSE i END FROM generate_series(1,%d) AS g(i)`, c.table, n))
	}
	const q44 = `SELECT item, AVG(v) FROM it_fpc WHERE s = 4 GROUP BY item
		HAVING AVG(v) > 0.9 * (SELECT AVG(v) FROM it_fpc WHERE s = 4 AND a IS NULL GROUP BY s) ORDER BY item`
	want, _ := flexPlan(t, ram, strings.ReplaceAll(q44, "it_fpc", "it_fpc_ram"))
	if len(want) == 0 || len(want) >= 300 {
		t.Fatalf("RAM reference has %d groups; want some of the 300 filtered out", len(want))
	}
	check := func(candidates bool) map[string]any {
		t.Helper()
		rows, diag := flexPlan(t, h, q44)
		if strings.Join(rows, "\n") != strings.Join(want, "\n") {
			t.Fatalf("candidates=%v: Flex rows differ:\n%s\nwant:\n%s", candidates, strings.Join(rows, "\n"), strings.Join(want, "\n"))
		}
		plan, _ := diag["plan"].(map[string]any)
		if plan["kind"] != "partitioned_exact" || plan["complete_flex_candidates"] != candidates {
			t.Fatalf("candidates=%v: plan %v", candidates, plan)
		}
		// The aggregate and its HAVING subquery each read their filter's
		// candidates (a sixth of the rows), or every row of the directory.
		processed, _ := diag["processed_rows"].(float64)
		if candidates && processed > float64(n)/2 || !candidates && processed < float64(n) {
			t.Fatalf("candidates=%v: %v rows read of %d", candidates, processed, n)
		}
		return plan
	}
	// The table spans three default row-ID windows, fewer than
	// flexWindowMin, so its filter is counted whole.
	if plan := check(true); plan["candidate_window_counts"] != float64(0) || plan["candidate_windows_over_budget"] != false {
		t.Fatalf("default windows: plan %v", plan)
	}
	// A HAVING subquery that fails (more than one row) fails only where a
	// group exists, as on RAM, where the serial aggregate evaluates it.
	const many = `SELECT item, AVG(v) FROM it_fpc WHERE s = %d GROUP BY item HAVING AVG(v) > (SELECT v FROM it_fpc WHERE s = 4)`
	for _, c := range []*sqlHarness{h, ram} {
		table := map[*sqlHarness]string{h: "it_fpc", ram: "it_fpc_ram"}[c]
		c.expectRows(strings.ReplaceAll(fmt.Sprintf(many, 99), "it_fpc", table))
		c.expectError(strings.ReplaceAll(fmt.Sprintf(many, 4), "it_fpc", table), "more than one row")
	}
	shared, top := flexSharedCandidates, flexSharedCandidatesMax
	t.Cleanup(func() { flexSharedCandidates, flexSharedCandidatesMax = shared, top })

	// Seventeen windows of 8,192 row IDs (flexCandidatesOverBudget). A sixth
	// of the rows is well within the budget: one wave of windows, then the
	// exact count, and the candidates are read as before.
	windowRows := flexWindowRows
	flexWindowRows = 8192
	t.Cleanup(func() { flexWindowRows = windowRows })
	if plan := check(true); plan["candidate_window_counts"].(float64) < flexUnionWorkers || plan["candidate_windows_over_budget"] != false {
		t.Fatalf("small set in windows: plan %v", plan)
	}
	// TPC-H Q1's shape: a filter keeping nearly every row, over a lowered
	// budget. The windows prove the refusal before the complete count, and
	// the partitions read the exact directories, as a refused count makes
	// them do. Results equal RAM's.
	flexSharedCandidates = flexCandidateBudget{rows: 10_000, bytes: shared.bytes}
	flexSharedCandidatesMax = flexSharedCandidates
	const q1 = `SELECT s, SUM(v), SUM(v * (1 - v)), SUM(v * (1 - v) * (1 + v)), AVG(v), AVG(a), COUNT(*) FROM it_fpc
		WHERE item <= 296 GROUP BY s ORDER BY s`
	q1Want, _ := flexPlan(t, ram, strings.ReplaceAll(q1, "it_fpc", "it_fpc_ram"))
	rows, diag := flexPlan(t, h, q1)
	if strings.Join(rows, "\n") != strings.Join(q1Want, "\n") {
		t.Fatalf("broad filter: Flex rows differ:\n%s\nwant:\n%s", strings.Join(rows, "\n"), strings.Join(q1Want, "\n"))
	}
	plan, _ := diag["plan"].(map[string]any)
	if plan["kind"] != "partitioned_exact" || plan["complete_flex_candidates"] != false || plan["candidate_windows_over_budget"] != true {
		t.Fatalf("broad filter: plan %v (diagnostics %v)", plan, diag)
	}
	if counted := plan["candidate_window_counts"].(float64); counted < 1 || counted >= 17 {
		t.Fatalf("broad filter: %v windows counted to prove the refusal, want fewer than all 17", counted)
	}
	if processed, _ := diag["processed_rows"].(float64); processed < float64(n) {
		t.Fatalf("broad filter: %v rows read of %d", processed, n)
	}
	flexWindowRows = windowRows

	// The complete count still refuses a set over the budget by itself.
	flexSharedCandidates = flexCandidateBudget{rows: 100, bytes: shared.bytes}
	flexSharedCandidatesMax = flexSharedCandidates
	if plan := check(false); plan["candidate_window_counts"] != float64(0) {
		t.Fatalf("whole count: plan %v", plan)
	}
}
