// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"fmt"
	"strings"
	"testing"
)

// TPC-DS Q95's shape: a WITH query pairing each order's lines with those of
// its other warehouses, read only by two IN subqueries. It is materialized
// without its duplicate rows (most of them), in RAM and Flex modes, and the
// result is unchanged.
func TestSQLSetOnlyCTEMaterializesDistinctRows(t *testing.T) {
	type line struct{ o, w, v int }
	var lines []line
	var values []string
	for o := 1; o <= 300; o++ {
		for l := 0; l < o%7+1; l++ {
			w := (o*l + l) % 4 // some orders keep one warehouse
			if o%5 == 0 {
				w = 1
			}
			lines = append(lines, line{o, w, o*10 + l})
			values = append(values, fmt.Sprintf("(%d,%d,%d)", o, w, o*10+l))
		}
	}
	var returns []string
	returned := map[int]bool{}
	for o := 3; o <= 300; o += 3 {
		returns = append(returns, fmt.Sprintf("(%d)", o))
		returned[o] = true
	}
	warehouses := map[int]map[int]bool{}
	for _, l := range lines {
		if warehouses[l.o] == nil {
			warehouses[l.o] = map[int]bool{}
		}
		warehouses[l.o][l.w] = true
	}
	orders, sum := map[int]bool{}, 0
	for _, l := range lines {
		if len(warehouses[l.o]) > 1 && returned[l.o] {
			orders[l.o] = true
			sum += l.v
		}
	}
	want := fmt.Sprintf("%d|%d", len(orders), sum)
	for _, flex := range []bool{false, true} {
		opts := map[string]string{}
		if flex {
			opts[OptionStringFlex] = "true"
		}
		h := newSQLHarnessWithOptions(t, opts)
		ws, wr := fmt.Sprintf("it_scte_ws_%v", flex), fmt.Sprintf("it_scte_wr_%v", flex)
		h.dropTables(ws, wr)
		t.Cleanup(func() { h.dropTables(ws, wr) })
		h.exec("CREATE TABLE " + ws + " (o BIGINT, w INTEGER, v BIGINT)")
		h.exec("INSERT INTO " + ws + " VALUES " + strings.Join(values, ","))
		h.exec("CREATE TABLE " + wr + " (r_o BIGINT)")
		h.exec("INSERT INTO " + wr + " VALUES " + strings.Join(returns, ","))
		q := strings.NewReplacer("WS", ws, "WR", wr).Replace(`WITH ws_wh AS (SELECT a.o, a.w AS w1, b.w AS w2 FROM WS a, WS b WHERE a.o = b.o AND a.w <> b.w)
			SELECT COUNT(DISTINCT o), SUM(v) FROM WS ws1 WHERE ws1.o IN (SELECT o FROM ws_wh)
			AND ws1.o IN (SELECT r_o FROM WR, ws_wh WHERE r_o = ws_wh.o)`)
		runs, dups := setCTEStats.runs.Load(), setCTEStats.duplicates.Load()
		h.expectRows(q, want)
		if setCTEStats.runs.Load() != runs+1 || setCTEStats.duplicates.Load() == dups {
			t.Fatalf("flex=%v: ws_wh was not materialized as a set (%d runs, %d duplicates)", flex,
				setCTEStats.runs.Load()-runs, setCTEStats.duplicates.Load()-dups)
		}
		// A reference that reads it as a bag keeps every row.
		runs = setCTEStats.runs.Load()
		h.expectRows(strings.NewReplacer("WS", ws).Replace(`WITH ws_wh AS (SELECT a.o, a.w AS w1, b.w AS w2 FROM WS a, WS b WHERE a.o = b.o AND a.w <> b.w)
			SELECT COUNT(*) = (SELECT COUNT(*) FROM WS a, WS b WHERE a.o = b.o AND a.w <> b.w) FROM ws_wh WHERE o IN (SELECT o FROM ws_wh)`), "true")
		if setCTEStats.runs.Load() != runs {
			t.Fatalf("flex=%v: a WITH query read as a bag was materialized as a set", flex)
		}
	}
}
