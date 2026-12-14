// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

// prefixRowReads counts submitted row HASH selectors, including FCALL_RO batches.
type prefixRowReads struct {
	prefixes []string
	n        atomic.Int64
}

func (h *prefixRowReads) record(c goredis.Cmder) {
	keys, _ := hashReadTestSelectors(c)
	for _, key := range keys {
		for _, p := range h.prefixes {
			if strings.HasPrefix(key, p) {
				h.n.Add(1)
				break
			}
		}
	}

}
func (h *prefixRowReads) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *prefixRowReads) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, c goredis.Cmder) error { h.record(c); return next(ctx, c) }
}
func (h *prefixRowReads) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cs []goredis.Cmder) error {
		for _, c := range cs {
			h.record(c)
		}
		return next(ctx, cs)
	}
}

// Sibling semi-joins over one table, such as TPC-H Q21's l2 EXISTS and l3
// NOT EXISTS over lineitem, are built from one scan of it. Each built its
// own, so Q21 read lineitem's 6M rows twice on Flex.
func TestSemiJoinSiblingsShareOneScan(t *testing.T) {
	// Without Flex, a whole build is eager only for a small inner side
	// (semiJoinEagerRows); Flex builds every one. Default options select
	// Flex mode on a Flex database (adbc.redis.flex=auto), where the
	// default fixture is built whole too.
	t.Run("default", func(t *testing.T) { testSemiJoinSharedScan(t, newSQLHarness(t), 960, 200) })
	t.Run("batch", func(t *testing.T) {
		testSemiJoinSharedScan(t, newSQLHarnessWithOptions(t, map[string]string{OptionStringHashBatchReads: "true"}), 960, 200)
	})
	t.Run("flex", func(t *testing.T) {
		testSemiJoinSharedScan(t, newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "true"}), 3*wideFetchChunk, 3000)
	})
}

