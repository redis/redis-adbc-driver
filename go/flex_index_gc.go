// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"time"
)

// Search on Flex writes one disk entry per indexed document and merges them
// later, in disk GC cycles that the server schedules and clients cannot start
// on Redis Software. A cycle that runs while a query holds a snapshot of the
// index merges nothing, and the server starts no later cycle until enough new
// changes arrive, so the index can stay uncompacted for good (#809). The
// end-of-publication indexed-row-ID proof is such a query: on a large
// uncompacted index it holds its snapshot for tens of seconds.
//
// A fresh private final index has no other reader before publication. For a
// large one, let one GC cycle complete before the proof, so the cycle that
// follows population runs with no query open on the index. The wait is bounded
// and only orders the proof; the proof itself is unchanged and still decides
// publication.
const (
	// Covers the next cycle: the first comes about 5 to 10 minutes after
	// FT.CREATE, later ones about 10 minutes after the previous one.
	flexIndexGCWaitLimit = 15 * time.Minute
	// Left for the proof and publication before the statement deadline.
	flexIndexGCWaitReserve = 2 * time.Minute
)

var (
	// Smaller indexes have short proofs and cheap uncompacted reads.
	flexIndexGCWaitRows int64 = 1_000_000
	flexIndexGCPoll           = time.Second
)

// Wait, when it applies, until FT.INFO reports a GC cycle completed after
// readiness (gc_stats.total_cycles above cycles). It returns whether it polled,
// so the caller rechecks readiness before the proof. Only cancellation is an
// error: any other FT.INFO outcome ends the wait, and the caller's readiness
// loop classifies it. Reaching the bound is not an error either.
func (s *store) awaitFlexIndexGCCycle(ctx context.Context, index string, count int64, info indexInfo) (bool, error) {
	if !s.flexEnabled() || count < flexIndexGCWaitRows || !info.gcKnown {
		return false, nil
	}
	until := time.Now().Add(flexIndexGCWaitLimit)
	if deadline, ok := ctx.Deadline(); ok {
		until = minTime(until, deadline.Add(-flexIndexGCWaitReserve))
	}
	waited := false
	for {
		left := time.Until(until)
		if left <= 0 {
			return waited, nil
		}
		timer := time.NewTimer(min(flexIndexGCPoll, left))
		select {
		case <-ctx.Done():
			timer.Stop()
			return waited, ctx.Err()
		case <-timer.C:
		}
		waited = true
		reply, err := s.searchDo(ctx, index, "FT.INFO", index).Result()
		if err != nil {
			return waited, nil
		}
		now := indexInfoOf(reply)
		if !now.gcKnown || now.gcCycles > info.gcCycles {
			return waited, nil
		}
	}
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}
