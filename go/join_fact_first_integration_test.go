// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

// A streamed star or snowflake join whose fact is filtered to a few rows by a
// key set reads the fact first and only its keys' dimension rows
// (readFactFirst, factKeyDemand). Before, it read every dimension row first:
// 250,000 customers for a 100-row orders fact on RAM. Each query's rows must
// match the eager join's and the streamed plan's without the fact-first read,
// with duplicate and missing dimension keys, NULL fact and dimension keys,
// LEFT JOIN NULL extension, a grouped (star) aggregate, a snowflake branch
// and an empty fact. A fact whose key set matches more rows than the limit,
// or a filter that is no key set, keeps the streamed plan.
func TestSQLStreamedJoinSmallKeyedFactReadsFirst(t *testing.T) {
	h := newSQLHarness(t)
	if h.isFlex() {
		t.Skip("Flex keeps the streamed plan: the fact-first read is RAM only")
	}
	tables := []string{"it_ff_orders", "it_ff_customers", "it_ff_nation"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	insert := func(table string, n int, row func(int) string) {
		var rows []string
		for i := 1; i <= n; i++ {
			rows = append(rows, row(i))
		}
		h.exec("INSERT INTO " + table + " VALUES " + strings.Join(rows, ","))
	}
	h.exec("CREATE TABLE it_ff_nation (n_key INTEGER, n_name VARCHAR)")
	insert("it_ff_nation", 10, func(i int) string { return fmt.Sprintf("(%d,'N%d')", i-1, i-1) })
	// 400 customers: cid 1..398, a second row for cid 7 and one NULL cid.
	// Customers 399 and up have none, so their orders find no match.
	const customers = 400
	h.exec("CREATE TABLE it_ff_customers (cid BIGINT, name VARCHAR, c_nation INTEGER)")
	insert("it_ff_customers", customers, func(c int) string {
		switch c {
		case 399:
			return "(7,'C7b',3)"
		case 400:
			return "(NULL,'CNULL',1)"
		}
		nation := fmt.Sprint(c % 10)
		if c%97 == 0 {
			nation = "NULL"
		}
		return fmt.Sprintf("(%d,'C%d',%s)", c, c, nation)
	})
	h.exec("CREATE TABLE it_ff_orders (id BIGINT, cust BIGINT)")
	insert("it_ff_orders", 3000, func(o int) string {
		cust := fmt.Sprint(o%450 + 1)
		if o%50 == 0 {
			cust = "NULL"
		}
		return fmt.Sprintf("(%d,%s)", o, cust)
	})

	// 6 and 456 order from cid 7 (two rows), 50 and 100 have NULL cust, 399
	// and 849 order from customers 400 and 400 (none), 5000 does not exist.
	ids := "3, 6, 50, 100, 194, 399, 456, 849, 1200, 2999, 5000"
	queries := map[string]struct {
		sql  string
		fact int64 // fact rows read first; -1: the streamed plan
	}{
		"inner": {`SELECT o.id, c.name FROM it_ff_orders o JOIN it_ff_customers c ON o.cust = c.cid WHERE o.id IN (` + ids + `)`, 10},
		"left":  {`SELECT o.id, o.cust, c.name FROM it_ff_orders o LEFT JOIN it_ff_customers c ON o.cust = c.cid WHERE o.id IN (` + ids + `)`, 10},
		"star": {`SELECT c.c_nation, COUNT(*), SUM(o.id) FROM it_ff_orders o JOIN it_ff_customers c ON o.cust = c.cid
			WHERE o.id IN (` + ids + `) GROUP BY c.c_nation ORDER BY c.c_nation`, 10},
		"snowflake": {`SELECT o.id, c.name, n.n_name FROM it_ff_orders o JOIN it_ff_customers c ON o.cust = c.cid
			JOIN it_ff_nation n ON c.c_nation = n.n_key WHERE o.id IN (` + ids + `)`, 10},
		"equality": {`SELECT o.id, c.name FROM it_ff_orders o JOIN it_ff_customers c ON o.cust = c.cid WHERE o.id = 456`, 1},
		"empty":    {`SELECT o.id, c.name FROM it_ff_orders o JOIN it_ff_customers c ON o.cust = c.cid WHERE o.id IN (5000, 5001)`, 0},
		// 40 customers' keys select about 260 orders, over the lowered limit.
		"over limit": {`SELECT o.id, c.name FROM it_ff_orders o JOIN it_ff_customers c ON o.cust = c.cid WHERE o.cust IN (` + keyList(1, 40) + `)`, -1},
		"no key set": {`SELECT o.id, c.name FROM it_ff_orders o JOIN it_ff_customers c ON o.cust = c.cid WHERE o.id < 20`, -1},
	}
	for name, q := range queries {
		t.Run(name, func(t *testing.T) {
			limit := factFirstRows
			if q.fact < 0 {
				limit = 64
			}
			eager := runFactFirst(t, h, q.sql, false, limit)
			before := runFactFirst(t, h, q.sql, true, -1)
			got := runFactFirst(t, h, q.sql, true, limit)
			if kind, _ := before.plan["kind"].(string); !strings.Contains(kind, "streaming") {
				t.Fatalf("streamed baseline planned %v", before.plan)
			}
			if q.fact != 0 && len(eager.rows) == 0 {
				t.Fatal("fixture query returned no rows")
			}
			if !reflect.DeepEqual(before.rows, eager.rows) {
				t.Fatalf("streamed baseline %v\neager %v", before.rows, eager.rows)
			}
			if !reflect.DeepEqual(got.rows, eager.rows) {
				t.Fatalf("got %v\nwant %v", got.rows, eager.rows)
			}
			t.Logf("plan %v; processed %v rows, %v before", got.plan, got.processed, before.processed)
			first, read := got.plan["fact_first_rows"].(float64)
			if q.fact < 0 {
				if read || !reflect.DeepEqual(got.plan, before.plan) {
					t.Fatalf("plan %v, want the streamed plan %v", got.plan, before.plan)
				}
				return
			}
			if !read || int64(first) != q.fact {
				t.Fatalf("plan %v, want %d fact rows read first", got.plan, q.fact)
			}
			// The streamed plan reads every customer; the fact-first read reads
			// the fact's rows and its keys' customers (and their nations).
			if before.processed < customers || got.processed >= customers/4 {
				t.Fatalf("processed %v rows, %v before; plan %v", got.processed, before.processed, got.plan)
			}
		})
	}
}

// factFirstResult is one run of runFactFirst: its sorted rows, and its
// execution diagnostics' plan and processed rows.
type factFirstResult struct {
	rows      []string
	plan      map[string]any
	processed float64
}

// runFactFirst runs sql eagerly, or streamed (with the parallel dimension
// reader, as for 250,000 customers), with factFirstRows set to firstRows.
func runFactFirst(t *testing.T, h *sqlHarness, sql string, streamed bool, firstRows int64) factFirstResult {
	t.Helper()
	oldFact, oldDim, oldFirst := snowflakeMinFactRows, snowflakeParallelDimensionRows, factFirstRows
	snowflakeMinFactRows, snowflakeParallelDimensionRows, factFirstRows = math.MaxInt64, math.MaxInt64, firstRows
	if streamed {
		snowflakeMinFactRows, snowflakeParallelDimensionRows = 1, 1
	}
	defer func() {
		snowflakeMinFactRows, snowflakeParallelDimensionRows, factFirstRows = oldFact, oldDim, oldFirst
	}()
	path := filepath.Join(t.TempDir(), "plan.json")
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	if err := st.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, path); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSqlQuery(h.ctx, sql); err != nil {
		t.Fatal(err)
	}
	r, _, err := st.ExecuteQuery(h.ctx)
	if err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	rows := snowflakeReaderRows(r)
	sort.Strings(rows)
	d := readDiagnostics(t, path)
	plan, _ := d["plan"].(map[string]any)
	processed, _ := d["processed_rows"].(float64)
	return factFirstResult{rows: rows, plan: plan, processed: processed}
}

