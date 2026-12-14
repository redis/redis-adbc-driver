// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"time"
)

// An EXISTS with one integer correlation key only needs to know which keys
// survived the join. The native table join can return one row per key.
func (e *executor) buildProjectedJoinedSemiKeys(ctx context.Context, sq *Subquery, result *semiResult) bool {
	sj := sq.semi
	if result.projectedAttempted || sq.Kind != SubqueryExists || !sj.joined || len(sj.outer) != 1 ||
		len(sj.resid) != 0 || !sj.types[0].Kind.isInteger() ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_PROJECTED_JOINED_EXISTS") || !e.managedSegmentStarAvailable(ctx) {
		return false
	}
	plan := sj.plan
	if plan.noRows || plan.meta.join == nil || len(plan.meta.join.items) != 2 || len(plan.items) != 1 ||
		containsSubquery(plan.sel.Where) {
		return false
	}
	key, ok := arrowFixedColumn(plan.meta, plan.items[0].expr)
	if !ok || !key.Type.Kind.isInteger() {
		return false
	}
	result.projectedAttempted = true
	grouped, sel := *plan, *plan.sel
	sel.GroupBy = []Expr{plan.items[0].expr}
	grouped.sel = &sel
	var phase *joinedExistsWitnessPhase
	var nativeStart, finishStart time.Time
	if trace, _ := ctx.Value(joinedExistsWitnessTraceKey{}).(*joinedExistsWitnessTrace); trace != nil && trace.candidate == result {
		trace.plan, phase = &grouped, trace.phase
		nativeStart = time.Now()
	}
	groups, used, err := e.arrowSegmentTableJoin(ctx, &grouped, wherePlan{residual: sel.Where}, nil, e.params)
	if !used || err != nil {
		// The ordinary residual decides whether the EXISTS is needed and
		// reports any error in its own evaluation order.
		return false
	}
	if phase != nil {
		finishStart = time.Now()
		phase.nativeNS = finishStart.Sub(nativeStart).Nanoseconds()
	}
	var keys map[int64]struct{}
	if os.Getenv(projectedExistsDemandOption) == "1" {
		keys = make(map[int64]struct{}, len(groups))
	}
	builder := newSemiBuilder(e, sq, result)
	for _, group := range groups {
		value, ok := group.rep[key.Name]
		if !ok || builder.add([]Value{value}) != nil {
			return false
		}
		if keys != nil && !value.Null {
			keys[value.I] = struct{}{}
		}
	}
	builder.finish()
	result.joinedKeys = keys
	if scope := snapshotOf(ctx); keys != nil && scope != nil {
		result.joinedKeysScope, result.joinedKeysPin = scope, scope.pin
	}
	if phase != nil && keys != nil && phase.pinCalls > 0 {
		end := time.Now()
		phase.finishNS += end.Sub(finishStart).Nanoseconds()
		phase.totalNS = end.Sub(nativeStart).Nanoseconds()
		phase.keys = int64(len(keys))
		phase.complete = true
	}
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.projectedJoinedExists.Add(1)
	}
	return true
}
