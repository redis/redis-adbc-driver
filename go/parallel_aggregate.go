// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"runtime"
	"sync"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// Automatic exploration ceilings follow runtime capacity, including container
// limits, with bounded headroom for workers waiting on Redis/network I/O.
func effectiveQueryWorkers(configured int) int {
	if configured > 0 {
		return configured
	}
	return min(32, max(1, runtime.GOMAXPROCS(0))*2)
}

// parallelPredicate excludes expressions that execute subqueries, consume
// randomness, or mutate execution state. Each partition owns its executor.
func parallelPredicate(x Expr) bool {
	switch v := x.(type) {
	case nil, *Literal:
		return true
	case *ColumnRef:
		return v.Outer == 0 && v.whole == nil
	case *Func:
		if v.Name != "LIKE" && v.Name != "ILIKE" {
			return false
		}
		for _, x := range v.Args {
			if !parallelPredicate(x) {
				return false
			}
		}
		return true
	case *Unary:
		return v.Op == "NOT" && parallelPredicate(v.X)
	case *Binary:
		switch v.Op {
		case "AND", "OR", "=", "!=", "<>", "<", "<=", ">", ">=":
			return parallelPredicate(v.L) && parallelPredicate(v.R)
		}
	}
	return false
}

func parallelAggregates(aggs []*Func, types map[string]ColType) bool {
	if len(aggs) == 0 {
		return false
	}
	inputs := compileAggregateInputs(aggs, types)
	for i, f := range aggs {
		if f.Distinct || f.Filter != nil || len(f.OrderBy) > 0 || f.WithinGroup {
			return false
		}
		switch f.Name {
		case "COUNT", "SUM", "AVG", "MIN", "MAX":
		default:
			return false
		}
		if f.Star {
			if f.Name != "COUNT" {
				return false
			}
			continue
		}
		if len(f.Args) != 1 {
			return false
		}
		col, ok := f.Args[0].(*ColumnRef)
		if !ok {
			// Only the checked, pure integer DAG is safe to evaluate in
			// independent partitions. Never algebraically rewrite SUM(x+c).
			if inputs.roots[i] < 0 {
				return false
			}
			continue
		}
		if col.Outer != 0 || col.whole != nil {
			return false
		}
		// Interval MIN/MAX retain the last equivalent representation; partition
		// order must not change that. Interval sums also need a separate merger.
		if types[col.Name].Kind == KindInterval {
			return false
		}
	}
	return true
}

// mergeExactSum aligns integer units before adding: no intermediate floating
// point rounding, even for cancellation, decimal scales, NaNs and infinities.
func mergeExactSum(dst, src *exactSum) {
	if src.n == 0 {
		return
	}
	if src.scale > dst.scale {
		dst.raiseScale(src.scale)
	}
	if src.exp < dst.exp {
		dst.lowerExp(src.exp)
	}
	var v big.Int
	v.Set(&src.sum)
	if dst.scale > src.scale {
		v.Mul(&v, pow5(dst.scale-src.scale))
	}
	if src.exp > dst.exp {
		v.Lsh(&v, uint(src.exp-dst.exp))
	}
	dst.sum.Add(&dst.sum, &v)
	dst.n += src.n
	dst.nan += src.nan
	dst.inf += src.inf
	dst.ninf += src.ninf
}

func mergeAccumulator(dst, src *accumulator) {
	count := dst.count + src.count
	switch dst.fn.Name {
	case "SUM", "AVG":
		mergeExactSum(dst.sum, src.sum)
	case "MIN", "MAX":
		if src.has {
			dst.add(src.best)
		}
	}
	dst.count = count
}

