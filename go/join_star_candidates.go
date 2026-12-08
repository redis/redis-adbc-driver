// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import "context"

// With Flex, a selective fact or large dimension filter used to read its
// complete Search candidates in one serial scan, and a filter over the
// candidate budget read the whole table. Cold flash reads are slow per
// connection, so either way a parallel reader's filter cost far more than its
// candidates. sharedFlexCandidates discovers the complete candidate set once,
// under the larger shared budget, and the reader's workers each scan a
// row-ID slice of it (snapshotCandidateScan.split). Every slice still
// resolves newest-version visibility, fetches its rows and checks the
// complete predicate on each one, exactly like the serial candidate scan.

// flexReaderPlan evaluates a parallel reader's Flex filter once
// (fetchCompleteFlexCandidates). over proves the ordinary scan budget refuses
// its complete candidates (flexCandidateCounts.refused), so the reader uses
// exact-directory ranges. Otherwise, a set within its shared budget that
// fills at least two chunks is materialized once (cands, bounds). Neither:
// the reader keeps its existing plan. The budget is flexSharedSplitFor: a
// large table's query with a splittable key union is read as batches under
// Search's result limit (completeSnapshotSearch) from the start. On the SSB
// SF1 Flex fixture, Q3.1's 1.23M lineorder candidates took 22.9 s as one
// FT.SEARCH, refused, and 13.0 s as 3 batches at a time. If Search refuses
// the fetch size (its own result limit, or a batch over it), the filter is
// counted first, then fetched within flexSharedFor(view), so a skewed union
// is not split again.
//
// That fetch visits every match and returns up to budget's keys, which a
// broad filter's refusal discards: 12.8 s for TPC-H Q3's lineitem ship dates
// at SF1. Row-ID windows are counted first (flexCandidatesOverBudget). When
// they prove budget's refusal, their lower bounds prove the scan budget's
// too, so the reader reads exact-directory ranges without the fetch.
//
// A correlated subquery's streamed join (e.outer) skips the windows and
// fetches at once, as before them: it runs once per distinct set of outer
// values (subqueryRows), and its filter holds the correlation's equality, so
// the windows' wave rarely proves anything and its cost repeats for every
// run. TPC-H Q2's minimum supply cost runs for each of 460 parts at SF1.
// With windows, each run read partsupp's row sequence, counted 6 of its 13
// windows and sent about 5 more before its fetch selected the part's four
// rows: 5,472 more commands, 25 more worker-seconds of Redis round trips and
// 5 s more for the query.
func (e *executor) flexReaderPlan(ctx context.Context, view *tableMeta, query string) (cands *snapshotCandidateScan, bounds [][2]string, over bool, err error) {
	return flexReaderPlanOn(ctx, e.store, e.diagnostics, view, query, e.outer == nil)
}

// flexReaderPlanOn is flexReaderPlan for store s, reporting its windows to
// diag (atomic counters; nil-safe). Only with prove does it count windows;
// otherwise the fetch decides. It uses no other executor state, so a
// prefetch (startFactPrefetch) may run it on its own goroutine.
func flexReaderPlanOn(ctx context.Context, s *store, diag *executionDiagnostics, view *tableMeta, query string, prove bool) (cands *snapshotCandidateScan, bounds [][2]string, over bool, err error) {
	if s == nil || !s.flexEnabled() || query == "" || query == "*" {
		return nil, nil, false, nil
	}
	budget := flexSharedSplitFor(view, query)
	if prove {
		if last, err := s.rowSequence(ctx, view); err == nil {
			windows, err := s.flexCandidatesOverBudget(ctx, view, query, budget, last)
			diag.addWindows(windows)
			if err != nil {
				return nil, nil, false, err
			}
			if windows.over {
				return nil, nil, windows.lower.refused(flexScanCandidates), nil
			}
		}
	}
	cands, counts, err := fetchCompleteFlexCandidates(ctx, s, view, query, budget)
	if err != nil {
		return nil, nil, false, err
	}
	if counts == nil {
		budget = flexSharedFor(view)
		if counts, err = s.completeFlexCandidateCounts(ctx, view, query); err != nil || counts == nil {
			return nil, nil, false, err
		}
		if !counts.refused(budget) && counts.total() >= 2*starChunkRows {
			cands, bounds, err = sharedFlexCandidates(ctx, s, view, query, counts, budget)
			return cands, bounds, counts.refused(flexScanCandidates), err
		}
		cands = nil
	}
	over = counts.refused(flexScanCandidates)
	if cands == nil || counts.total() < 2*starChunkRows {
		return nil, nil, over, nil
	}
	if bounds = cands.chunkBounds(int(starChunkRows)); len(bounds) < 2 {
		return nil, nil, over, nil
	}
	return cands, bounds, over, nil
}

