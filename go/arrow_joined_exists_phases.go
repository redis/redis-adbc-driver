// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"sync/atomic"
	"time"
)

type joinedExistsPhaseKey struct{}
type joinedExistsNativePhaseKey struct{}
type joinedExistsDimensionPhaseKey struct{}
type joinedExistsAddressDiscoveryKey struct{}

type joinedExistsAddressDiscovery struct {
	aggregateCalls, aggregateNanos                atomic.Int64
	cursorCalls, cursorNanos                      atomic.Int64
	parseCalls, parseNanos, parseRows             atomic.Int64
	directoryCalls, directoryNanos, directoryRows atomic.Int64
}

func addressDiscoveryPhases(ctx context.Context) *joinedExistsAddressDiscovery {
	p, _ := ctx.Value(joinedExistsAddressDiscoveryKey{}).(*joinedExistsAddressDiscovery)
	return p
}

type joinedExistsDimensionReadPhase struct {
	nanos, rows, requestNanos, decodeNanos, ipcBytes, wireBatches atomic.Int64
}

type joinedExistsDimensionScanStart struct {
	at                                               time.Time
	requestNanos, decodeNanos, ipcBytes, wireBatches int64
}

func startJoinedExistsDimensionScan(m *arrowHashScanMetrics) joinedExistsDimensionScanStart {
	return joinedExistsDimensionScanStart{
		at: time.Now(), requestNanos: m.requestNanos.Load(), decodeNanos: m.decodeNanos.Load(),
		ipcBytes: m.ipcBytes.Load(), wireBatches: m.wireBatches.Load(),
	}
}

func (s joinedExistsDimensionScanStart) record(m *arrowHashScanMetrics, dst *joinedExistsDimensionReadPhase, rows int) {
	dst.nanos.Add(time.Since(s.at).Nanoseconds())
	dst.rows.Add(int64(rows))
	dst.requestNanos.Add(m.requestNanos.Load() - s.requestNanos)
	dst.decodeNanos.Add(m.decodeNanos.Load() - s.decodeNanos)
	dst.ipcBytes.Add(m.ipcBytes.Load() - s.ipcBytes)
	dst.wireBatches.Add(m.wireBatches.Load() - s.wireBatches)
}

// Only the original outer streaming join can mark its two-table dimension
// subjoin. Confirm the correlated owner is input zero. runJoin checks that
// the existing planner puts the other input first before measuring reads.
func joinedExistsDimensionContext(ctx context.Context, root *joinPlan, shape *starShape, dim *starDimension) context.Context {
	trace, _ := ctx.Value(joinedExistsPhaseKey{}).(*joinedExistsPhases)
	if trace == nil || trace.outer.join != root || !shape.snowflake || len(shape.dims) != 1 || dim.outer ||
		dim.branch == nil || len(dim.branch.items) != 2 {
		return ctx
	}
	key := trace.arms[0].semi.outer[0].name
	owner, other := dim.branch.items[0], dim.branch.items[1]
	if _, ok := arrowIntegerField(owner.view(), key); !ok {
		return ctx
	}
	if _, ok := other.view().column(key); ok {
		return ctx
	}
	return context.WithValue(ctx, joinedExistsDimensionPhaseKey{}, dim.branch)
}

func joinedExistsDimensionMetrics(ctx context.Context, jp *joinPlan, steps []joinStep) *arrowHashScanMetrics {
	if target, _ := ctx.Value(joinedExistsDimensionPhaseKey{}).(*joinPlan); target != jp ||
		len(steps) != 2 || steps[0].item != 1 || steps[0].kind != "" ||
		steps[1].item != 0 || steps[1].kind != "INNER" {
		return nil
	}
	trace, _ := ctx.Value(joinedExistsPhaseKey{}).(*joinedExistsPhases)
	if trace == nil {
		return nil
	}
	return trace.metrics
}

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