// parallelAggregate runs independent, disjoint row-ID ranges through the
// existing scan path. Each owns its cursor, row maps, environment and reducers;
// the only shared objects are immutable plans and the concurrency-safe client.
// Adopted/memory tables, grouped queries and unsupported expressions stay serial.
func (e *executor) parallelAggregate(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) (groups []aggGroup, handled bool, resultErr error) {
	meta := plan.meta
	if len(meta.PendingCleanup) > 0 {
		return nil, false, nil
	}
	workers := effectiveQueryWorkers(e.queryWorkers)
	if e.workerBudget != nil {
		workers = min(workers, e.workerBudget.capacity())
	}
	native := snapshotOf(ctx) != nil && snapshotOf(ctx).pin != nil && e.store.snapshots && managedRowIDTable(meta) && snapshotDataID(meta.prefix()) != ""
	directory := native && (e.store.flexEnabled() || meta.SnapshotOverlay && !e.snapshotIndexable(ctx, meta))
	if e.store.flexEnabled() && !native || meta.SnapshotOverlay && !native && !e.snapshotIndexable(ctx, meta) || meta.isMem || meta.Adopted || meta.KeyRows || meta.AppIndex || len(plan.sel.GroupBy) > 0 || len(plan.extraNeed) > 0 || len(plan.outerAggs) > 0 || wp.none || wp.keys != nil || !parallelPredicate(wp.residual) || !parallelAggregates(aggs, meta.types()) {
		return nil, false, nil
	}
	// The sequence is an upper bound, not a count: deleted rows and gaps do not
	// matter. Directory bounds are exact int64; the pinned sequence bounds this
	// generation. Legacy Search ranges still require exact double boundaries.
	last, err := e.store.rowSequence(ctx, meta)
	if err == goredis.Nil {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, wrapRedis(err, "reading row sequence failed")
	}
	if native && last >= exactDoubleLimit {
		directory = true
	}
	if last < 2048 || last >= exactDoubleLimit && !directory {
		return nil, false, nil
	}
	if directory && wp.original == nil && wp.query != "" && wp.query != "*" {
		return nil, true, errorf(adbc.StatusInvalidState, "exact directory aggregate requires the complete SQL predicate")
	}
	predicate := wp.original
	if predicate == nil {
		predicate = wp.residual
	}
	if directory && !parallelPredicate(predicate) {
		return nil, false, nil
	}
	tuningQuery := wp.query
	directoryQuery := "*"
	// With Flex, cands are the filter's complete Search candidates, read once
	// here when they fit the shared budget, and candBounds their row-ID
	// chunks: the workers divide those instead of directory ranges.
	var cands *snapshotCandidateScan
	var candBounds [][2]string
	var windows flexWindowOutcome
	if directory && e.store.flexSnapshotTable(meta) {
		// Keep only the already compiled source predicate, never the worker's
		// synthetic row-ID range. Directory bounds remain exact int64.
		directoryQuery = wp.query
		// The grouped aggregate's row source (flexAggregateCandidates).
		// ClickBench Q2's AdvEngineID <> 0 keeps 202,134 of 10M rows: over a
		// worker's own budget (flexScanCandidates), so each worker counted
		// the filter and read its whole directory range. Without candidates
		// here, a worker's discovery, under a budget within the shared one,
		// would be refused too: the workers read exact directory ranges
		// without a query.
		cands, candBounds, windows, err = e.flexAggregateCandidates(ctx, meta, wp.query, last)
		e.diagnostics.addWindows(windows)
		if err != nil {
			return nil, true, err
		}
		if cands == nil {
			directoryQuery = "*"
		}
	}
	if directory {
		// Normalize once so a one-worker budget grant uses the same exact
		// source and full predicate as a multi-worker directory execution.
		copy := *meta
		copy.SnapshotOverlay = true
		meta = &copy
		p := *plan
		p.meta = meta
		plan = &p
		wp.query, wp.original, wp.residual = directoryQuery, predicate, predicate
	}
	// Measure actual fetched rows, never sequence IDs (which can have gaps).
	if e.workerBudget != nil && (e.queryWorkers == 0 || e.workerBudget.automatic()) {
		key := meta.Schema + "." + meta.Name + ":" + tuningQuery + fmt.Sprint(last/4096) + fmt.Sprint(":directory=", directory, ":candidates=", cands != nil)
		for _, f := range aggs {
			key += ":" + f.Name
			for _, a := range f.Args {
				encoded, _ := json.Marshal(a)
				key += ":" + string(encoded)
			}
		}
		stats := &scanTelemetry{}
		local := *e
		local.telemetry = stats
		e = &local
		start := e.workerBudget.begin(key)
		defer func() { e.workerBudget.finish(start, stats, resultErr != nil) }()
	}
	// Even a one-worker eligible scan participates in the shared budget.
	// Candidates need at most a worker per chunk.
	partitions := int(min(last/1024, 32))
	if cands != nil {
		partitions = max(1, min(partitions, len(candBounds)))
		workers = min(workers, partitions)
	}
	if e.workerBudget != nil {
		grant, err := e.workerBudget.acquireBounded(ctx, e.queryWorkers, partitions)
		if err != nil {
			return nil, true, cancelled(ctx)
		}
		workers = grant
		if e.workerGrant != nil {
			e.workerGrant.Store(int64(grant))
		}
		defer e.workerBudget.release(grant)
	}
	if directory {
		pin, readCtx := snapshotOf(ctx).pin, ctx
		defer func() {
			// Validate before returning the grant or training the tuner. Every
			// range shares this lease, including a one-worker grant.
			if handled && resultErr == nil {
				if err := pin.valid(readCtx); err != nil {
					groups, resultErr = nil, err
				}
			}
		}()
	}
	// One worker reads the candidates too: the serial aggregate discovers its
	// own under a worker's budget, and reads the whole directory over it.
	if workers == 1 && cands == nil {
		groups, err := e.serialDriverAggregate(ctx, plan, wp, aggs, params)
		return groups, true, err
	}
	if e.workerGrant != nil {
		e.workerGrant.Store(int64(workers))
	}
	e.diagnostics.setPhase("parallel_aggregate")
	planDiagnostics := map[string]any{"kind": "parallel_exact", "workers": workers, "exact_directory_ranges": directory && cands == nil, "checked_integer_inputs": true, "residual": wp.residual}
	if directory && e.store.flexSnapshotTable(meta) {
		planDiagnostics["complete_flex_candidates"], planDiagnostics["candidate_chunks"] = cands != nil, len(candBounds)
		planDiagnostics["candidate_window_counts"], planDiagnostics["candidate_windows_over_budget"] = windows.counted, windows.over
	}
	e.diagnostics.setPlan(planDiagnostics)
	types := meta.types()
	aggTypes := make([]ColType, len(aggs))
	need := map[string]bool{}
	for i, f := range aggs {
		columnRefs(f, need)
		aggTypes[i], err = inferType(f, types, nil)
		if err != nil {
			return nil, true, invalidArg(err)
		}
	}
	parentCtx := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// The partial aggregates of each directory range, or of each candidate
	// chunk; both are in row-ID order, which the merge below keeps.
	partial := make([][]*accumulator, workers)
	if cands != nil {
		partial = make([][]*accumulator, len(candBounds))
	}
	errs := make([]error, workers)
	inputErrors := make([]bool, workers)
	scanFailures := make([]bool, workers)
	// reduce aggregates the rows of req into new reducers, on worker w.
	reduce := func(local *executor, w int, req scanRequest, inputs *aggregateInputs) ([]*accumulator, error) {
		reducers := make([]*accumulator, len(aggs))
		for i, f := range aggs {
			reducers[i] = newAccumulator(f)
		}
		handled, scanErr := local.scanScalarAggregateValues(ctx, req, params, aggs, func(values []Value) error {
			if err := cancelled(ctx); err != nil {
				return err
			}
			for i, acc := range reducers {
				acc.add(values[i])
			}
			return nil
		})
		if handled {
			return reducers, scanErr
		}
		return reducers, local.scanPages(ctx, req, params, func(rows []map[string]Value) error {
			for _, row := range rows {
				if err := cancelled(ctx); err != nil {
					return err
				}
				inputs.nextRow()
				for i, f := range aggs {
					var v Value
					if root := inputs.roots[i]; root >= 0 {
						var err error
						v, err = inputs.value(root, row)
						if err != nil {
							inputErrors[w] = true
							cancel()
							return invalidArg(err)
						}
					} else if !f.Star {
						v = row[f.Args[0].(*ColumnRef).Name]
					}
					reducers[i].add(v)
				}
			}
			return nil
		})
	}
	chunks := make(chan int, len(candBounds))
	for c := range candBounds {
		chunks <- c
	}
	close(chunks)
	var wg sync.WaitGroup
	for worker := 0; worker < workers; worker++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			local := *e
			local.cache = newExecCache()
			inputs := compileAggregateInputs(aggs, types)
			if cands != nil {
				// Each chunk's candidates resolve newest-version visibility
				// and are checked against the complete predicate, as a
				// directory range's rows are.
				for c := range chunks {
					if errs[w] = cancelled(ctx); errs[w] != nil {
						break
					}
					req := scanRequest{meta: meta, where: wherePlan{query: "*", original: predicate, residual: predicate}, need: need,
						flexCandidates: cands.split(candBounds[c][0], candBounds[c][1], nil)}
					if partial[c], errs[w] = reduce(&local, w, req, inputs); errs[w] != nil {
						break
					}
				}
			} else {
				lo, hi := "-inf", "+inf"
				step := last / int64(workers)
				if w > 0 {
					lo = fmt.Sprint(int64(w)*step + 1)
				}
				if w < workers-1 {
					hi = fmt.Sprint(int64(w+1) * step)
				}
				part := wp
				part.query = fmt.Sprintf("@%s:[%s %s]", rowIDField, lo, hi)
				if wp.query != "*" {
					part.query = fmt.Sprintf("(%s) %s", wp.query, part.query)
				}

				req := scanRequest{meta: meta, where: part, need: need}
				if meta.SnapshotOverlay || directory {
					lower := int64(1)
					upper := last
					if w > 0 {
						lower = int64(w)*step + 1
					}
					if w < workers-1 {
						upper = int64(w+1) * step
					}
					req.ranges = &rowIDRangeScan{lo: lower, hi: upper}
				}
				if directory {
					req.where.query, req.where.original, req.where.residual = directoryQuery, predicate, predicate
				}
				partial[w], errs[w] = reduce(&local, w, req, inputs)
			}
			if errs[w] != nil && !inputErrors[w] {
				scanFailures[w] = ctx.Err() == nil
				cancel() // Join every peer before releasing the shared worker grant.
			}
		}(worker)
	}
	wg.Wait()
	if cands != nil {
		// The workers' typed input scans record plans of their own: the
		// execution's is the row source they shared.
		e.diagnostics.setPlan(planDiagnostics)
	}
	for w, failed := range scanFailures {
		if failed {
			return nil, true, errs[w] // Preserve the cause rather than a peer cancellation.
		}
	}
	for _, failed := range inputErrors {
		if failed {
			// Parallel completion order must not choose the reported SQL
			// error. Replay the pure inputs in the established serial scan
			// order, including residuals and aggregate argument order.
			groups, err := e.serialDriverAggregate(parentCtx, plan, wp, aggs, params)
			return groups, true, err
		}
	}
	for _, err := range errs {
		if err != nil {
			return nil, true, err
		}
	}
	env := e.newEnv(ctx, types, params)
	results := map[*Func]Value{}
	for i, f := range aggs {
		reducer := newAccumulator(f)
		for _, part := range partial {
			mergeAccumulator(reducer, part[i])
		}
		value, err := reducer.result(env, aggTypes[i])
		if err != nil {
			return nil, true, invalidArg(err)
		}
		results[f] = value
	}
	return []aggGroup{{rep: map[string]Value{}, results: results}}, true, nil
}
