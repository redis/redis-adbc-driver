// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"sync"
)

func (e *executor) canParallelArrowDisjointGroups(ctx context.Context, plan *selectPlan, branches []wherePlan, aggs []*Func, params []Value) bool {
	if os.Getenv("REDIS_ARROW_PARALLEL_DISJOINT_GROUPS") != "1" ||
		e.workerBudget == nil || e.outer != nil || len(params) != 0 || len(branches) < 2 || len(branches) > 3 ||
		len(aggs) == 0 || plan.hasCorrelated() {
		return false
	}
	for _, agg := range aggs {
		if agg.Name != "SUM" || agg.Star || agg.Distinct || agg.Filter != nil ||
			agg.WithinGroup || len(agg.Args) != 1 || len(agg.OrderBy) != 0 {
			return false
		}
		col, ok := arrowFixedColumn(plan.meta, agg.Args[0])
		if !ok || col.Type.Kind == KindDate || !arrowFixedComparable(col.Type) {
			return false
		}
	}
	types := plan.meta.types()
	env := e.newEnv(ctx, types, nil)
	pure := func(expr Expr) bool {
		if expr == nil {
			return true
		}
		copied, ok := pushableCopy(expr, func(col *ColumnRef) (Expr, bool) {
			_, known := types[col.Name]
			return col, known && col.Outer == 0
		})
		if !ok {
			return false
		}
		folded, ok := earlyEmptyFoldPredicate(env, copied)
		return ok && snowflakePurePredicate(folded, types)
	}
	for _, item := range plan.meta.join.items {
		m := item.base
		if !e.scalarCohortSource(ctx, m) || m.SnapshotOverlay || len(m.SnapshotSegments) != 0 ||
			m.SnapshotArrow == nil || m.SnapshotArrow.Data != snapshotDataID(m.prefix()) ||
			!pure(item.on) {
			return false
		}
	}
	for _, branch := range branches {
		if !pure(arrowWherePredicate(branch)) {
			return false
		}
	}
	return true
}

func (e *executor) parallelArrowDisjointGroups(ctx context.Context, branches []wherePlan,
	run func(*executor, wherePlan) ([]aggGroup, bool, error),
) ([]aggGroup, bool, error) {
	grant := e.workerBudget.tryAcquireBounded(e.queryWorkers, len(branches))
	if grant > 0 {
		defer e.workerBudget.release(grant)
	}
	if grant < len(branches) {
		return nil, false, nil
	}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if metrics != nil {
		metrics.parallelDisjointGroupLanes.Add(int64(grant))
	}
	type result struct {
		groups     []aggGroup
		used       bool
		err        error
		panicValue any
	}
	results := make([]result, len(branches))
	var workers sync.WaitGroup
	for i, branch := range branches {
		local := e.isolatedChild()
		local.cache = newExecCache()
		local.diagnostics = nil
		workers.Go(func() {
			r := &results[i]
			defer func() { r.panicValue = recover() }()
			r.groups, r.used, r.err = run(local, branch)
		})
	}
	// A refusal must not cancel peers with prepared handles in flight. All
	// lanes use the statement context and stop on its real cancellation.
	workers.Wait()
	for _, r := range results {
		if r.panicValue != nil {
			panic(r.panicValue)
		}
	}
	if err := cancelled(ctx); err != nil {
		return nil, true, err
	}
	var groups []aggGroup
	for _, r := range results {
		if r.err != nil || !r.used || len(groups)+len(r.groups) > arrowExtendedJoinGroupLimit {
			// Retry the established serial path from its first branch. A
			// speculative error must not overtake an earlier refusal.
			if metrics != nil {
				metrics.parallelDisjointGroupRetries.Add(1)
			}
			return nil, false, nil
		}
		groups = append(groups, r.groups...)
	}
	if metrics != nil {
		metrics.parallelDisjointGroupPlans.Add(1)
	}
	return groups, true, nil
}
