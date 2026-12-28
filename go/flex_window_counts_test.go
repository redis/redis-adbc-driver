// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
)

// windowBounds parses flexWindowQuery's row-ID bounds.
var windowBounds = regexp.MustCompile(`^\((.*)\) @__rowid:\[(-inf|[0-9]+) (\+inf|[0-9]+)\]$`)

func parseWindow(t *testing.T, query string) (inner string, lo, hi int64) {
	t.Helper()
	m := windowBounds.FindStringSubmatch(query)
	if m == nil {
		t.Fatalf("not a window query: %q", query)
	}
	lo, hi = math.MinInt64, math.MaxInt64
	if m[2] != "-inf" {
		lo, _ = strconv.ParseInt(m[2], 10, 64)
	}
	if m[3] != "+inf" {
		hi, _ = strconv.ParseInt(m[3], 10, 64)
	}
	return m[1], lo, hi
}

func TestFlexWindowQueriesHoldEveryRowIDOnce(t *testing.T) {
	old := flexWindowRows
	flexWindowRows = 10
	t.Cleanup(func() { flexWindowRows = old })
	for _, windows := range []int64{1, 2, 5} {
		next := int64(math.MinInt64)
		for w := range windows {
			inner, lo, hi := parseWindow(t, flexWindowQuery("@a:[1 2]", w, windows))
			if inner != "@a:[1 2]" || lo != next || (w < windows-1) == (hi == math.MaxInt64) {
				t.Fatalf("windows=%d w=%d: inner %q [%d %d], want from %d", windows, w, inner, lo, hi, next)
			}
			if w > 0 && lo != w*10+1 || w < windows-1 && hi != (w+1)*10 {
				t.Fatalf("windows=%d w=%d: [%d %d]", windows, w, lo, hi)
			}
			next = hi + 1
		}
		if next != math.MinInt64 { // the last window ends at +inf (MaxInt64+1 wraps)
			t.Fatalf("windows=%d: the last window does not reach +inf", windows)
		}
	}
}

func TestFlexWindowOrderSpreadsEachWave(t *testing.T) {
	for windows := int64(1); windows <= 130; windows++ {
		order := flexWindowOrder(windows)
		sorted := slices.Clone(order)
		slices.Sort(sorted)
		for i, w := range sorted {
			if w != int64(i) {
				t.Fatalf("windows=%d: order %v is not a permutation", windows, order)
			}
		}
		// The first wave never sits in the first half alone.
		if wave := order[:min(len(order), flexUnionWorkers)]; windows >= 4 && slices.Max(wave) < windows/2 {
			t.Fatalf("windows=%d: first wave %v", windows, wave)
		}
	}
	if got := flexWindowOrder(92)[:6]; !slices.Equal(got, []int64{0, 64, 32, 16, 80, 48}) {
		t.Fatalf("TPC-H SF1 lineitem's first wave %v", got)
	}
}

func TestFlexWindowUnionDetection(t *testing.T) {
	for query, union := range map[string]bool{
		"@l_shipdate:[-inf 10471]":               false,
		"(@s:[4 4]) (@a:{x})":                    false,
		`@a:{x\|y}`:                              false,
		`@a:{"x|y"}`:                             false,
		"@a:{x|y}":                               true,
		"(@a:[1 1]) | (@b:[2 2])":                true,
		"(@k:[1 1]|@k:[3 3]) @s:[4 4]":           true,
		"~@a:[1 2]":                              true,
		"@a:[1 2] " + string(make([]byte, 5000)): true,
	} {
		if got := flexWindowUnion(query); got != union {
			t.Errorf("flexWindowUnion(%.40q) = %v, want %v", query, got, union)
		}
	}
}

// windowTable is a fake source: row IDs 1..last, of which match keeps some.
type windowTable struct {
	t       *testing.T
	last    int64
	match   func(id int64) bool
	calls   atomic.Int64
	active  atomic.Int64
	peak    atomic.Int64
	fail    func(call int64) (conclusive bool, err error)
	queries chan string
}

func (w *windowTable) total() int64 {
	n := int64(0)
	for id := int64(1); id <= w.last; id++ {
		if w.match(id) {
			n++
		}
	}
	return n
}

func (w *windowTable) count(ctx context.Context, seg snapshotSegment, query string) (int64, bool, error) {
	call := w.calls.Add(1)
	if a := w.active.Add(1); a > w.peak.Load() {
		w.peak.Store(a)
	}
	defer w.active.Add(-1)
	_, lo, hi := parseWindow(w.t, query)
	if w.fail != nil {
		if conclusive, err := w.fail(call); err != nil || !conclusive {
			return 0, conclusive, err
		}
	}
	n := int64(0)
	for id := max(lo, 1); id <= min(hi, w.last); id++ {
		if w.match(id) {
			n++
		}
	}
	return n, true, nil
}

