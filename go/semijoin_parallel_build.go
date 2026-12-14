// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"io"
	"math"
	"sync"
	"sync/atomic"

	goredis "github.com/redis/go-redis/v9"
)

// flexBuildRangeRows is the row-ID span one worker reads at a time in a
// parallel Flex whole read (visitFlexParallelRows); flexBuildAhead bounds how
// many ranges past the one being visited may be read and held.
const (
	flexBuildRangeRows = 16384
	flexBuildAhead     = 8
)

// testFlexBuildRangeRows overrides flexBuildRangeRows in tests, so a small
// table spans several ranges.
var testFlexBuildRangeRows int64

// visitFlexParallelRows is visitSelectRows's cursor read for a plain SELECT
// on one Flex managed table with no Search filter, which reads the table's
// whole exact directories anyway (TPC-H Q4's EXISTS over lineitem, built
// whole on Flex). Disjoint row-ID ranges are read by parallel workers, each
// through openScan's own exact-directory path: newest-version visibility,
// tombstones and the complete predicate on every row. The select items of
// each range's rows are visited in range order, which is the serial scan's
// ascending row-ID order, so visit sees exactly the serial sequence.
//
// Workers come only from capacity free now (tryAcquireBounded): a build
// evaluated inside a parallel reader of its own statement keeps the serial
// read rather than wait for itself. handled false leaves the serial read.
func (e *executor) visitFlexParallelRows(ctx context.Context, plan *selectPlan, req scanRequest, params []Value, visit func([]Value) error) (handled bool, resultErr error) {
	meta := req.meta
	if !e.store.flexSnapshotTable(meta) || !e.parallelTableEligible(ctx, meta) || req.where.query != "*" ||
		req.where.keys != nil || req.where.none || req.ranges != nil || req.flexCandidates != nil ||
		len(req.sortBy) > 0 || req.limit != nil || req.late != nil || req.visibility != nil ||
		req.livePartition != nil || req.unmanagedPartition != nil || req.streamJoin {
		return false, nil
	}
	predicate := req.where.original
	if predicate == nil {
		predicate = req.where.residual
	}
	// Only column references, literals and comparisons: nothing that keeps
	// statement state (subqueries, sequences, volatile calls) is evaluated
	// on several workers.
	if !parallelPredicate(predicate) {
		return false, nil
	}
	for _, it := range plan.items {
		if !parallelPredicate(it.expr) {
			return false, nil
		}
	}
	span := int64(flexBuildRangeRows)
	if testFlexBuildRangeRows > 0 {
		span = testFlexBuildRangeRows
	}
	last, err := e.store.rowSequence(ctx, meta)
	if errors.Is(err, goredis.Nil) {
		return false, nil
	}
	if err != nil {
		return true, wrapRedis(err, "reading semi-join build row sequence failed")
	}
	if last < 2*span {
		return false, nil
	}
	ranges := int((last + span - 1) / span)
	grant := e.workerBudget.tryAcquireBounded(e.queryWorkers, ranges)
	if grant < 2 {
		if grant > 0 {
			e.workerBudget.release(grant)
		}
		return false, nil
	}
	defer e.workerBudget.release(grant)
	if e.workerGrant != nil {
		e.workerGrant.Store(int64(grant))
	}
	scope := snapshotOf(ctx)
	child, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	type rangeResult struct {
		rows [][]Value
		err  error
		done chan struct{}
	}
	results := make([]*rangeResult, ranges)
	for i := range results {
		results[i] = &rangeResult{done: make(chan struct{})}
	}
	// window holds one token per range being read or waiting to be visited.
	window := make(chan struct{}, grant+flexBuildAhead)
	var next atomic.Int64
	var wg sync.WaitGroup
	var panicMu sync.Mutex
	var panicValue any
	for w := 0; w < grant; w++ {
		local := *e
		local.cache = newExecCache()
		wg.Add(1)
		go func(local *executor) {
			defer wg.Done()
			for {
				select {
				case window <- struct{}{}:
				case <-child.Done():
					return
				}
				i := int(next.Add(1) - 1)
				if i >= ranges {
					<-window
					return
				}
				res := results[i]
				func() {
					defer close(res.done)
					defer func() {
						if r := recover(); r != nil {
							panicMu.Lock()
							if panicValue == nil {
								panicValue = r
							}
							panicMu.Unlock()
							res.err = errStarProbeStopped
							cancel(errStarProbeStopped)
						}
					}()
					lo := int64(i)*span + 1
					hi := lo + span - 1
					if i == ranges-1 {
						hi = math.MaxInt64 // the tail, as partitioned aggregates read it
					}
					r := req
					r.ranges = &rowIDRangeScan{lo: lo, hi: hi}
					res.rows, res.err = local.readRangeItems(child, plan, r, params)
					if res.err != nil {
						cancel(res.err)
					}
				}()
			}
		}(&local)
	}
	defer wg.Wait()
	// fail stops the workers and waits for them: a range no worker took yet
	// never completes, so the visit loop must not wait for it. The first
	// worker failure is the pool's cause; a panic is re-raised here.
	fail := func(err error) (bool, error) {
		if err != nil {
			cancel(err)
		} else {
			cancel(errStarProbeStopped)
		}
		wg.Wait()
		if panicValue != nil {
			panic(panicValue)
		}
		if perr := poolErr(ctx, child); perr != nil {
			return true, perr
		}
		return true, err
	}
	for i, res := range results {
		select {
		case <-res.done:
		case <-child.Done():
			// A worker's failure, or the caller's cancellation.
			return fail(nil)
		}
		if res.err != nil {
			return fail(res.err)
		}
		for _, row := range res.rows {
			if err := visit(row); err != nil {
				return fail(err)
			}
		}
		results[i] = nil
		<-window
	}
	if scope != nil && scope.pin != nil {
		if err := scope.pin.valid(ctx); err != nil {
			return true, err
		}
	}
	subqueryStats.flexParallelReads.Add(1)
	return true, nil
}

// readRangeItems reads one row-ID range of req through openScan and returns
// its rows' select items, in scan order.
func (e *executor) readRangeItems(ctx context.Context, plan *selectPlan, req scanRequest, params []Value) ([][]Value, error) {
	it, err := e.openScan(ctx, req, params)
	if err != nil {
		return nil, err
	}
	defer it.close(ctx)
	env := e.newEnv(ctx, plan.meta.types(), params)
	var out [][]Value
	for {
		_, rows, err := it.next(ctx)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			env.row = r
			vals, err := evalItems(env, plan.items)
			if err != nil {
				return nil, err
			}
			out = append(out, vals)
		}
	}
}