// sharedFlexCandidates returns a Flex filter's complete candidates and their
// row-ID chunks of at most starChunkRows IDs. It returns nil, and the caller
// keeps its existing plan, without a plain index, when the set exceeds
// budget or Search's own result limit, or when it fills fewer than two
// chunks. counts are flexReaderPlan's, so the fetch is the only further
// evaluation of query (openFlexSnapshotCandidatesCounted).
func sharedFlexCandidates(ctx context.Context, s *store, view *tableMeta, query string, counts *flexCandidateCounts, budget flexCandidateBudget) (*snapshotCandidateScan, [][2]string, error) {
	cands, err := openFlexSnapshotCandidatesCounted(ctx, s, view, query, nil, nil, budget, counts)
	if err != nil || cands == nil {
		return nil, nil, err
	}
	bounds := cands.chunkBounds(int(starChunkRows))
	if len(bounds) < 2 {
		return nil, nil, nil
	}
	return cands, bounds, nil
}

// scanParallelStarCandidates is scanParallelStarFacts over a fact's shared
// complete Flex candidates: one ordered chunk per candidate row-ID slice.
// prefetched marks candidates read while the dimensions were prepared
// (factPrefetch).
func (e *executor) scanParallelStarCandidates(ctx context.Context, shape *starShape, view *tableMeta, wp wherePlan, predicate Expr, need map[string]bool, params []Value, cands *snapshotCandidateScan, bounds [][2]string, prefetched bool, visit func([]map[string]Value) error) (bool, error) {
	scope := snapshotOf(ctx)
	grant, err := e.workerBudget.acquireBounded(ctx, e.queryWorkers, min(len(bounds), 32))
	if err != nil {
		return true, cancelled(ctx)
	}
	defer e.workerBudget.release(grant)
	if e.workerGrant != nil {
		e.workerGrant.Store(int64(grant))
	}
	e.diagnostics.setPhase("parallel_streaming_star_join")
	// The Search query only selected the candidates; every row is checked
	// against the complete predicate.
	wp.residual, wp.original = predicate, predicate
	ownedFacts := e.gpu == nil && shape.sink == nil
	factCapacity := 0
	if ownedFacts {
		factCapacity = ownedFactRowCapacity(len(shape.need))
	}
	pools := transientFactPools(shape, grant)
	locals := make([]executor, grant)
	for w := range locals {
		locals[w] = *e
		locals[w].cache = newExecCache()
	}
	marker := map[string]any{"kind": "parallel_streaming_star_join", "workers": grant, "dimension_count": len(shape.dims), "output_page_rows": starOutputPage, "complete_flex_candidates": true, "chunk_count": len(bounds), "chunk_row_target": starChunkRows, "source_cache_per_worker": true}
	if shape.snowflake {
		marker["snowflake"], marker["parallel_dimensions"] = true, shape.parallelDimensions
	}
	if shape.sink != nil {
		marker["transient_rows"] = true
	}
	if prefetched {
		marker["prefetched_candidates"] = true
	}
	e.diagnostics.setPlan(marker)
	sourceErr, consumerErr := parallelStarJoinChunksMode(ctx, shape, grant, len(bounds), ownedFacts, func(workerCtx context.Context, chunk int, consume func([]map[string]Value) error) error {
		local := &locals[chunk%grant]
		req := scanRequest{meta: view, where: wp, need: need, rowCapacity: factCapacity, rowPool: pools[chunk%grant], flexCandidates: cands.split(bounds[chunk][0], bounds[chunk][1], nil)}
		return local.scanPages(workerCtx, req, params, consume)
	}, visit)
	if sourceErr != nil {
		return true, sourceErr
	}
	if err := scope.pin.valid(ctx); err != nil {
		return true, err
	}
	return true, consumerErr
}