func lowerWindows(t *testing.T, rows int64) {
	old := flexWindowRows
	flexWindowRows = rows
	t.Cleanup(func() { flexWindowRows = old })
}

var windowSegments = []snapshotSegment{{Prefix: "t:{meta}:rows:", Index: "idx", Rows: 0}}

func TestFlexWindowsProveARefusalEarly(t *testing.T) {
	lowerWindows(t, 1000)
	// TPC-H Q1's shape: nearly every row matches, far over the budget.
	table := &windowTable{t: t, last: 100_000, match: func(id int64) bool { return id%71 != 0 }}
	budget := flexCandidateBudget{rows: 10_000, bytes: 1 << 30}
	got, err := flexWindowsOverBudget(context.Background(), windowSegments, "@a:[-inf 5]", budget, table.last, table.count)
	if err != nil || !got.over {
		t.Fatalf("outcome %+v, %v; want a proven refusal", got, err)
	}
	// The outcome's lower bounds are the proof: refused, and at most the set.
	if got.lower == nil || !got.lower.refused(budget) || got.lower.counts[0] > table.total() {
		t.Fatalf("lower bounds %+v of %d rows", got.lower, table.total())
	}
	// 10,000 rows need 11 windows of about 986: two waves, not 100 windows.
	if got.counted > 3*flexUnionWorkers || table.calls.Load() > 3*flexUnionWorkers {
		t.Fatalf("counted %d windows (%d calls) to prove a refusal", got.counted, table.calls.Load())
	}
	if table.peak.Load() > flexUnionWorkers {
		t.Fatalf("%d windows counted at once, want at most %d", table.peak.Load(), flexUnionWorkers)
	}
}

func TestFlexWindowsNeverRefuseASetWithinBudget(t *testing.T) {
	lowerWindows(t, 1000)
	for _, c := range []struct {
		name  string
		match func(int64) bool
	}{
		{"exactly the budget", func(id int64) bool { return id <= 10_000 }},
		{"just under, spread", func(id int64) bool { return id%10 == 0 }},
		{"clustered at the end", func(id int64) bool { return id > 90_001 }},
	} {
		table := &windowTable{t: t, last: 100_000, match: c.match}
		budget := flexCandidateBudget{rows: table.total(), bytes: 1 << 30}
		got, err := flexWindowsOverBudget(context.Background(), windowSegments, "@a:[1 2]", budget, table.last, table.count)
		if err != nil || got.over {
			t.Fatalf("%s: outcome %+v, %v for %d rows within a %d-row budget", c.name, got, err, table.total(), budget.rows)
		}
	}
}

func TestFlexWindowsStopForASmallSet(t *testing.T) {
	lowerWindows(t, 1000)
	// TPC-DS Q44's shape: a sixth of the rows, well within the budget.
	table := &windowTable{t: t, last: 100_000, match: func(id int64) bool { return id%6 == 4 }}
	budget := flexCandidateBudget{rows: 50_000, bytes: 1 << 30}
	got, err := flexWindowsOverBudget(context.Background(), windowSegments, "@s:[4 4]", budget, table.last, table.count)
	if err != nil || got.over {
		t.Fatalf("outcome %+v, %v", got, err)
	}
	// One wave estimates 16,667 rows, within 50,000: the rest are counted
	// exactly by the caller. Windows in flight when it stops finish.
	if got.counted > 2*flexUnionWorkers || table.calls.Load() > 2*flexUnionWorkers {
		t.Fatalf("counted %d windows (%d calls) for a small set", got.counted, table.calls.Load())
	}
}

func TestFlexWindowsStopJustUnderTheBudget(t *testing.T) {
	lowerWindows(t, 1000)
	// TPC-H Q3's orders: 727,000 of the 750,000-row budget at SF1. Counting
	// every window could not prove a refusal, and the exact count follows,
	// so one wave is all it may cost.
	table := &windowTable{t: t, last: 100_000, match: func(id int64) bool { return id%200 < 97 }}
	budget := flexCandidateBudget{rows: 50_000, bytes: 1 << 30}
	got, err := flexWindowsOverBudget(context.Background(), windowSegments, "@d:[-inf 9204]", budget, table.last, table.count)
	if err != nil || got.over || got.lower != nil {
		t.Fatalf("outcome %+v, %v for %d rows within a %d-row budget", got, err, table.total(), budget.rows)
	}
	if got.counted > 2*flexUnionWorkers || table.calls.Load() > 2*flexUnionWorkers {
		t.Fatalf("counted %d windows (%d calls) for a set at %d%% of the budget", got.counted, table.calls.Load(), 100*table.total()/budget.rows)
	}
}

