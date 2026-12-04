// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"math"
	"math/bits"
	"strings"
	"sync"
)

// A complete Flex candidate count (completeFlexCandidateCounts) is one
// FT.SEARCH, which one Search worker evaluates by visiting every match. TPC-H
// Q1's `l_shipdate` filter keeps 5,916,591 of lineitem's 6,001,215 rows at
// SF1: its count took 21.5 s, about 3.6 µs per match, before the 1,000,000-row
// shared budget refused it and the partitioned aggregate read the exact
// directories it would have read anyway.
//
// flexCandidatesOverBudget proves such a refusal sooner. It counts the query
// in disjoint row-ID windows, `(query) @__rowid:[lo hi]`, several at once on
// Search's workers. A row has one row ID, so the windows' counts sum to at
// most the query's count in each source: once the windows counted so far
// exceed the budget (flexCandidateCounts.refused), so does the complete set.
// Only that proof is used. Counts are never taken as the complete count, and
// every other outcome keeps the existing exact count.
//
// A refusal never changes what is read: partitions then read exact
// directories, as a refused complete count makes them do. So a window's
// count needs no index proofs of its own; a wrong count could only cost
// time, never a row.
var (
	// flexWindowRows is the row IDs one window counts. Tests may lower it.
	flexWindowRows int64 = 65536
	// flexWindowMin is the fewest windows a table must span to be counted in
	// windows; smaller tables are counted whole, as before.
	flexWindowMin int64 = 4
)

// flexWindowSmall is how small, as a fraction of the budget, a set must look
// once a wave of windows is counted for the windows to stop: it is then
// counted exactly, whatever the remaining windows hold. Rows and key bytes
// both count, as in the refusal.
const flexWindowSmallNum, flexWindowSmallDen = 3, 4

// flexWindowOutcome is what flexCandidatesOverBudget found: over is the
// proven refusal, counted the windows counted.
type flexWindowOutcome struct {
	over    bool
	counted int
}

// flexWindowCount counts query in one source's row-ID window: n, or
// conclusive false for a reply that is not a complete count (a warning).
type flexWindowCount func(ctx context.Context, seg snapshotSegment, query string) (n int64, conclusive bool, err error)

// flexCandidatesOverBudget reports whether budget provably refuses query's
// complete candidates in m, whose row IDs are at most last. It does not
// apply, and reports false, without a plain Flex index, for a table spanning
// fewer than flexWindowMin windows, or for a query with a union: each union
// term costs milliseconds per evaluation with Flex, whatever it matches, so
// windows would multiply that cost.
func (s *store) flexCandidatesOverBudget(ctx context.Context, m *tableMeta, query string, budget flexCandidateBudget, last int64) (flexWindowOutcome, error) {
	filter := newSnapshotPageFilter(ctx, s, m, query)
	if filter == nil {
		return flexWindowOutcome{}, nil
	}
	return flexWindowsOverBudget(ctx, filter.segments, query, budget, last, func(ctx context.Context, seg snapshotSegment, query string) (int64, bool, error) {
		node, err := s.search(ctx, seg.Index)
		if err != nil {
			return 0, false, err
		}
		reply, err := node.Do(ctx, "FT.SEARCH", seg.Index, query, "NOCONTENT", "LIMIT", 0, 0, "TIMEOUT", 0, "DIALECT", 2).Result()
		if err != nil {
			return 0, false, err
		}
		if snapshotReplyWarning(reply) {
			return 0, false, nil
		}
		n, err := parseSearchCount(reply)
		if err != nil || n < 0 {
			return 0, false, nil
		}
		return n, true, nil
	})
}