func testSemiJoinSharedScan(t *testing.T, h *sqlHarness, n, groups int) {
	h.dropTables("it_sss_l", "it_sss_o", "it_sss_small")
	t.Cleanup(func() { h.dropTables("it_sss_l", "it_sss_o", "it_sss_small") })
	// Inner rows i: k groups them, with NULL keys; every 53rd row has a key no
	// outer row has and z = 0 (see the isolation check below).
	type inner struct {
		k, s, a, b, z *int64
	}
	val := func(v int64, null bool) *int64 {
		if null {
			return nil
		}
		return &v
	}
	innerRow := func(i int64, groups int) inner {
		r := inner{
			k: val(i%int64(groups), i%37 == 0),
			s: val(i%7, i%41 == 0),
			a: val(i%11, i%43 == 0),
			b: val(i%13+5, false),
			z: val(1, false),
		}
		if i%53 == 0 {
			r.k, r.z = val(100000+i, false), val(0, false)
		}
		return r
	}
	innerSQL := func(table string, rows, groups int) string {
		return fmt.Sprintf(`INSERT INTO %s SELECT CASE WHEN i%%53=0 THEN 100000+i WHEN i%%37=0 THEN NULL ELSE i%%%d END,
			CASE WHEN i%%41=0 THEN NULL ELSE i%%7 END, CASE WHEN i%%43=0 THEN NULL ELSE i%%11 END, i%%13+5,
			CASE WHEN i%%53=0 THEN 0 ELSE 1 END FROM generate_series(1,%d) AS g(i)`, table, groups, rows)
	}
	h.exec("CREATE TABLE it_sss_l (k BIGINT, s BIGINT, a INTEGER, b INTEGER, z INTEGER)")
	h.exec(innerSQL("it_sss_l", n, groups))
	// A small table, with keys 0..39, for the per-row fallback, which rescans
	// it per outer row.
	const small, smallGroups = 240, 40
	h.exec("CREATE TABLE it_sss_small (k BIGINT, s BIGINT, a INTEGER, b INTEGER, z INTEGER)")
	h.exec(innerSQL("it_sss_small", small, smallGroups))
	const m = 1200
	h.exec("CREATE TABLE it_sss_o (id INTEGER, k BIGINT, s BIGINT)")
	h.exec(fmt.Sprintf(`INSERT INTO it_sss_o SELECT j, CASE WHEN j%%31=0 THEN NULL ELSE j%%%d END,
		CASE WHEN j%%29=0 THEN NULL ELSE j%%7 END FROM generate_series(1,%d) AS g(j)`, groups+50, m))

	// The expected count, in SQL's three-valued logic: a NULL operand makes
	// each comparison unknown, and only TRUE qualifies a row.
	table := func(rows, groups int) []inner {
		out := make([]inner, rows)
		for i := range out {
			out[i] = innerRow(int64(i+1), groups)
		}
		return out
	}
	// expect counts the outer rows with ids up to ids that qualify, and those
	// with a matching EXISTS row.
	// p2 is the EXISTS body's own predicate, if any.
	expect := func(all []inner, ids int, p2 func(inner) bool) (count, exist int) {
		for j := 1; j <= m && j <= ids; j++ {
			ok, os := val(int64(j%(groups+50)), j%31 == 0), val(int64(j%7), j%29 == 0)
			if ok == nil {
				continue
			}
			exists, blocked := false, false
			for _, r := range all {
				if r.k == nil || *r.k != *ok || r.s == nil || os == nil || *r.s == *os {
					continue
				}
				if p2 == nil || p2(r) {
					exists = true
				}
				if r.a != nil && *r.a > *r.b {
					blocked = true
				}
			}
			if exists {
				exist++
			}
			if exists && !blocked {
				count++
			}
		}
		return count, exist
	}

	_, _, innerPlan := visitTestPlan(t, h, "SELECT * FROM it_sss_l")
	var prefixes []string
	for _, seg := range innerPlan.meta.snapshotSegments() {
		prefixes = append(prefixes, seg.Prefix)
	}
	// run returns the count, the inner table's row reads and the bodies
	// built from a sibling's scan.
	run := func(sql string) (int64, int64, int64, *executor, *selectPlan) {
		t.Helper()
		hook := &prefixRowReads{prefixes: prefixes}
		ctx, e, plan := visitTestPlan(t, h, sql, hook)
		shared := subqueryStats.sharedSemiJoins.Load()
		rows, err := e.runSelect(ctx, plan, nil)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		if len(rows) != 1 || len(rows[0]) != 1 {
			t.Fatalf("%s: %d rows", sql, len(rows))
		}
		return rows[0][0].I, hook.n.Load(), subqueryStats.sharedSemiJoins.Load() - shared, e, plan
	}
	semiStates := func(e *executor, plan *selectPlan) []*semiResult {
		var out []*semiResult
		walkExpr(plan.sel.Where, func(x Expr) {
			if sq, ok := x.(*Subquery); ok && sq.semi != nil {
				out = append(out, e.cache.semi[sq])
			}
		})
		return out
	}

	rows := table(n, groups)
	want, _ := expect(rows, m, nil)
	// With the EXISTS body's own predicate, disjoint from the NOT EXISTS
	// body's: neither body's clause may filter the other's rows.
	want2, _ := expect(rows, m, func(r inner) bool { return r.a != nil && *r.a <= *r.b })
	for _, w := range []int{want, want2} {
		if w == 0 || w == m {
			t.Fatalf("degenerate fixture: %d of %d outer rows qualify", w, m)
		}
	}
	exists := "EXISTS (SELECT * FROM it_sss_l l2 WHERE l2.k = o.k AND l2.s <> o.s)"
	exists2 := "EXISTS (SELECT * FROM it_sss_l l2 WHERE l2.k = o.k AND l2.s <> o.s AND l2.a <= l2.b)"
	notExists := "NOT EXISTS (SELECT * FROM it_sss_l l3 WHERE l3.k = o.k AND l3.s <> o.s AND l3.a > l3.b)"
	for _, c := range []struct {
		where string
		want  int
		join  bool
	}{
		{exists + " AND " + notExists, want, false},
		{notExists + " AND " + exists, want, false},
		{exists2 + " AND " + notExists, want2, false},
		{notExists + " AND " + exists2, want2, false},
		{exists + " AND " + notExists, want, true},
	} {
		where, want := c.where, c.want
		sql := "SELECT count(*) FROM it_sss_o o WHERE " + where
		if c.join {
			// As in Q21, the conjuncts filter one input of a join.
			sql = "SELECT count(*) FROM it_sss_o o, it_sss_o p WHERE p.id = o.id AND " + where
		}
		got, reads, shared, e, plan := run(sql)
		if got != int64(want) {
			t.Errorf("%s (join %v): %d rows, want %d", where, c.join, got, want)
		}
		if shared != 1 {
			t.Errorf("%s (join %v): %d bodies built from a sibling's scan, want 1", where, c.join, shared)
		}
		for _, r := range semiStates(e, plan) {
			if r == nil || !r.built {
				t.Errorf("%s: a semi-join was not built whole: %+v", where, r)
			}
		}
		if reads != int64(n) {
			t.Errorf("%s (join %v): read %d inner rows for its two semi-joins, want one scan of %d", where, c.join, reads, n)
		}
	}

	// A body that fails on rows its per-row runs never read (100 / z with
	// z = 0 only for keys no outer row has) falls back to per-row runs
	// alone: its sibling is still built whole from the shared scan.
	sql := `SELECT count(*) FROM it_sss_o o WHERE o.id <= 40 AND o.k IS NOT NULL
		AND EXISTS (SELECT * FROM it_sss_small l2 WHERE l2.k = o.k AND l2.s <> o.s)
		AND NOT EXISTS (SELECT * FROM it_sss_small l3 WHERE l3.k = o.k AND l3.s <> o.s AND l3.a > l3.b AND 100 / l3.z > 1)`
	w, exist := expect(table(small, smallGroups), 40, nil)
	if w == 0 || exist == w {
		t.Fatalf("degenerate fallback fixture: %d rows qualify, %d have a matching EXISTS row", w, exist)
	}
	got, _, shared, e, plan := run(sql)
	if got != int64(w) {
		t.Errorf("failing sibling: %d rows, want %d", got, w)
	}
	if shared != 1 {
		t.Errorf("failing sibling: %d bodies built from a sibling's scan, want 1", shared)
	}
	states := semiStates(e, plan)
	describe := func() string {
		var out []string
		for _, r := range states {
			if r == nil {
				out = append(out, "unplanned")
				continue
			}
			out = append(out, fmt.Sprintf("built=%v failed=%v", r.built, r.failed))
		}
		return strings.Join(out, ", ")
	}
	if len(states) != 2 || states[0] == nil || !states[0].built || states[1] == nil || !states[1].failed {
		t.Errorf("failing sibling: want the EXISTS built and the NOT EXISTS failed, got %s", describe())
	}

	// Bodies over different tables each read their own.
	sql = `SELECT count(*) FROM it_sss_o o WHERE o.id <= 40 AND o.k IS NOT NULL
		AND EXISTS (SELECT * FROM it_sss_small l2 WHERE l2.k = o.k AND l2.s <> o.s)
		AND NOT EXISTS (SELECT * FROM it_sss_l l3 WHERE l3.k = o.k AND l3.s <> o.s AND l3.a > l3.b)`
	if got, _, shared, _, _ := run(sql); shared != 0 {
		t.Errorf("different tables: %d bodies built from a sibling's scan, want 0 (%d rows)", shared, got)
	}
}
