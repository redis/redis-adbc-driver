// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"strings"
	"testing"
)

// With Flex, an ungrouped COUNT/SUM/AVG/MIN/MAX with a Search filter (the
// parallel aggregate) read every row of the table's exact directory once the
// filter matched more than a worker's own candidate budget
// (flexScanCandidates): each worker counted the filter, was refused and read
// its row-ID range. ClickBench Q2, `COUNT(*) WHERE AdvEngineID <> 0` (202,134
// of 10M rows), read 2.1M rows in 300 s, while Q8, its grouped form, read the
// 202,134 candidates in 3.4 s. The coordinator now reads the filter's complete
// candidates once, within the shared budget, as the grouped aggregate does,
// and its workers divide them; each fetched row is checked against the
// complete predicate. Over the shared budget the workers read exact directory
// ranges, as before, without counting the filter again. Every plan returns
// the same rows as an independent count of the generated data.
func TestSQLFlexScalarAggregateCandidates(t *testing.T) {
	opts := func(workers string) map[string]string {
		return map[string]string{OptionStringFlex: "true", OptionStringQueryWorkers: workers, OptionStringQueryWorkerBudget: workers}
	}
	h := newSQLHarnessWithOptions(t, opts("4"))
	one := newSQLHarnessWithOptions(t, opts("1"))
	ram := newSQLHarness(t)
	h.dropTables("it_fsc")
	ram.dropTables("it_fsc_ram")
	t.Cleanup(func() { h.dropTables("it_fsc"); ram.dropTables("it_fsc_ram") })
	const n = 40_000
	// adv is Q2's AdvEngineID: mostly 0, nonzero on 1 row in 6, and NULL on
	// some rows, which the index's not-equal term may return as candidates
	// for the predicate to reject.
	for _, c := range []struct {
		h     *sqlHarness
		table string
	}{{h, "it_fsc"}, {ram, "it_fsc_ram"}} {
		c.h.exec("CREATE TABLE " + c.table + " (id BIGINT, adv SMALLINT, v DECIMAL(7,2), a INTEGER)")
		c.h.exec(fmt.Sprintf(`INSERT INTO %s SELECT i, CASE WHEN i %% 5 = 0 THEN i %% 30 WHEN i %% 11 = 0 THEN NULL ELSE 0 END,
			CAST((i %% 1000) * 0.01 - 3 AS DECIMAL(7,2)), CASE WHEN i %% 7 = 0 THEN NULL ELSE i END FROM generate_series(1,%d) AS g(i)`, c.table, n))
	}
	// oracle is the queries' integer columns, counted from the generator: adv
	// of row i (with ok false for NULL), and whether row i was deleted.
	oracle := func(adv func(i int64) (int64, bool), deleted func(i int64) bool) (string, string) {
		var count, countA, sumA, sumAdv1, lo, hi int64
		for i := int64(1); i <= n; i++ {
			v, ok := adv(i)
			if deleted(i) || !ok || v == 0 {
				continue
			}
			if count == 0 || v < lo {
				lo = v
			}
			if count == 0 || v > hi {
				hi = v
			}
			count++
			sumAdv1 += v + 1
			if i%7 != 0 {
				countA++
				sumA += i
			}
		}
		return fmt.Sprint(count), fmt.Sprintf("%d|%d|%d|%d|%d|%d", count, countA, sumA, lo, hi, sumAdv1)
	}
	published := func(i int64) (int64, bool) {
		switch {
		case i%5 == 0:
			return i % 30, true
		case i%11 == 0:
			return 0, false
		}
		return 0, true
	}
	none := func(int64) bool { return false }
	// Q2 itself, and every eligible aggregate: direct column inputs (the
	// typed input scan) and a checked integer expression (the row scan).
	const q2 = "SELECT COUNT(*) FROM it_fsc WHERE adv <> 0"
	const all = "SELECT COUNT(*), COUNT(a), SUM(a), MIN(adv), MAX(adv), SUM(adv + 1), SUM(v), AVG(v), MIN(v), MAX(v) FROM it_fsc WHERE adv <> 0"
	ints := func(row string) string { return strings.Join(strings.Split(row, "|")[:6], "|") }

	// run checks both queries' rows against the oracle and the RAM table's,
	// and returns the plan and the reads of the second.
	run := func(what string, c *sqlHarness, wantQ2, wantAll string) (map[string]any, map[string]any, map[string]int64) {
		t.Helper()
		if rows, _ := flexPlan(t, c, q2); strings.Join(rows, "\n") != wantQ2 {
			t.Fatalf("%s: Q2 returned %v, want %s", what, rows, wantQ2)
		}
		ramAll, _ := flexPlan(t, ram, strings.ReplaceAll(all, "it_fsc", "it_fsc_ram"))
		var rows []string
		var diag map[string]any
		reads := c.rowReads(func() { rows, diag = flexPlan(t, c, all) })
		if len(rows) != 1 || ints(rows[0]) != wantAll || strings.Join(rows, "\n") != strings.Join(ramAll, "\n") {
			t.Fatalf("%s: aggregates %v, want %s and the RAM table's %v", what, rows, wantAll, ramAll)
		}
		plan, _ := diag["plan"].(map[string]any)
		t.Logf("%s: plan %v, %v rows processed, reads %v", what, plan, diag["processed_rows"], reads)
		return plan, diag, reads
	}
	wantQ2, wantAll := oracle(published, none)

	// Q2's set is over a worker's own budget, as its 202,134 rows are over
	// 131,072, and well within the shared one.
	scan, shared, top, windowRows := flexScanCandidates, flexSharedCandidates, flexSharedCandidatesMax, flexWindowRows
	t.Cleanup(func() {
		flexScanCandidates, flexSharedCandidates, flexSharedCandidatesMax, flexWindowRows = scan, shared, top, windowRows
	})
	flexScanCandidates = flexCandidateBudget{rows: 1000, bytes: scan.bytes}
	candidates := func(what string, c *sqlHarness, workers float64) {
		t.Helper()
		plan, diag, reads := run(what, c, wantQ2, wantAll)
		if plan["kind"] != "parallel_exact" || plan["complete_flex_candidates"] != true || plan["exact_directory_ranges"] != false {
			t.Fatalf("%s: plan %v, want complete Flex candidates", what, plan)
		}
		chunks, _ := plan["candidate_chunks"].(float64)
		if chunks < 2 {
			t.Fatalf("%s: %v candidate chunks, want at least 2", what, plan["candidate_chunks"])
		}
		// About a quarter of the rows are candidates (nonzero or NULL adv).
		if processed, _ := diag["processed_rows"].(float64); processed > n/3 || reads["hmget"] > n/3 {
			t.Fatalf("%s: %v rows processed and %d fetched of %d", what, processed, reads["hmget"], n)
		}
		// One count and one fetch, by the coordinator.
		if reads["ft.search"] != 2 {
			t.Fatalf("%s: %d Search queries, want a count and a fetch", what, reads["ft.search"])
		}
		// A worker per chunk, up to the grant.
		if g, _ := diag["worker_grant"].(float64); g != min(workers, chunks) {
			t.Fatalf("%s: %v workers for %v chunks, want %v", what, g, chunks, min(workers, chunks))
		}
		// a = id is not pushed to Search: the same candidates are fetched,
		// and the complete predicate drops those with a NULL a.
		fields := strings.Split(wantAll, "|")
		residual := fmt.Sprintf("%s|%s", fields[1], fields[2])
		rows, diag := flexPlan(t, c, "SELECT COUNT(*), SUM(a) FROM it_fsc WHERE adv <> 0 AND a = id")
		plan, _ = diag["plan"].(map[string]any)
		processed, _ := diag["processed_rows"].(float64)
		matched, _ := diag["matched_rows"].(float64)
		if strings.Join(rows, "\n") != residual || plan["complete_flex_candidates"] != true || processed > n/3 || fmt.Sprint(matched) != fields[1] {
			t.Fatalf("%s: residual filter returned %v (want %s), %v rows processed, %v matched, plan %v", what, rows, residual, processed, matched, plan)
		}
	}
	candidates("four workers", h, 4)
	// A one-worker grant reads the same candidates, where it read the
	// directory in the serial aggregate.
	candidates("one worker", one, 1)

	// Over the shared budget: exact directory ranges, and the coordinator's
	// count is the only Search query (each worker counted the filter again).
	directory := func(what string, wantQ2, wantAll string) map[string]int64 {
		t.Helper()
		plan, diag, reads := run(what, h, wantQ2, wantAll)
		if plan["kind"] != "parallel_exact" || plan["complete_flex_candidates"] == true || plan["exact_directory_ranges"] != true {
			t.Fatalf("%s: plan %v, want exact directory ranges", what, plan)
		}
		if processed, _ := diag["processed_rows"].(float64); processed < n*9/10 {
			t.Fatalf("%s: %v rows processed of %d", what, processed, n)
		}
		if g, _ := diag["worker_grant"].(float64); g < 2 {
			t.Fatalf("%s: %v workers", what, g)
		}
		return reads
	}
	flexSharedCandidates = flexCandidateBudget{rows: 100, bytes: shared.bytes}
	flexSharedCandidatesMax = flexSharedCandidates
	if reads := directory("over the shared budget", wantQ2, wantAll); reads["ft.search"] != 1 {
		t.Fatalf("over the shared budget: %d Search queries, want the coordinator's count", reads["ft.search"])
	}
	// Q2's not-equal term is a union of two ranges, which row-ID windows
	// never count. A broad range (TPC-H Q1's shape) in ten 4,096-row-ID
	// windows (flexCandidatesOverBudget): they prove the refusal within their
	// first wave, without the complete count, and the workers count nothing.
	// counted is the windows in before the proof; the rest of the wave
	// (flexUnionWorkers at a time) still finish.
	flexWindowRows = 4096
	// SUM(id + 1) keeps the row scan, whose plan is the coordinator's: a
	// directory worker's typed input scan records a plan of its own.
	const broad = "SELECT COUNT(*), SUM(a), MIN(v), MAX(v), SUM(id + 1) FROM it_fsc WHERE id >= 100"
	var count, sumA int64
	for i := int64(100); i <= n; i++ {
		count++
		if i%7 != 0 {
			sumA += i
		}
	}
	ramBroad, _ := flexPlan(t, ram, strings.ReplaceAll(broad, "it_fsc", "it_fsc_ram"))
	var rows []string
	var diag map[string]any
	reads := h.rowReads(func() { rows, diag = flexPlan(t, h, broad) })
	plan, _ := diag["plan"].(map[string]any)
	if len(rows) != 1 || !strings.HasPrefix(rows[0], fmt.Sprintf("%d|%d|", count, sumA)) || rows[0] != ramBroad[0] {
		t.Fatalf("windows: rows %v, want %d|%d|… and the RAM table's %v", rows, count, sumA, ramBroad)
	}
	counted, _ := plan["candidate_window_counts"].(float64)
	if plan["kind"] != "parallel_exact" || plan["exact_directory_ranges"] != true || plan["candidate_windows_over_budget"] != true ||
		counted < 1 || counted >= 10 || reads["ft.search"] < int64(counted) || reads["ft.search"] > flexUnionWorkers ||
		diag["flex_window_counts"] != counted || diag["flex_window_refusals"] != float64(1) {
		t.Fatalf("windows: plan %v, reads %v", plan, reads)
	}
	if processed, _ := diag["processed_rows"].(float64); processed < n*9/10 {
		t.Fatalf("windows: %v rows processed of %d", processed, n)
	}
	flexWindowRows, flexSharedCandidates, flexSharedCandidatesMax = windowRows, shared, top

	// After DML the table is an overlay, whose filter is not pushed to Search
	// with Flex: it reads exact directories, newest versions and tombstones
	// first, and returns the oracle's rows.
	for _, c := range []struct {
		h     *sqlHarness
		table string
	}{{h, "it_fsc"}, {ram, "it_fsc_ram"}} {
		c.h.exec("UPDATE " + c.table + " SET adv = CASE WHEN adv = 0 THEN 7 ELSE 0 END WHERE id % 50 = 0")
		c.h.exec("DELETE FROM " + c.table + " WHERE id % 70 = 0")
	}
	updated := func(i int64) (int64, bool) {
		v, ok := published(i)
		if ok && i%50 == 0 {
			if v == 0 {
				return 7, true
			}
			return 0, true
		}
		return v, ok
	}
	wantQ2, wantAll = oracle(updated, func(i int64) bool { return i%70 == 0 })
	directory("after DML", wantQ2, wantAll)
}
