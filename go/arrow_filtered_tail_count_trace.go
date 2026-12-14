// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
)

const filteredTailCountTraceOption = "REDIS_ARROW_FILTERED_TAIL_COUNT_TRACE"

// The trace is a bounded bit mask of reached checkpoints. It carries no
// expressions, keys, errors, values or timing.
const (
	tailTraceAggregate int64 = 1 << iota
	tailTraceDispatch
	tailTraceEligible
	tailTraceV12
	tailTraceShape
	tailTraceSources
	tailTraceGrouping
	tailTracePredicates
	tailTraceGuardedEdges
	tailTraceRangeOR
	tailTraceEdgesAndOrder
	tailTraceLowered
	tailTraceNativeSources
	tailTraceNativeEdges
	tailTraceJoinOrder
	tailTraceNativeReducer
	tailTraceNativeFields
	tailTraceProgram
	tailTracePrepare
	tailTraceNativeGroups
	tailTraceDemand
	tailTraceTailComplete
	tailTraceMerged
)

func filteredTailCountTrace(ctx context.Context, plan *selectPlan) *arrowHashScanMetrics {
	if plan.meta == nil || plan.meta.join == nil || len(plan.meta.join.items) != 4 ||
		os.Getenv(filteredTailCountTraceOption) != "1" {
		return nil
	}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	return metrics
}

func (m *arrowHashScanMetrics) noteFilteredTailCount(stage int64) {
	if m != nil {
		m.filteredTailCountAdmission.Or(stage)
	}
}

func filteredTailCountForPlan(ctx context.Context, plan *selectPlan) *filteredTailCount {
	if ctx == nil {
		return nil
	}
	filtered, _ := ctx.Value(filteredTailCountKey{}).(*filteredTailCount)
	if filtered == nil || filtered.native != plan {
		return nil
	}
	return filtered
}
