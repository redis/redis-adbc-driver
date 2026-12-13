// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"sync"
)

// A blocked Arrow module command owns its socket until it replies. Two
// independently leased sockets let the module's two native workers process
// separate page waves without putting more workers into its queue.
func (e *executor) readParallelSemiWitnesses(ctx context.Context, read semiWitnessRead) ([]*semiWitnessSet, semiWitnessReceipt, bool) {
	if os.Getenv("REDIS_ARROW_PARALLEL_WITNESS_WAVES") != "1" || e.workerBudget == nil ||
		len(read.pages) < 8*arrowSegmentKeysetPages {
		return nil, semiWitnessReceipt{}, false
	}
	grant := e.workerBudget.tryAcquireBounded(e.queryWorkers, 2)
	if grant == 0 {
		return nil, semiWitnessReceipt{}, false
	}
	defer e.workerBudget.release(grant)
	if grant < 2 {
		return nil, semiWitnessReceipt{}, false
	}
	left, right := read, read
	batches := (len(read.pages) + arrowSegmentKeysetPages - 1) / arrowSegmentKeysetPages
	mid := (batches + 1) / 2 * arrowSegmentKeysetPages
	left.pages, right.pages = read.pages[:mid], read.pages[mid:]
	type laneResult struct {
		sets       []*semiWitnessSet
		receipt    semiWitnessReceipt
		ok         bool
		panicValue any
	}
	var results [2]laneResult
	var workers sync.WaitGroup
	for i, lane := range [2]semiWitnessRead{left, right} {
		workers.Add(1)
		go func() {
			defer workers.Done()
			defer func() { results[i].panicValue = recover() }()
			results[i].sets, results[i].receipt, results[i].ok = lane.run(ctx, true)
		}()
	}
	workers.Wait()
	for _, result := range results {
		if result.panicValue != nil {
			panic(result.panicValue)
		}
	}
	// Each lane owns its maps and uses the caller's context and snapshot pin.
	// Wait for both even after a failure before falling back to the serial read.
	if !results[0].ok || !results[1].ok || snapshotOf(ctx).pin.valid(ctx) != nil {
		return nil, semiWitnessReceipt{}, false
	}
	sets := results[0].sets
	mergeSemiWitnessLanes(sets, results[1].sets)
	a, b := results[0].receipt, results[1].receipt
	return sets, semiWitnessReceipt{
		replyBytes: a.replyBytes + b.replyBytes, requestKeyBytes: a.requestKeyBytes + b.requestKeyBytes,
		waves: a.waves + b.waves, streamed: a.streamed + b.streamed, cursorHits: a.cursorHits + b.cursorHits,
		compactReplies: a.compactReplies + b.compactReplies, parallelLanes: 2,
	}, true
}

func mergeSemiWitnessLanes(dst, src []*semiWitnessSet) {
	for i, set := range src {
		for key, bound := range set.ranges {
			dst[i].addRange(key, bound.min, bound.max)
		}
	}
}
