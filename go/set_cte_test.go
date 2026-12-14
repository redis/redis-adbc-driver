// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import "testing"

// A WITH query is read as a set when every reference is a direct FROM table
// of an [NOT] IN, EXISTS, ANY or ALL subquery body that does not aggregate,
// group, window, limit or combine rows (TPC-DS Q95's ws_wh). Any other
// reference, including one in a derived table inside such a body, keeps it a
// bag.
func TestSetOnlyCTEs(t *testing.T) {
	const with = "WITH w AS (SELECT a.k, a.x, b.x AS y FROM t a, t b WHERE a.k = b.k AND a.x <> b.x) "
	for _, c := range []struct {
		name, q string
		set     bool
	}{
		{"Q95", with + `SELECT COUNT(*) FROM t WHERE k IN (SELECT k FROM w) AND k IN (SELECT r.k FROM r, w WHERE r.k = w.k)`, true},
		{"exists and not in", with + `SELECT k FROM t WHERE EXISTS (SELECT 1 FROM w WHERE w.k = t.k) AND k NOT IN (SELECT k FROM w)`, true},
		{"any", with + `SELECT k FROM t WHERE k = ANY (SELECT k FROM w ORDER BY k)`, true},
		{"joined in the body", with + `SELECT k FROM t WHERE k IN (SELECT w.k FROM w JOIN r ON r.k = w.k)`, true},
		{"main FROM", with + `SELECT COUNT(*) FROM w`, false},
		{"main FROM too", with + `SELECT k FROM t WHERE k IN (SELECT k FROM w) UNION ALL SELECT k FROM w`, false},
		{"scalar", with + `SELECT (SELECT COUNT(*) FROM w)`, false},
		{"aggregate in the body", with + `SELECT k FROM t WHERE k IN (SELECT MAX(k) FROM w)`, false},
		{"grouped body", with + `SELECT k FROM t WHERE k IN (SELECT k FROM w GROUP BY k HAVING COUNT(*) > 1)`, false},
		{"limited body", with + `SELECT k FROM t WHERE k IN (SELECT k FROM w LIMIT 1)`, false},
		{"window in the body", with + `SELECT k FROM t WHERE k IN (SELECT ROW_NUMBER() OVER () FROM w)`, false},
		{"derived table in the body", with + `SELECT k FROM t WHERE k IN (SELECT k FROM (SELECT k FROM w) d)`, false},
		{"set operation in the body", with + `SELECT k FROM t WHERE k IN (SELECT k FROM w UNION SELECT k FROM r)`, false},
		{"unreferenced", with + `SELECT 1`, false},
		{"shadowed", with + `SELECT k FROM t WHERE k IN (WITH w AS (SELECT 1 AS k) SELECT k FROM w)`, false},
	} {
		parsed, err := ParseScript(c.q)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		sel := parsed[0].Stmt.(*SelectStmt)
		e := &executor{cache: newExecCache()}
		e.noteInlineFacts(sel)
		if got := e.cache.setOnly[&sel.With[0]]; got != c.set {
			t.Errorf("%s: set-only %v, want %v", c.name, got, c.set)
		}
	}
}
