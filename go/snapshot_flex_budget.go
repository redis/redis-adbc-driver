// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"

	"github.com/apache/arrow-adbc/go/adbc"
)

// flexCandidateBudget bounds one complete Flex candidate materialization: its
// candidate count and the key bytes of its Search replies.
type flexCandidateBudget struct{ rows, bytes int64 }

var (
	// flexScanCandidates bounds a scan that discovers its own candidates. A
	// range-bounded reader (a partition or aggregate range worker) discovers
	// the complete set and keeps its range, so this stays small.
	flexScanCandidates = flexCandidateBudget{rows: snapshotFlexCandidateCap, bytes: snapshotFlexCandidateBytes}
	// flexSharedCandidates bounds a parallel reader's coordinator, which
	// discovers the complete set once and gives each worker a row-ID slice
	// (sharedFlexCandidates).
	flexSharedCandidates = flexCandidateBudget{rows: snapshotFlexSharedCandidateCap, bytes: snapshotFlexSharedCandidateBytes}
	// flexSharedCandidatesMax caps flexSharedFor: Search's default result
	// limit (search-max-search-results, 1,000,000), with key bytes in
	// proportion to flexSharedCandidates'.
	flexSharedCandidatesMax = flexCandidateBudget{rows: 1_000_000,
		bytes: snapshotFlexSharedCandidateBytes * 1_000_000 / snapshotFlexSharedCandidateCap}
	// flexSharedCandidatesSplitMax caps flexSharedSplitFor: twice
	// flexSharedCandidatesMax, which bounds one materialization's client
	// memory, not Search's reply.
	flexSharedCandidatesSplitMax = flexCandidateBudget{rows: 2 * flexSharedCandidatesMax.rows, bytes: 2 * flexSharedCandidatesMax.bytes}
)

// flexSharedFor is the shared budget of a parallel reader of m: up to half
// of m's rows (starRows) for a table with more than twice
// flexSharedCandidates' rows, at most flexSharedCandidatesMax, with key bytes
// in proportion; flexSharedCandidates otherwise. A filter that keeps half of a
// large table still reads half its rows as candidates instead of all of its
// directory: TPC-DS Q78's year 2000 is 576,000 of store_sales' 2.88M rows at
// SF1, over flexSharedCandidates' 524,288. Each candidate costs about as much
// to fetch from Search as a row ID in a directory page, so the budget never
// admits more than half of the rows. Search refusing a larger LIMIT (a lower
// search-max-search-results) still falls back, as before.
func flexSharedFor(m *tableMeta) flexCandidateBudget {
	b, top := flexSharedCandidates, flexSharedCandidatesMax
	rows, ok := starRows(m)
	if !ok || rows/2 <= b.rows || top.rows <= b.rows {
		return b
	}
	n := min(rows/2, top.rows)
	return flexCandidateBudget{rows: n, bytes: max(b.bytes, top.bytes/top.rows*n)}
}

// flexSharedSplitFor is a parallel reader's shared budget for query: when its
// key union can be read as batches under Search's result limit
// (flexUnionSplittable), which caps flexSharedFor (flexSharedCandidatesMax),
// the budget is up to half of m's rows, at most flexSharedCandidatesSplitMax.
// SSB Q3.1's ASIA suppliers and dates keep 1.23M of lineorder's 6.0M rows at
// SF1; over the limit, it read all 6.0M. Otherwise it is flexSharedFor(m).
func flexSharedSplitFor(m *tableMeta, query string) flexCandidateBudget {
	b, top := flexSharedFor(m), flexSharedCandidatesSplitMax
	rows, ok := starRows(m)
	if !ok || !flexUnionSplittable(query) || rows/2 <= b.rows || top.rows <= b.rows {
		return b
	}
	n := min(rows/2, top.rows)
	return flexCandidateBudget{rows: n, bytes: max(b.bytes, top.bytes/top.rows*n)}
}

func (b flexCandidateBudget) add(prefix string, count, total, keyBytes int64) (int64, int64, bool) {
	if count < 0 || total > b.rows || keyBytes > b.bytes {
		return b.rows + 1, b.bytes + 1, true
	}
	width := int64(len(prefix)) + 19
	if count > b.rows-total || count > b.bytes/width {
		return b.rows + 1, b.bytes + 1, true
	}
	bytes := keyBytes + count*width
	if bytes > b.bytes {
		return b.rows + 1, b.bytes + 1, true
	}
	return total + count, bytes, false
}
func completeSnapshotCount(reply any, seg snapshotSegment) (int64, error) {
	if snapshotReplyWarning(reply) {
		return 0, errorf(adbc.StatusIO, "partial snapshot candidate count")
	}
	count, err := parseSearchCount(reply)
	if err != nil {
		return 0, err
	}
	keys, err := parseSearchKeys(reply)
	if err != nil {
		return 0, err
	}
	if count < 0 || count > seg.Rows || len(keys) != 0 {
		return 0, errorf(adbc.StatusIO, "invalid snapshot candidate count")
	}
	return count, nil
}

// flexCandidateCounts are every source's complete candidate count for one
// query, read between two key checks (completeFlexCandidateCounts).
type flexCandidateCounts struct {
	segments []snapshotSegment
	counts   []int64
}

func (c *flexCandidateCounts) total() int64 {
	var n int64
	for _, v := range c.counts {
		n += v
	}
	return n
}

// refused reports whether budget refuses the complete set, as the
// materialization would.
func (c *flexCandidateCounts) refused(budget flexCandidateBudget) bool {
	var total, keyBytes int64
	over := false
	for i, seg := range c.segments {
		var refused bool
		total, keyBytes, refused = budget.add(seg.Prefix, c.counts[i], total, keyBytes)
		over = over || refused
	}
	return over
}

// completeFlexCandidateCounts counts a query's complete candidates in every
// source without fetching them. nil means the complete-candidate path does not
// apply (no plain Flex index) or Search refused a count with its own result
// limit; unknown replies fail.
func (s *store) completeFlexCandidateCounts(ctx context.Context, m *tableMeta, query string) (*flexCandidateCounts, error) {
	filter := newSnapshotPageFilter(ctx, s, m, query)
	if filter == nil {
		return nil, nil
	}
	if err := s.checkKeys(ctx, m, false); err != nil {
		return nil, err
	}
	out := &flexCandidateCounts{segments: filter.segments}
	for _, seg := range filter.segments {
		reply, err := completeSnapshotSearch(ctx, s, seg, query, 0)
		if err == errCompleteSnapshotLimit {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		count, err := completeSnapshotCount(reply, seg)
		if err != nil {
			return nil, err
		}
		out.counts = append(out.counts, count)
	}
	if err := s.checkKeys(ctx, m, false); err != nil {
		return nil, err
	}
	return out, nil
}
