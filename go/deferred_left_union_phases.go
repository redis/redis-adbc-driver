// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"sync/atomic"
	"time"
)

type deferredLeftUnionTraceKey struct{}
type deferredLeftUnionJoinKey struct{}

type deferredLeftUnionJoin struct {
	plan    *joinPlan
	metrics *arrowHashScanMetrics
}

type deferredLeftUnionArmMetrics struct {
	calls, nanos, rows, wire, bytes, requestNanos atomic.Int64
}

type deferredLeftUnionTrace struct {
	metrics *arrowHashScanMetrics
}

func (e *executor) observeDeferredLeftUnion(ctx context.Context, view *lazyView) *deferredLeftUnionTrace {
	if os.Getenv("REDIS_ARROW_DEFERRED_LEFT_UNION_PHASES") != "1" || ctx.Value(deferredLeftUnionTraceKey{}) != nil ||
		view.plan.setop.left.meta.join != nil || !e.deferredLeftJoinSafe(ctx, view.plan.setop.right) {
		return nil
	}
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if m == nil {
		return nil
	}
	return &deferredLeftUnionTrace{metrics: m}
}

func (t *deferredLeftUnionTrace) arm(ctx context.Context, arm int) (context.Context, func(int)) {
	m := t.metrics
	measure := &m.deferredLeftUnionArms[arm]
	start := time.Now()
	wire, bytes, req := m.wireBatches.Load(), m.ipcBytes.Load(), m.requestNanos.Load()
	if arm == 1 {
		ctx = context.WithValue(ctx, deferredLeftUnionTraceKey{}, t)
	}
	return ctx, func(rows int) {
		measure.calls.Add(1)
		measure.nanos.Add(time.Since(start).Nanoseconds())
		measure.rows.Add(int64(rows))
		measure.wire.Add(m.wireBatches.Load() - wire)
		measure.bytes.Add(m.ipcBytes.Load() - bytes)
		measure.requestNanos.Add(m.requestNanos.Load() - req)
	}
}