// keyList is "lo, lo+1, …, hi".
func keyList(lo, hi int) string {
	keys := make([]string, 0, hi-lo+1)
	for k := lo; k <= hi; k++ {
		keys = append(keys, fmt.Sprint(k))
	}
	return strings.Join(keys, ", ")
}

// A keyed fact whose keys are more than a key demand holds (maxUnionTerms)
// filters a dimension whose join column has a TAG key mirror by a long union
// of them, as long as a literal IN list on it may be (keyUnionLimit): here
// 1,500 keys for 12,001 customers. The fact's own long IN list is pushed the
// same way (#677), and it may hold factFirstLimit rows for those keys. Keys
// past the dimension's limit leave it unfiltered: the fact is still read
// first, and the dimension read whole. Each result must match the eager
// join's and the streamed plan's without the fact-first read.
func TestSQLStreamedJoinLongFactKeys(t *testing.T) {
	h := newSQLHarness(t)
	if h.isFlex() {
		t.Skip("Flex keeps the streamed plan: the fact-first read is RAM only")
	}
	tables := []string{"it_ffl_orders", "it_ffl_customers"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	const customers, orders, spread = 12000, 30000, 12500
	h.exec(fmt.Sprintf(`CREATE TABLE it_ffl_customers AS SELECT CASE WHEN g = %d THEN NULL ELSE g END AS cid,
		'C' || g AS name FROM generate_series(1, %d) AS s(g)`, customers, customers))
	h.exec("INSERT INTO it_ffl_customers VALUES (7, 'C7b')")
	// Orders of customers past 12,000 find none; every 50th has no customer.
	h.exec(fmt.Sprintf(`CREATE TABLE it_ffl_orders AS SELECT g AS id,
		CASE WHEN g %% 50 = 0 THEN NULL ELSE (g * 7) %% %d + 1 END AS cust FROM generate_series(1, %d) AS s(g)`, spread, orders))
	limit := keyTagUnionLimit(customers + 1)
	if limit <= maxUnionTerms || limit >= 2000 {
		t.Fatalf("12,001 customers admit %d keys, want between %d and 2,000", limit, maxUnionTerms)
	}
	// ids 11, 22, …: their customers 77i % 12,500 + 1 are distinct.
	ids := func(n int) string {
		keys := make([]string, 0, n+2)
		for i := 1; i <= n; i++ {
			keys = append(keys, fmt.Sprint(11*i))
		}
		return strings.Join(append(keys, fmt.Sprint(orders+1), fmt.Sprint(orders+2)), ", ")
	}
	custs := map[int]bool{}
	var custList []string
	for i := 1; len(custList) < 1100; i++ {
		c := (13*i)%spread + 1
		if !custs[c] {
			custs[c] = true
			custList = append(custList, fmt.Sprint(c))
		}
	}
	custOrders := 0
	for g := 1; g <= orders; g++ {
		if g%50 != 0 && custs[(g*7)%spread+1] {
			custOrders++
		}
	}
	join := `SELECT o.id, o.cust, c.name FROM it_ffl_orders o JOIN it_ffl_customers c ON o.cust = c.cid WHERE `
	for name, q := range map[string]struct {
		sql    string
		fact   int64
		keyed  float64
		narrow bool // the dimension read only its keys' rows
	}{
		"long":       {join + `o.id IN (` + ids(1300) + `)`, 1300, 1, true},
		"left":       {strings.Replace(join, " JOIN ", " LEFT JOIN ", 1) + `o.id IN (` + ids(1300) + `)`, 1300, 1, true},
		"customers":  {join + `o.cust IN (` + strings.Join(custList, ", ") + `)`, int64(custOrders), 1, true},
		"over limit": {join + `o.id IN (` + ids(2000) + `)`, 2000, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			eager := runFactFirst(t, h, q.sql, false, factFirstRows)
			before := runFactFirst(t, h, q.sql, true, -1)
			got := runFactFirst(t, h, q.sql, true, factFirstRows)
			if len(eager.rows) == 0 {
				t.Fatal("fixture query returned no rows")
			}
			if !reflect.DeepEqual(before.rows, eager.rows) {
				t.Fatalf("streamed baseline differs from the eager join (%d, %d rows)", len(before.rows), len(eager.rows))
			}
			if !reflect.DeepEqual(got.rows, eager.rows) {
				t.Fatalf("got %d rows, want the eager join's %d", len(got.rows), len(eager.rows))
			}
			t.Logf("plan %v; processed %v rows, %v before", got.plan, got.processed, before.processed)
			first, _ := got.plan["fact_first_rows"].(float64)
			keyed, _ := got.plan["fact_keyed_dimensions"].(float64)
			if int64(first) != q.fact || keyed != q.keyed {
				t.Fatalf("plan %v, want %d fact rows read first and %v keyed dimensions", got.plan, q.fact, q.keyed)
			}
			if before.processed < customers {
				t.Fatalf("streamed baseline processed %v rows, want every customer", before.processed)
			}
			if narrow := got.processed < float64(customers)/2; narrow != q.narrow {
				t.Fatalf("processed %v rows, %v before; want the dimension's keys only: %v", got.processed, before.processed, q.narrow)
			}
		})
	}
}