// A refusal of a parallel reader's shared budget proves its scan budget's
// (flexReaderPlan): the scan budget is no larger in rows or key bytes.
func TestFlexScanBudgetWithinSharedBudgets(t *testing.T) {
	for _, b := range []flexCandidateBudget{flexSharedCandidates, flexSharedCandidatesMax, flexSharedCandidatesSplitMax} {
		if flexScanCandidates.rows > b.rows || flexScanCandidates.bytes > b.bytes {
			t.Fatalf("scan budget %+v exceeds shared budget %+v", flexScanCandidates, b)
		}
	}
	lower := &flexCandidateCounts{segments: windowSegments, counts: []int64{flexSharedCandidates.rows + 1}}
	if !lower.refused(flexSharedCandidates) || !lower.refused(flexScanCandidates) {
		t.Fatal("a shared refusal does not prove the scan budget's")
	}
}

func TestFlexWindowsKeepTheExactCountOtherwise(t *testing.T) {
	lowerWindows(t, 1000)
	broad := func(id int64) bool { return true }
	budget := flexCandidateBudget{rows: 10, bytes: 1 << 30}
	for _, c := range []struct {
		name  string
		query string
		last  int64
		fail  func(int64) (bool, error)
		calls int64 // at most
	}{
		{"a union", "@a:{x|y}", 100_000, nil, 0},
		{"fewer than flexWindowMin windows", "@a:[1 2]", 3_000, nil, 0},
		{"sparse counter below the precision boundary", "@a:[1 2]", exactDoubleLimit - 1, nil, 0},
		{"maximum row ID", "@a:[1 2]", math.MaxInt64, nil, 0},
		{"a warning", "@a:[1 2]", 100_000, func(int64) (bool, error) { return false, nil }, flexUnionWorkers},
		{"an error", "@a:[1 2]", 100_000, func(int64) (bool, error) { return false, errors.New("ERR syntax") }, flexUnionWorkers},
	} {
		table := &windowTable{t: t, last: c.last, match: broad, fail: c.fail}
		got, err := flexWindowsOverBudget(context.Background(), windowSegments, c.query, budget, c.last, table.count)
		if err != nil || got.over || table.calls.Load() > c.calls {
			t.Fatalf("%s: outcome %+v, %v after %d calls; want no refusal", c.name, got, err, table.calls.Load())
		}
	}
}

func TestFlexWindowsReportCancellation(t *testing.T) {
	lowerWindows(t, 1000)
	ctx, cancel := context.WithCancel(context.Background())
	table := &windowTable{t: t, last: 100_000, match: func(int64) bool { return true }}
	table.fail = func(call int64) (bool, error) {
		if call == 2 {
			cancel()
			return false, fmt.Errorf("read: %w", context.Canceled)
		}
		return true, nil
	}
	got, err := flexWindowsOverBudget(ctx, windowSegments, "@a:[1 2]", flexCandidateBudget{rows: 1 << 40, bytes: 1 << 50}, table.last, table.count)
	if err == nil || got.over {
		t.Fatalf("outcome %+v, %v; want the statement's cancellation", got, err)
	}
}

func TestFlexWindowsSumEachSourceSeparately(t *testing.T) {
	lowerWindows(t, 1000)
	// Two sources whose prefixes cost key bytes: each source's lower bound
	// counts toward the budget with its own prefix, as the exact count does.
	segs := []snapshotSegment{{Prefix: "a:", Index: "ia"}, {Prefix: "bbbbbbbbbbbbbbbb:", Index: "ib"}}
	table := &windowTable{t: t, last: 10_000, match: func(id int64) bool { return id%2 == 0 }}
	// Exactly the complete set's key bytes: within budget.
	budget := flexCandidateBudget{rows: 1 << 30}
	for _, seg := range segs {
		budget.bytes += table.total() * (int64(len(seg.Prefix)) + 19)
	}
	exact := &flexCandidateCounts{segments: segs, counts: []int64{table.total(), table.total()}}
	if exact.refused(budget) {
		t.Fatal("fixture: the exact counts are refused")
	}
	got, err := flexWindowsOverBudget(context.Background(), segs, "@a:[1 2]", budget, table.last, table.count)
	if err != nil || got.over {
		t.Fatalf("within budget: %+v, %v", got, err)
	}
	// Half the bytes: refused once enough of both sources is counted.
	budget.bytes /= 2
	if got, err = flexWindowsOverBudget(context.Background(), segs, "@a:[1 2]", budget, table.last, table.count); err != nil || !got.over {
		t.Fatalf("over budget: %+v, %v", got, err)
	}
}
