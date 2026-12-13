// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestArrowTableJoinIntegerSetBinding(t *testing.T) {
	e, plan := deferredTestPlan(t, `WITH f(k,s) AS (VALUES (1,10)),
		d(k,sz,label) AS (VALUES (1,49,'Regular'))
		SELECT COUNT(*) FROM f,d WHERE f.k=d.k AND d.sz IN (49,3,49)
		AND d.label NOT LIKE 'MEDIUM POLISHED%' GROUP BY d.label,f.s`)
	for _, item := range plan.meta.join.items {
		p := &arrowSegmentProjection{Scales: map[string]int32{}, Strings: map[string]bool{}}
		for _, col := range item.base.Columns {
			if col.Type.Kind == KindString {
				p.Strings[col.field()] = true
			} else {
				p.Scales[col.field()] = 0
			}
		}
		item.base.SnapshotArrow = p
	}
	ctx := context.Background()
	environment := e.newEnv(ctx, plan.meta.types(), nil)
	where := wherePlan{residual: plan.sel.Where}
	aggregates := plan.aggregateCalls()
	if _, _, ok := bindArrowTableJoinOptions(plan, where, aggregates, environment, 1, true, false); ok {
		t.Fatal("older join protocol admitted the integer IN selector")
	}
	bound, program, ok := bindArrowTableJoinSelectors(plan, where, aggregates, environment, 1, true, false, true)
	if !ok || len(program.IntegerSets) != 1 || len(program.TextFilters) != 1 ||
		bound.groupLimit != arrowExtendedJoinGroupLimit {
		t.Fatalf("incomplete selector program: %+v", program)
	}
	set := program.IntegerSets[0]
	if program.Fields[set.Field].Name != "sz" || !slices.Equal(set.Values, []int64{3, 49}) ||
		program.TextFilters[0].Op != "not_like" {
		t.Fatalf("incorrect projected selectors: %+v", program)
	}
}

func TestProjectedDistinctAntiV9(t *testing.T) {
	if os.Getenv("REDIS_ARROW_V9_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with native integer table join selectors")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_v9_supply:k,sk;public.it_v9_part:k,brand:text,kind:text,sz")
	for _, name := range []string{"it_v9_supply", "it_v9_part", "it_v9_supplier"} {
		h.exec("DROP TABLE IF EXISTS " + name)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + name) })
	}
	h.exec(`CREATE TABLE it_v9_supply AS SELECT * FROM
		(VALUES (1,7),(1,7),(1,8),(1,11),(1,NULL),(2,8),(2,9),(3,NULL),(4,12)) t(k,sk)`)
	h.exec(`CREATE TABLE it_v9_part AS SELECT * FROM
		(VALUES (1,'A','Regular',3),(2,'A','Regular',3),(3,'B','Regular',9),
		 (4,'A','MEDIUM POLISHED LATHE',3)) t(k,brand,kind,sz)`)
	h.exec(`CREATE TABLE it_v9_supplier AS SELECT * FROM
		(VALUES (11,'Customer repeat Complaints'),(NULL,'Unrelated')) t(sk,comment)`)
	const query = `SELECT p.brand,p.kind,p.sz,COUNT(DISTINCT ps.sk)
		FROM it_v9_supply ps,it_v9_part p WHERE ps.k=p.k AND p.sz IN (3,9)
		AND p.kind NOT LIKE 'MEDIUM POLISHED%' AND ps.sk NOT IN
		    (SELECT s.sk FROM it_v9_supplier s WHERE s.comment LIKE '%Customer%Complaints%')
		GROUP BY p.brand,p.kind,p.sz ORDER BY 1,2,3`
	t.Setenv("REDIS_ARROW_COMPACT_PROJECTED_DISTINCT_ANTI", "0")
	t.Setenv("REDIS_ARROW_PROJECTED_DISTINCT_ANTI", "0")
	h.expectRows(query, "A|Regular|3|3")
	t.Setenv("REDIS_ARROW_PROJECTED_DISTINCT_ANTI", "1")
	h.expectRows(query, "A|Regular|3|3")
	baseline := projectedJoinMetrics(t, h, query)
	if baseline["projected_distinct_anti_groups"] == 0 {
		t.Fatal("native projected supplier groups did not run")
	}
	t.Setenv("REDIS_ARROW_COMPACT_PROJECTED_DISTINCT_ANTI", "1")
	h.expectRows(query, "A|Regular|3|3")
	if m := projectedJoinMetrics(t, h, query); m["compact_projected_distinct_anti_plans"] != 1 ||
		m["projected_distinct_anti_groups"] != baseline["projected_distinct_anti_groups"] ||
		m["streamed_distinct_keys"] != baseline["streamed_distinct_keys"] {
		t.Fatalf("compact native aggregation changed its work counts: %v", m)
	}
	empty := strings.Replace(query, "%Customer%Complaints%", "%never matches%", 1)
	h.expectRows(empty, "A|Regular|3|4", "B|Regular|9|0")

	conn := h.conn.(adbc.GetSetOptionsWithContext)
	path := filepath.Join(t.TempDir(), "q16.json")
	if err := conn.SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, path); err != nil {
		t.Fatal(err)
	}
	defer conn.SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, "")
	h.expectRows(query, "A|Regular|3|3")
	if plan, _ := readDiagnostics(t, path)["plan"].(map[string]any); plan["kind"] == "managed_arrow_two_way_join" {
		t.Fatal("two-way phase diagnostics ran without stage history")
	}
	if err := conn.SetOption(h.ctx, OptionIntExecutionDiagnosticsStages, "16"); err != nil {
		t.Fatal(err)
	}
	defer conn.SetOption(h.ctx, OptionIntExecutionDiagnosticsStages, "0")
	h.expectRows(query, "A|Regular|3|3")
	stages, _ := readDiagnostics(t, path)["stages"].([]any)
	for _, stage := range stages {
		plan, _ := stage.(map[string]any)["plan"].(map[string]any)
		if plan["kind"] != "managed_arrow_two_way_join" {
			continue
		}
		allowlist := []string{"prepare_ns", "probe_and_merge_ns", "ipc_read_decode_ns", "partial_consume_ns",
			"partial_frames", "partial_groups", "build_pages", "probe_pages"}
		if len(plan) != len(allowlist)+1 {
			t.Fatalf("unexpected two-way phase fields: %v", plan)
		}
		for _, field := range allowlist {
			if n, ok := plan[field].(float64); !ok || n <= 0 {
				t.Fatalf("missing or invalid %s: %v", field, plan)
			}
		}
		if plan["ipc_read_decode_ns"].(float64)+plan["partial_consume_ns"].(float64) > plan["probe_and_merge_ns"].(float64) {
			t.Fatalf("callback phases exceed probe duration: %v", plan)
		}
		return
	}
	t.Fatalf("missing two-way phase diagnostics: %v", stages)
}
