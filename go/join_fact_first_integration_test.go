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
	type result struct {
		rows      []string
		plan      map[string]any
		processed float64
	}
	run := func(sql string, streamed bool, firstRows int64) result {
		t.Helper()
		oldFact, oldDim, oldFirst := snowflakeMinFactRows, snowflakeParallelDimensionRows, factFirstRows
		snowflakeMinFactRows, snowflakeParallelDimensionRows, factFirstRows = math.MaxInt64, math.MaxInt64, firstRows
		if streamed {
			// The parallel dimension reader too, as for 250,000 customers.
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
		return result{rows: rows, plan: plan, processed: processed}
	}
	for name, q := range queries {
		t.Run(name, func(t *testing.T) {
			limit := factFirstRows
			if q.fact < 0 {
				limit = 64
			}
			eager := run(q.sql, false, limit)
			before := run(q.sql, true, -1)
			got := run(q.sql, true, limit)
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

// keyList is "lo, lo+1, …, hi".
func keyList(lo, hi int) string {
	keys := make([]string, 0, hi-lo+1)
	for k := lo; k <= hi; k++ {
		keys = append(keys, fmt.Sprint(k))
	}
	return strings.Join(keys, ", ")
}
