// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"math"
	"strings"

	goredis "github.com/redis/go-redis/v9"
)

var errStarProbeStopped = errors.New("star probing stopped after consumer failure")

// This first parallel path is deliberately limited to broad direct published
// native facts. Selective queries enter only after a coordinator proof that
// complete candidate count/bytes exceed the existing budgets. Workers never
// repeat candidate discovery; admitted selective and UNION paths stay serial.
func (e *executor) scanParallelStarFacts(ctx context.Context, shape *starShape, jp *joinPlan, params []Value, visit func([]map[string]Value) error) (handled bool, resultErr error) {
	it := jp.items[shape.fact]
	base := it.base
	scope := snapshotOf(ctx)
	if e.workerBudget == nil || e.store == nil || !e.store.snapshots || scope == nil || scope.pin == nil || base.isMem || base.view != nil || !managedRowIDTable(base) || snapshotDataID(base.prefix()) == "" || len(base.PendingCleanup) > 0 {
		return false, nil
	}
	for _, seg := range base.snapshotSegments() {
		if snapshotOwns(ctx, seg.Prefix) {
			return false, nil
		}
	}
	view := it.view()
	need := map[string]bool{}
	for c := range shape.need {
		if strings.HasPrefix(c, it.prefix) {
			need[c] = true
		}
	}
	predicate := andAll(shape.filters[shape.fact])
	if shape.snowflake && !snowflakeParallelPredicate(predicate) {
		// Snowflake facts keep arbitrary pushed filters (see the predicate).
		return false, nil
	}
	wp, err := e.planWhere(ctx, predicate, view, params)
	if err != nil {
		return true, err
	}
	if wp.none || wp.keys != nil {
		return false, nil
	}
	var indexRanges bool
	if wp.query != "*" {
		if predicate == nil {
			return false, nil
		}
		var cands *snapshotCandidateScan
		var bounds [][2]string
		var over bool
		pre, prefetched := shape.factPrefetch.result(wp.query)
		if prefetched {
			cands, bounds, over, err = pre.cands, pre.bounds, pre.over, pre.err
		} else {
			cands, bounds, over, err = e.flexReaderPlan(ctx, view, wp.query)
		}
		if err != nil {
			return true, err
		}
		if cands != nil {
			return e.scanParallelStarCandidates(ctx, shape, view, wp, predicate, need, params, cands, bounds, prefetched, visit)
		}
		if !over && shape.snowflake {
			// Decide whether to run in parallel and which bounded source
			// to use. All candidates still run the complete predicate.
			matches, rows, err := e.snowflakeCandidateEstimate(ctx, base, view, wp.query)
			if err != nil {
				return true, err
			}
			over = parallelSnowflakeMatches(matches, rows)
			indexRanges = !wp.starRange && e.parallelSnowflakeIndexRanges(ctx, view, predicate, matches, rows)
		}
		if !over {
			return false, nil
		}
	}
	last, err := e.store.rowSequence(ctx, base)
	if err == goredis.Nil {
		return false, nil
	}
	if err != nil {
		return true, wrapRedis(err, "reading streamed fact row sequence failed")
	}
	if last < 2048 {
		return false, nil
	}
	indexedRange := (wp.starRange || indexRanges) && wp.query != "*" && last < exactDoubleLimit
	grant, err := e.workerBudget.acquireBounded(ctx, e.queryWorkers, int(min(last/1024, 32)))
	if err != nil {
		return true, cancelled(ctx)
	}
	defer e.workerBudget.release(grant)
	if e.workerGrant != nil {
		e.workerGrant.Store(int64(grant))
	}
	e.diagnostics.setPhase("parallel_streaming_star_join")
	// Use the managed visibility-aware reader even for a single generation.
	// A proven exact dimension range can keep candidate enumeration parallel.
	copy := *view
	copy.SnapshotOverlay = true
	view = &copy
	wp.residual, wp.original = predicate, predicate
	if !indexedRange {
		wp.query, wp.starRange = "*", false
	}
	// This CPU-only direct request has no projection/ties/late/keys and keep()
	// allocates each typed map via decodeRow. No downstream cursor/progress path
	// reads the map again; native row IDs and residuals are consumed beforehand.
	// A transient consumer (shape.sink) is sent copies of each fact's values,
	// so its workers decode their facts into pooled row maps instead.
	smallChunks := e.gpu == nil
	ownedFacts := smallChunks && shape.sink == nil
	factCapacity := 0
	chunks := grant
	chunkRows := starChunkRows
	if indexRanges {
		chunkRows = arrowFilterWindow
	} else if e.arrowFilterAvailable(ctx) {
		fact, membership := ctx.Value(arrowFactFilterKey{}).(arrowFactFilter)
		if membership && fact.prefix == view.prefix() {
			chunkRows = arrowFilterWindow
		} else {
			for _, expr := range conjuncts(predicate, nil) {
				if _, bound := bindArrowHashPredicate(view, expr); bound {
					chunkRows = arrowFilterWindow
					break
				}
			}
		}
	}
	if smallChunks {
		chunks = starFactChunkCountFor(last, grant, chunkRows)
	}
	if ownedFacts {
		factCapacity = ownedFactRowCapacity(len(shape.need))
	}
	pools := transientFactPools(shape, grant)
	// Each round-robin worker alone accesses its executor/cache. Keep source
	// bindings across chunks without sharing evaluator state between workers.
	locals := make([]executor, grant)
	for w := range locals {
		locals[w] = *e
		locals[w].cache = newExecCache()
	}
	marker := map[string]any{"kind": "parallel_streaming_star_join", "workers": grant, "dimension_count": len(shape.dims), "output_page_rows": starOutputPage, "exact_directory_ranges": !indexedRange, "chunk_count": chunks, "chunk_row_target": chunkRows, "source_cache_per_worker": true}
	if shape.snowflake {
		marker["snowflake"], marker["parallel_dimensions"] = true, shape.parallelDimensions
	}
	if shape.sink != nil {
		marker["transient_rows"] = true
	}
	e.diagnostics.setPlan(marker)
	sourceErr, consumerErr := parallelStarJoinChunksMode(ctx, shape, grant, chunks, ownedFacts, func(workerCtx context.Context, chunk int, consume func([]map[string]Value) error) error {
		bounds := starFactRange(last, chunks, chunk)
		if smallChunks {
			bounds = starFactChunkRange(last, chunks, chunk)
			bounds.cap = chunkRows
		}
		if indexedRange {
			bounds.hi = min(bounds.hi, last)
		}
		local := &locals[chunk%grant]
		req := scanRequest{meta: view, where: wp, need: need, ranges: &bounds, joinIndexRange: indexRanges, rowCapacity: factCapacity, rowPool: pools[chunk%grant]}
		return local.scanPages(workerCtx, req, params, consume)
	}, visit)
	// All worker iterators are closed/joined before final lease validation and
	// before the deferred grant release. A source/lease error precedes reduction.
	if sourceErr != nil {
		return true, sourceErr
	}
	if err := scope.pin.valid(ctx); err != nil {
		return true, err
	}
	return true, consumerErr
}

func starFactRange(last int64, workers, w int) rowIDRangeScan {
	step := last / int64(workers)
	r := rowIDRangeScan{lo: int64(w)*step + 1, hi: int64(w+1) * step}
	if w == workers-1 {
		r.hi = math.MaxInt64
	}
	return r
}

func ownedFactRowCapacity(needed int) int {
	if needed > 0 && needed < maxOwnedFactRowCapacity {
		return needed + 1
	}
	return 0
}

// transientFactPools are a transient consumer's fact row pools, one per
// worker (chunk%workers): each serves only its worker's chunk scans. Other
// consumers own their fact maps, and have none.
func transientFactPools(shape *starShape, workers int) []*scanRowPool {
	pools := make([]*scanRowPool, workers)
	if shape.sink != nil {
		for w := range pools {
			pools[w] = &scanRowPool{}
		}
	}
	return pools
}
