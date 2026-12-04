// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// With Flex, a semi-join's whole build of a large table (TPC-H Q4's EXISTS
// over lineitem) reads disjoint row-ID ranges on parallel workers and visits
// exactly the serial read's rows in its order: newest versions, tombstones
// and the complete predicate, across published DML segments. It read the
// whole table on one connection with no workers.
func TestFlexParallelWholeRead(t *testing.T) {
	h := newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "true"})
	const table = "it_fpb"
	h.dropTables(table, "it_fpb_o")
	t.Cleanup(func() { h.dropTables(table, "it_fpb_o") })
	old := testFlexBuildRangeRows
	testFlexBuildRangeRows = 128
	t.Cleanup(func() { testFlexBuildRangeRows = old })

	const n = 3000
	h.exec("CREATE TABLE " + table + " (k BIGINT, c INTEGER, r INTEGER, v VARCHAR)")
	h.exec(fmt.Sprintf(`INSERT INTO %s SELECT i %% 700, i %% 11, i %% 13, 'v' || i::TEXT
		FROM generate_series(1,%d) AS g(i)`, table, n))
	// Published DML segments: newer versions that change the predicate's
	// outcome, tombstones, NULLs and rows past the first sequence.
	h.exec("UPDATE " + table + " SET c = r + 1 WHERE k % 17 = 0")
	h.exec("UPDATE " + table + " SET r = NULL WHERE k % 29 = 0")
	h.exec("DELETE FROM " + table + " WHERE k % 23 = 0")
	h.exec(fmt.Sprintf(`INSERT INTO %s SELECT i %% 700, 0, 1, 'w' || i::TEXT FROM generate_series(%d,%d) AS g(i)`, table, n+1, n+400))

	text := func(rows [][]Value) []string {
		out := make([]string, len(rows))
		for i, r := range rows {
			parts := make([]string, len(r))
			for j, v := range r {
				parts[j] = v.Text()
			}
			out[i] = strings.Join(parts, "|")
		}
		return out
	}
	_, _, base := visitTestPlan(t, h, true, "SELECT k FROM "+table)
	if segs := len(base.meta.snapshotSegments()); segs < 2 {
		t.Fatalf("fixture has %d segment(s); want published DML segments", segs)
	}
	visit := func(sql string, workers int) ([][]Value, [][]Value, int64) {
		t.Helper()
		ctx, e, plan := visitTestPlan(t, h, true, sql)
		want, err := e.runSelect(ctx, plan, nil)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		if workers > 0 {
			e.workerBudget = &workerBudget{configured: workers}
		}
		before := subqueryStats.flexParallelReads.Load()
		var got [][]Value
		if err := e.visitSelectRows(ctx, plan, nil, func(r []Value) error { got = append(got, r); return nil }); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return got, want, subqueryStats.flexParallelReads.Load() - before
	}
	for _, sql := range []string{
		"SELECT k FROM " + table + " WHERE c < r",
		"SELECT k, v FROM " + table,
		"SELECT k, c, r FROM " + table + " WHERE c < r OR c = 0",
		// On Flex a plain filter keeps the exact-directory read too.
		"SELECT k FROM " + table + " WHERE k > 100 AND c < r",
		"SELECT k FROM " + table + " WHERE NOT (c >= r) AND v LIKE 'v1%'",
	} {
		got, want, parallel := visit(sql, 4)
		if parallel != 1 {
			t.Errorf("%s: %d parallel reads, want 1", sql, parallel)
		}
		if len(want) == 0 {
			t.Fatalf("%s: degenerate fixture, no rows", sql)
		}
		if g, w := text(got), text(want); !slices.Equal(g, w) {
			t.Errorf("%s: visited %d rows, the serial read returned %d (or a different order)", sql, len(g), len(w))
		}
	}
	// Serial reads: an expression the workers may not evaluate (outside
	// parallelPredicate), a one-worker budget, or no budget at all.
	for _, c := range []struct {
		sql     string
		workers int
	}{
		{"SELECT k + 1 FROM " + table, 4},
		{"SELECT k FROM " + table + " WHERE r IS NULL", 4},
		{"SELECT k FROM " + table + " WHERE c < r", 1},
		{"SELECT k FROM " + table + " WHERE c < r", 0},
	} {
		got, want, parallel := visit(c.sql, c.workers)
		if parallel != 0 {
			t.Errorf("%s (%d workers): read in parallel", c.sql, c.workers)
		}
		if g, w := text(got), text(want); !slices.Equal(g, w) {
			t.Errorf("%s (%d workers): visited %d rows, runSelect returned %d", c.sql, c.workers, len(g), len(w))
		}
	}
	// Capacity held elsewhere (a reader of the same statement) keeps the
	// serial read instead of waiting for it.
	{
		ctx, e, plan := visitTestPlan(t, h, true, "SELECT k FROM "+table+" WHERE c < r")
		e.workerBudget = &workerBudget{configured: 4}
		held := e.workerBudget.tryAcquireBounded(4, 0)
		before := subqueryStats.flexParallelReads.Load()
		rows := 0
		if err := e.visitSelectRows(ctx, plan, nil, func([]Value) error { rows++; return nil }); err != nil {
			t.Fatal(err)
		}
		e.workerBudget.release(held)
		if held != 4 || rows == 0 || subqueryStats.flexParallelReads.Load() != before {
			t.Errorf("held %d workers: visited %d rows, %d parallel reads", held, rows, subqueryStats.flexParallelReads.Load()-before)
		}
	}
	// A visitor's error ends the read with that error and returns the grant.
	{
		ctx, e, plan := visitTestPlan(t, h, true, "SELECT k FROM "+table+" WHERE c < r")
		e.workerBudget = &workerBudget{configured: 4}
		stop := errors.New("stop")
		seen := 0
		err := e.visitSelectRows(ctx, plan, nil, func([]Value) error {
			if seen++; seen == 200 {
				return stop
			}
			return nil
		})
		if !errors.Is(err, stop) || seen != 200 {
			t.Errorf("visitor error: %v after %d rows", err, seen)
		}
		if got := e.workerBudget.option(OptionIntQueryWorkersActive); got != "0" {
			t.Errorf("grant not returned: %s active", got)
		}
	}

	// End to end, Q4's shape: EXISTS and NOT EXISTS over the table, built
	// whole from parallel reads, answer as the serial build does.
	h.exec("CREATE TABLE it_fpb_o (id INTEGER, k BIGINT, p VARCHAR)")
	h.exec(`INSERT INTO it_fpb_o SELECT j, CASE WHEN j % 97 = 0 THEN NULL ELSE j % 800 END, 'p' || (j % 5)::TEXT
		FROM generate_series(1,1500) AS g(j)`)
	for _, sql := range []string{
		"SELECT p, count(*) FROM it_fpb_o o WHERE EXISTS (SELECT * FROM " + table + " l WHERE l.k = o.k AND l.c < l.r) GROUP BY p ORDER BY p",
		"SELECT p, count(*) FROM it_fpb_o o WHERE NOT EXISTS (SELECT * FROM " + table + " l WHERE l.k = o.k AND l.c < l.r) GROUP BY p ORDER BY p",
	} {
		testFlexBuildRangeRows = 0 // n is far below two default ranges: serial
		serialReads := subqueryStats.flexParallelReads.Load()
		want, _ := h.query(sql)
		if subqueryStats.flexParallelReads.Load() != serialReads {
			t.Fatalf("%s: the reference build read in parallel", sql)
		}
		testFlexBuildRangeRows = 128
		before := subqueryStats.flexParallelReads.Load()
		got, _ := h.query(sql)
		if subqueryStats.flexParallelReads.Load()-before != 1 {
			t.Errorf("%s: %d parallel builds, want 1", sql, subqueryStats.flexParallelReads.Load()-before)
		}
		if len(want) != 5 || !slices.Equal(got, want) {
			t.Errorf("%s:\n got %v\nwant %v", sql, got, want)
		}
	}
}
