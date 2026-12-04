// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"testing"
)

// With Flex, sibling semi-joins that filter a join's rows (TPC-H Q21's EXISTS
// and NOT EXISTS over lineitem) were built whole: every inner row read, 6M for
// Q21. When their outer keys are few, a keyed build reads only those keys'
// inner rows, once for every sibling, with the same results in SQL's
// three-valued logic.
func TestSQLFlexKeyedSemiJoins(t *testing.T) {
	h := newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "true"})
	h.dropTables("it_fks_l", "it_fks_o", "it_fks_all")
	t.Cleanup(func() { h.dropTables("it_fks_l", "it_fks_o", "it_fks_all") })

	// Inner rows i = 1..n: k groups them (about four rows a key), with NULL
	// keys, suppliers s, and a > b marking "late" rows; NULLs in each.
	const n, groups = 3 * wideFetchChunk, 3000
	type inner struct{ k, s, a, b *int64 }
	val := func(v int64, null bool) *int64 {
		if null {
			return nil
		}
		return &v
	}
	innerRows := make([]inner, n)
	for i := range innerRows {
		x := int64(i + 1)
		innerRows[i] = inner{k: val(x%groups, x%37 == 0), s: val(x%7, x%41 == 0), a: val(x%11, x%43 == 0), b: val(x%13+5, false)}
	}
	h.exec("CREATE TABLE it_fks_l (k BIGINT, s BIGINT, a INTEGER, b INTEGER)")
	h.exec(fmt.Sprintf(`INSERT INTO it_fks_l SELECT CASE WHEN i%%37=0 THEN NULL ELSE i%%%d END,
		CASE WHEN i%%41=0 THEN NULL ELSE i%%7 END, CASE WHEN i%%43=0 THEN NULL ELSE i%%11 END, i%%13+5
		FROM generate_series(1,%d) AS g(i)`, groups, n))
	// Outer rows j = 1..m: 400 inner keys, keys without inner rows and NULLs.
	const m = 1200
	type outer struct{ k, s *int64 }
	outerRow := func(j int64) outer {
		k := val(j%400, j%31 == 0)
		if j%17 == 0 {
			k = val(5000+j, false)
		}
		return outer{k: k, s: val(j%7, j%29 == 0)}
	}
	h.exec("CREATE TABLE it_fks_o (id INTEGER, k BIGINT, s BIGINT)")
	h.exec(fmt.Sprintf(`INSERT INTO it_fks_o SELECT j, CASE WHEN j%%17=0 THEN 5000+j WHEN j%%31=0 THEN NULL ELSE j%%400 END,
		CASE WHEN j%%29=0 THEN NULL ELSE j%%7 END FROM generate_series(1,%d) AS g(j)`, m))
	// Every inner key once: too many keys for a keyed build.
	h.exec("CREATE TABLE it_fks_all (id INTEGER, k BIGINT, s BIGINT)")
	h.exec(fmt.Sprintf(`INSERT INTO it_fks_all SELECT j, j, j%%7 FROM generate_series(0,%d) AS g(j)`, groups-1))

	// The expected counts, in SQL's three-valued logic: only TRUE qualifies.
	group := func(k *int64) []inner {
		var out []inner
		for _, r := range innerRows {
			if k != nil && r.k != nil && *r.k == *k {
				out = append(out, r)
			}
		}
		return out
	}
	// existsNotExists: EXISTS (other s) AND NOT EXISTS (other s, a > b).
	existsNotExists := func(o outer) bool {
		exists, blocked := false, false
		for _, r := range group(o.k) {
			if r.s == nil || o.s == nil || *r.s == *o.s {
				continue
			}
			exists = true
			if r.a != nil && *r.a > *r.b {
				blocked = true
			}
		}
		return exists && !blocked
	}
	// in: o.s [NOT] IN (the group's s values).
	in := func(not bool) func(o outer) bool {
		return func(o outer) bool {
			g := group(o.k)
			if len(g) == 0 {
				return not
			}
			if o.s == nil {
				return false // NULL
			}
			sawNull := false
			for _, r := range g {
				if r.s == nil {
					sawNull = true
				} else if *r.s == *o.s {
					return !not
				}
			}
			return !sawNull && not
		}
	}
	count := func(ids int64, keep func(outer) bool) (c int64, keys map[int64]bool) {
		keys = map[int64]bool{}
		for j := int64(1); j <= m && j <= ids; j++ {
			o := outerRow(j)
			if o.k != nil {
				keys[*o.k] = true
			}
			if keep(o) {
				c++
			}
		}
		return c, keys
	}
	innerReads := func(keys map[int64]bool) int64 {
		var c int64
		for _, r := range innerRows {
			if r.k != nil && keys[*r.k] {
				c++
			}
		}
		return c
	}

	_, _, innerPlan := visitTestPlan(t, h, true, "SELECT * FROM it_fks_l")
	var prefixes []string
	for _, seg := range innerPlan.meta.snapshotSegments() {
		prefixes = append(prefixes, seg.Prefix)
	}
	// run executes sql on an executor without a worker budget (one reader),
	// returning its count, the inner rows it read and the keyed bodies.
	run := func(sql string) (got, reads, keyed int64, states []*semiResult) {
		t.Helper()
		hook := &prefixRowReads{prefixes: prefixes}
		ctx, e, plan := visitTestPlan(t, h, true, sql, hook)
		before := subqueryStats.keyedSemiJoins.Load()
		rows, err := e.runSelect(ctx, plan, nil)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		if len(rows) != 1 || len(rows[0]) != 1 {
			t.Fatalf("%s: %d rows", sql, len(rows))
		}
		walkExpr(plan.sel.Where, func(x Expr) {
			if sq, ok := x.(*Subquery); ok && sq.semi != nil {
				states = append(states, e.cache.semi[sq])
			}
		})
		return rows[0][0].I, hook.n.Load(), subqueryStats.keyedSemiJoins.Load() - before, states
	}

	exists := "EXISTS (SELECT * FROM it_fks_l l2 WHERE l2.k = o.k AND l2.s <> o.s)"
	notExists := "NOT EXISTS (SELECT * FROM it_fks_l l3 WHERE l3.k = o.k AND l3.s <> o.s AND l3.a > l3.b)"
	inSub := "o.s IN (SELECT l.s FROM it_fks_l l WHERE l.k = o.k)"
	notInSub := "o.s NOT IN (SELECT l.s FROM it_fks_l l WHERE l.k = o.k)"
	join := "SELECT count(*) FROM it_fks_o o, it_fks_o p WHERE p.id = o.id AND o.id <= 40 AND "
	for _, c := range []struct {
		where  string
		keep   func(outer) bool
		bodies int64
	}{
		{exists + " AND " + notExists, existsNotExists, 2},
		{notExists + " AND " + exists, existsNotExists, 2},
		{inSub, in(false), 1},
		{notInSub, in(true), 1},
	} {
		want, keys := count(40, c.keep)
		if want == 0 || want == 40 {
			t.Fatalf("degenerate fixture for %s: %d of 40 rows", c.where, want)
		}
		got, reads, keyed, states := run(join + c.where)
		if got != want {
			t.Errorf("%s: %d rows, want %d", c.where, got, want)
		}
		if keyed != c.bodies {
			t.Errorf("%s: %d keyed bodies, want %d", c.where, keyed, c.bodies)
		}
		// One read of the outer keys' inner rows for every body, not n.
		if wantReads := innerReads(keys); reads != wantReads || reads >= n/4 {
			t.Errorf("%s: read %d inner rows, want the %d of the outer keys once (table %d)", c.where, reads, wantReads, n)
		}
		for _, r := range states {
			if r == nil {
				t.Errorf("%s: a semi-join has no state", c.where)
			} else if r.built || r.probed == nil {
				t.Errorf("%s: a semi-join was built whole (%v) or not keyed (%d keys probed)", c.where, r.built, len(r.probed))
			}
		}
	}

	// Without the join (a scan's pages), and with every inner key as an outer
	// key, the whole build is kept.
	if _, reads, keyed, _ := run("SELECT count(*) FROM it_fks_o o WHERE o.id <= 40 AND " + exists + " AND " + notExists); keyed != 0 || reads != n {
		t.Errorf("scan: %d keyed bodies and %d inner rows read, want the whole build (%d rows)", keyed, reads, n)
	}
	all := "SELECT count(*) FROM it_fks_all o, it_fks_all p WHERE p.id = o.id AND " + exists + " AND " + notExists
	if _, reads, keyed, _ := run(all); keyed != 0 || reads != n {
		t.Errorf("every key: %d keyed bodies and %d inner rows read, want the whole build (%d rows)", keyed, reads, n)
	}

	// Through the connection, with its worker budget: about 470 outer keys,
	// two batches read on parallel workers.
	full := "SELECT count(*) FROM it_fks_o o, it_fks_o p WHERE p.id = o.id AND "
	for _, c := range []struct {
		where  string
		keep   func(outer) bool
		bodies int64
	}{
		{exists + " AND " + notExists, existsNotExists, 2},
		{notInSub, in(true), 1},
	} {
		want, _ := count(m, c.keep)
		before := subqueryStats.keyedSemiJoins.Load()
		h.expectRows(full+c.where, fmt.Sprint(want))
		if keyed := subqueryStats.keyedSemiJoins.Load() - before; keyed != c.bodies {
			t.Errorf("connection, %s: %d keyed bodies, want %d", c.where, keyed, c.bodies)
		}
	}
}
