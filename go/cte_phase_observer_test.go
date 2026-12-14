// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"strings"
	"testing"
)

func TestCTEPhaseObserverExport(t *testing.T) {
	metrics := &arrowHashScanMetrics{}
	ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics)
	parsed, err := ParseScript("WITH a AS (SELECT 1 x), b AS (SELECT x FROM a), c AS (SELECT x FROM b) SELECT x, count(*), x+1 FROM c GROUP BY x")
	if err != nil {
		t.Fatal(err)
	}
	sel := parsed[0].Stmt.(*SelectStmt)
	t.Setenv(ctePhaseObserverOption, "0")
	observeCTEPhases(ctx, sel)
	if strings.Contains(metrics.json(), "cte_phase_") {
		t.Fatal("disabled receipt leaked fields")
	}
	t.Setenv(ctePhaseObserverOption, "1")
	observeCTEPhases(ctx, sel)
	if metrics.ctePhases == nil || !strings.Contains(metrics.json(), `"cte_phase_1_plan_exclusive_ns":0`) {
		t.Fatal("admitted diagnostic must expose numeric phase fields")
	}
}

func TestCTEPhaseObserverKeepsPinnedNestedOrdinals(t *testing.T) {
	obs := &ctePhaseObserver{defs: [3]*CTE{{}, {}, {}}}
	ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, &arrowHashScanMetrics{ctePhases: obs})
	scope := &snapshotScope{pin: &snapshotPin{}}
	ctx = context.WithValue(ctx, snapshotContextKey{}, scope)
	e := &executor{}
	rootCtx, root := e.beginCTEPhase(ctx, obs.defs[2])
	if root == nil || root.depth != 1 || root.ordinal != 2 {
		t.Fatal("expected the third definition at depth one")
	}
	if _, absent := e.beginCTEPhase(rootCtx, &CTE{}); absent != nil {
		t.Fatal("untracked materialization cannot take a tracked ordinal")
	}
	childCtx, child := e.beginCTEPhase(rootCtx, obs.defs[1])
	if child == nil || child.depth != 2 || child.parent != root || child.ordinal != 1 {
		t.Fatal("expected the second definition nested under the third")
	}
	changed := context.WithValue(childCtx, snapshotContextKey{}, &snapshotScope{pin: &snapshotPin{}})
	if _, refused := e.beginCTEPhase(changed, obs.defs[0]); refused != nil {
		t.Fatal("another pin cannot enter a tracked frame")
	}
	child.finish()
	root.finish()
	if root.nested.Load() <= 0 || obs.ctes[2].materializeNanos.Load() < 0 {
		t.Fatal("nested materialization time was not accounted")
	}
}

func TestCTEPhaseExclusiveNanos(t *testing.T) {
	for _, c := range []struct{ elapsed, children, want int64 }{
		{10, 0, 10}, {10, 3, 7}, {10, 12, 0},
	} {
		if got := cteExclusiveNanos(c.elapsed, c.children); got != c.want {
			t.Errorf("exclusive(%d,%d) = %d, want %d", c.elapsed, c.children, got, c.want)
		}
	}
}
