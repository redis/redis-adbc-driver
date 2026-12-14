// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestCTENativePhaseObserverScopes(t *testing.T) {
	t.Setenv(cteNativePhaseObserverOption, "0")
	statements, err := ParseScript(`WITH a AS (SELECT 1), b AS (SELECT 2), c AS (SELECT 3)
		SELECT * FROM (SELECT * FROM c UNION ALL SELECT * FROM a) x`)
	if err != nil {
		t.Fatal(err)
	}
	sel := statements[0].Stmt.(*SelectStmt)
	diagnostics := &executionDiagnostics{started: time.Now(), stages: &stageHistory{limit: 8}}
	e := &executor{diagnostics: diagnostics}
	m := &arrowHashScanMetrics{}
	ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, m)
	if _, on := cteNativePhaseFrom(e.observeCTENativePhases(ctx, sel)); on {
		t.Fatal("the observer activated without its option")
	}

	t.Setenv(cteNativePhaseObserverOption, "1")
	ctx = e.observeCTENativePhases(ctx, sel)
	root, ok := cteNativePhaseFrom(ctx)
	if !ok || root.union != sel.FromSelect || root.ctePosition(&sel.With[1]) != 2 {
		t.Fatal("the original bound scope positions were lost")
	}
	bestCtx, finishBest := e.startCTENativePhase(ctx, root, 3)
	best, _ := cteNativePhaseFrom(bestCtx)
	_, finishMax := e.startCTENativePhase(bestCtx, best, 2)
	m.rows.Add(10)
	m.managedTableJoinProbePages.Add(2)
	finishMax(1)
	m.rows.Add(5)
	m.managedTableJoinProbePages.Add(3)
	finishBest(5)
	stages, dropped := diagnostics.stageList()
	if len(stages) != 2 || dropped != 0 {
		t.Fatalf("expected two completed phase records, got %d", len(stages))
	}

	type phase struct {
		Plan struct {
			Kind     string             `json:"kind"`
			Position int                `json:"position"`
			Parent   int                `json:"parent_position"`
			Rows     int                `json:"output_rows"`
			Work     cteNativePhaseWork `json:"work"`
		} `json:"plan"`
	}
	var child, parent phase
	if err := json.Unmarshal(stages[0], &child); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(stages[1], &parent); err != nil {
		t.Fatal(err)
	}
	if child.Plan.Kind != "cte_native_phase" || child.Plan.Position != 2 || child.Plan.Parent != 3 ||
		child.Plan.Rows != 1 || child.Plan.Work.Rows != 10 || child.Plan.Work.ProbePages != 2 {
		t.Fatalf("unexpected child record: %+v", child)
	}
	if parent.Plan.Kind != "cte_native_phase" || parent.Plan.Position != 3 || parent.Plan.Parent != 0 ||
		parent.Plan.Rows != 5 || parent.Plan.Work.Rows != 15 || parent.Plan.Work.ProbePages != 5 {
		t.Fatalf("unexpected inclusive parent record: %+v", parent)
	}
	if main, _ := cteNativePhaseFrom(ctx); main.current != 0 {
		t.Fatal("nested attribution modified its caller")
	}
}
