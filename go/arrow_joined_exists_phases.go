// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"sync/atomic"
)

type joinedExistsPhaseKey struct{}
type joinedExistsNativePhaseKey struct{}

type joinedExistsArmPhase struct {
	attempts, completed, nanos, groups               atomic.Int64
	prepareNanos, probeNanos, buildPages, probePages atomic.Int64
	secondSourceBuilds                               atomic.Int64
}

type joinedExistsPhases struct {
	outer   *tableMeta
	arms    [3]*Subquery
	metrics *arrowHashScanMetrics
}

// Use written predicate order, even if laziness changes evaluation order.
// Only a grouped three-input SELECT with three joined EXISTS on the same
// outer key is observed. The observer never evaluates any of those arms.
func observeJoinedExists(ctx context.Context, plan *selectPlan) *joinedExistsPhases {
	if os.Getenv("REDIS_ARROW_JOINED_EXISTS_PHASES") != "1" || ctx.Value(joinedExistsPhaseKey{}) != nil ||
		plan.meta.join == nil || len(plan.meta.join.items) != 3 || len(plan.sel.GroupBy) == 0 {
		return nil
	}
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if m == nil {
		return nil
	}
	probes := semiProbeSubqueries(plan.sel.Where)
	if len(probes) != 3 {
		return nil
	}
	var corr outerRef
	for i, sq := range probes {
		sj := sq.semi
		if sq.Kind != SubqueryExists || !sj.joined || len(sj.outer) != 1 || len(sj.resid) != 0 ||
			len(sj.types) != 1 || !sj.types[0].Kind.isInteger() || sj.plan == nil || sj.plan.meta == nil ||
			sj.plan.meta.join == nil || len(sj.plan.meta.join.items) != 2 {
			return nil
		}
		if i == 0 {
			corr = sj.outer[0]
		} else if sj.outer[0] != corr {
			return nil
		}
	}
	return &joinedExistsPhases{outer: plan.meta, arms: [3]*Subquery(probes), metrics: m}
}

func joinedExistsPhaseArm(ctx context.Context, sq *Subquery) *joinedExistsArmPhase {
	if trace, _ := ctx.Value(joinedExistsPhaseKey{}).(*joinedExistsPhases); trace != nil {
		for i, arm := range trace.arms {
			if arm == sq {
				return &trace.metrics.joinedExistsPhaseArms[i]
			}
		}
	}
	return nil
}
