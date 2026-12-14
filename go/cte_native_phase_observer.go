// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"time"
)

const cteNativePhaseObserverOption = "REDIS_ARROW_PROFILE_CTE_JOIN_PHASES"

type cteNativePhaseKey struct{}

type cteNativePhaseObserver struct {
	ctes    [3]*CTE
	union   *SelectStmt
	current int
}

// Record source positions only. The three ordinary CTEs and the two
// leaves of a direct outer UNION ALL have stable positions in this shape.
func (e *executor) observeCTENativePhases(ctx context.Context, sel *SelectStmt) context.Context {
	if e.diagnostics == nil || e.diagnostics.stages == nil || e.diagnostics.metricsOnly ||
		os.Getenv(cteNativePhaseObserverOption) != "1" || len(sel.With) != 3 ||
		sel.FromSelect == nil || sel.FromSelect.SetOp == nil || len(sel.Joins) != 0 {
		return ctx
	}
	union := sel.FromSelect.SetOp
	if !union.All || union.Op != "UNION" || union.Left == nil || union.Right == nil ||
		union.Left.SetOp != nil || union.Right.SetOp != nil {
		return ctx
	}
	observer := cteNativePhaseObserver{union: sel.FromSelect}
	for i := range sel.With {
		def := &sel.With[i]
		if def.Select == nil || def.Statement != nil || def.Recursive {
			return ctx
		}
		observer.ctes[i] = def
	}
	return context.WithValue(ctx, cteNativePhaseKey{}, observer)
}

func cteNativePhaseFrom(ctx context.Context) (cteNativePhaseObserver, bool) {
	observer, ok := ctx.Value(cteNativePhaseKey{}).(cteNativePhaseObserver)
	return observer, ok
}

func (o cteNativePhaseObserver) ctePosition(def *CTE) int {
	for i, cte := range o.ctes {
		if cte == def {
			return i + 1
		}
	}
	return 0
}

type cteNativePhaseWork struct {
	Rows       int64 `json:"decoded_rows"`
	IPCBytes   int64 `json:"raw_ipc_bytes"`
	Wire       int64 `json:"wire_batches"`
	RequestNS  int64 `json:"request_ns"`
	Native     int64 `json:"native_joins"`
	ProbePages int64 `json:"native_probe_pages"`
	BuildPages int64 `json:"native_build_pages"`
}

func cteNativeWork(metrics *arrowHashScanMetrics) cteNativePhaseWork {
	if metrics == nil {
		return cteNativePhaseWork{}
	}
	return cteNativePhaseWork{
		Rows: metrics.rows.Load(), IPCBytes: metrics.ipcBytes.Load(), Wire: metrics.wireBatches.Load(),
		RequestNS: metrics.requestNanos.Load(), Native: metrics.managedTableJoinPlans.Load(),
		ProbePages: metrics.managedTableJoinProbePages.Load(), BuildPages: metrics.managedTableJoinBuildPages.Load(),
	}
}

func (a cteNativePhaseWork) minus(b cteNativePhaseWork) cteNativePhaseWork {
	return cteNativePhaseWork{
		Rows: a.Rows - b.Rows, IPCBytes: a.IPCBytes - b.IPCBytes, Wire: a.Wire - b.Wire,
		RequestNS: a.RequestNS - b.RequestNS, Native: a.Native - b.Native,
		ProbePages: a.ProbePages - b.ProbePages, BuildPages: a.BuildPages - b.BuildPages,
	}
}

func (e *executor) startCTENativePhase(ctx context.Context, observer cteNativePhaseObserver, position int) (context.Context, func(int)) {
	parent := observer.current
	observer.current = position
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	before := cteNativeWork(metrics)
	start := time.Now()
	return context.WithValue(ctx, cteNativePhaseKey{}, observer), func(rows int) {
		e.diagnostics.setPlan(map[string]any{
			"kind": "cte_native_phase", "position": position, "parent_position": parent,
			"elapsed_ns": time.Since(start).Nanoseconds(), "output_rows": rows,
			"work": cteNativeWork(metrics).minus(before),
		})
	}
}
