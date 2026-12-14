// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"sync/atomic"
	"time"
)

const scalarDerivativePhaseOption = "REDIS_ARROW_SCALAR_DERIVATIVE_PHASES"

type scalarDerivativePhaseKey struct{}

type scalarDerivativePhase struct {
	binds, bindNS, directGets, directGetNS, batchGets, batchGetNS atomic.Int64
}

type scalarDerivativeObservation struct {
	subquery        *Subquery
	grouped, empty  scalarDerivativePhase
	pending, perRow atomic.Int64
}

func armScalarDerivativeObservation(ctx context.Context, sq *Subquery) *scalarDerivativeObservation {
	if os.Getenv(scalarDerivativePhaseOption) != "1" {
		return nil
	}
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if m == nil || m.scalarDerivatives.Load() != nil {
		return nil
	}
	o := &scalarDerivativeObservation{subquery: sq}
	if !m.scalarDerivatives.CompareAndSwap(nil, o) {
		return nil
	}
	return o
}

func observedScalarDerivatives(ctx context.Context, sq *Subquery) *scalarDerivativeObservation {
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if m != nil {
		if o := m.scalarDerivatives.Load(); o != nil && o.subquery == sq {
			return o
		}
	}
	return nil
}

func (p *scalarDerivativePhase) bind(ctx context.Context, e *executor, sel *SelectStmt) (*selectPlan, error) {
	start := time.Now()
	plan, err := e.planSelect(context.WithValue(ctx, scalarDerivativePhaseKey{}, p), sel, e.paramTypes)
	p.binds.Add(1)
	p.bindNS.Add(time.Since(start).Nanoseconds())
	return plan, err
}

func (p *scalarDerivativePhase) appendCounters(prefix string, out map[string]int64) {
	out[prefix+"bind_calls"] = p.binds.Load()
	out[prefix+"bind_ns"] = p.bindNS.Load()
	out[prefix+"descriptor_direct_get_calls"] = p.directGets.Load()
	out[prefix+"descriptor_direct_get_ns"] = p.directGetNS.Load()
	out[prefix+"descriptor_batch_get_calls"] = p.batchGets.Load()
	out[prefix+"descriptor_batch_get_ns"] = p.batchGetNS.Load()
}