// flexWindowsOverBudget is flexCandidatesOverBudget's counting, with count
// reading one window. Windows are counted flexUnionWorkers at a time, in an
// order that spreads each wave over the row IDs (flexWindowOrder). It stops
// at the first of:
//   - **A proof.** The counts so far, as each source's count, are refused by
//     budget: over.
//   - **A small set.** After a wave, the counts scaled to every window
//     estimate under flexWindowSmall of budget: the set may fit, so the
//     caller counts it exactly.
//   - **An inconclusive window:** a warning or an error. The caller then
//     counts exactly, as before; the statement's own cancellation is returned.
//   - **The last window.**
//
// Windows already being counted finish before it returns.
func flexWindowsOverBudget(ctx context.Context, segments []snapshotSegment, query string, budget flexCandidateBudget, last int64, count flexWindowCount) (flexWindowOutcome, error) {
	windows := (last + flexWindowRows - 1) / flexWindowRows
	if len(segments) == 0 || windows < flexWindowMin || flexWindowUnion(query) {
		return flexWindowOutcome{}, nil
	}
	type job struct {
		seg    int
		window int64
	}
	var jobs []job
	for _, w := range flexWindowOrder(windows) {
		for i := range segments {
			jobs = append(jobs, job{i, w})
		}
	}
	lower := make([]int64, len(segments))
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		out  flexWindowOutcome
		stop bool
	)
	slots := make(chan struct{}, flexUnionWorkers)
	for _, j := range jobs {
		slots <- struct{}{}
		mu.Lock()
		halt := stop
		mu.Unlock()
		if halt || ctx.Err() != nil {
			<-slots
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			n, conclusive, err := count(ctx, segments[j.seg], flexWindowQuery(query, j.window, windows))
			mu.Lock()
			defer mu.Unlock()
			if stop {
				return
			}
			if err != nil || !conclusive {
				stop = true // the caller counts the set whole, as before
				return
			}
			out.counted++
			lower[j.seg] += n
			if (&flexCandidateCounts{segments: segments, counts: lower}).refused(budget) {
				out.over, stop = true, true
				return
			}
			// Once a wave is in, stop when the set looks small: its counts so
			// far, scaled to every window and by flexWindowSmall's inverse,
			// would still fit the budget.
			if out.counted >= flexUnionWorkers {
				estimate := make([]int64, len(lower))
				for i, v := range lower {
					scaled := float64(v) * float64(len(jobs)) / float64(out.counted) * flexWindowSmallDen / flexWindowSmallNum
					estimate[i] = int64(min(math.Ceil(scaled), math.MaxInt64/2))
				}
				if !(&flexCandidateCounts{segments: segments, counts: estimate}).refused(budget) {
					stop = true
				}
			}
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		// The statement was cancelled: report that, not a window's error.
		return flexWindowOutcome{counted: out.counted}, cancelled(ctx)
	}
	return out, nil
}

// flexWindowQuery is query within window w of windows: row IDs
// [w*flexWindowRows+1, (w+1)*flexWindowRows], the first window from -inf and
// the last to +inf, so together they hold every row ID exactly once.
func flexWindowQuery(query string, w, windows int64) string {
	lo, hi := "-inf", "+inf"
	if w > 0 {
		lo = fmt.Sprint(w*flexWindowRows + 1)
	}
	if w < windows-1 {
		hi = fmt.Sprint((w + 1) * flexWindowRows)
	}
	return fmt.Sprintf("(%s) @%s:[%s %s]", query, rowIDField, lo, hi)
}

// flexWindowOrder is 0..windows-1 in bit-reversed order, so each wave of
// windows samples the whole row-ID range rather than its start.
func flexWindowOrder(windows int64) []int64 {
	width := bits.Len64(uint64(windows - 1))
	out := make([]int64, 0, windows)
	for i := uint64(0); i < 1<<width; i++ {
		// width 0 shifts by 64, which is 0 in Go: the one window.
		if w := int64(bits.Reverse64(i) >> (64 - width)); w < windows {
			out = append(out, w)
		}
	}
	return out
}

// flexWindowUnion reports whether query may hold a union (`|` outside
// quotes or escapes), or is too large to repeat: it is then counted whole.
func flexWindowUnion(query string) bool {
	if len(query) > 4096 {
		return true
	}
	quoted := false
	for i := 0; i < len(query); i++ {
		switch c := query[i]; {
		case c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case !quoted && c == '|':
			return true
		}
	}
	return strings.Contains(query, "~")
}
