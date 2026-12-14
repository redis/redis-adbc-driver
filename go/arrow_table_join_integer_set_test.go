// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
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

func TestArrowTableJoinContiguousIntegerBounds(t *testing.T) {
	for _, tc := range []struct {
		name, years string
		want        bool
	}{
		{"exact contiguous expression list", "2000,2000+1,2000+2,2000+3", true},
		{"sparse integer list", "2000,2000+2", false},
		{"NULL list member", "2000,2001,NULL", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, plan := deferredTestPlan(t, `WITH f(k,n) AS (VALUES (1,10)),
				d(k,y) AS (VALUES (1,2000))
				SELECT f.n,COUNT(*) FROM f,d WHERE f.k=d.k AND d.y IN (`+tc.years+`) GROUP BY f.n`)
			for _, item := range plan.meta.join.items {
				p := &arrowSegmentProjection{Scales: map[string]int32{}}
				for _, col := range item.base.Columns {
					p.Scales[col.field()] = 0
				}
				item.base.SnapshotArrow = p
			}
			ctx := context.Background()
			_, program, ok := bindArrowTableJoin(plan, wherePlan{residual: plan.sel.Where},
				plan.aggregateCalls(), e.newEnv(ctx, plan.meta.types(), nil), 1)
			if ok != tc.want {
				t.Fatalf("program admitted = %v, want %v", ok, tc.want)
			}
			if ok {
				filters := program.Aggregate.Filters
				if len(filters) != 2 || filters[0].Op != "ge" || filters[0].Value != "2000" ||
					filters[1].Op != "le" || filters[1].Value != "2003" ||
					filters[0].Field != filters[1].Field || program.Fields[filters[0].Field].Name != "y" ||
					len(program.IntegerSets) != 0 {
					t.Fatalf("incorrect legacy-compatible range plan: %+v", program)
				}
			}
		})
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

	terminal := strings.Replace(empty, "COUNT(DISTINCT ps.sk)", "COUNT(DISTINCT ps.sk) AS supplier_cnt", 1)
	terminal = strings.Replace(terminal, "ORDER BY 1,2,3", "ORDER BY supplier_cnt ASC,p.brand DESC NULLS LAST,p.kind,p.sz", 1)
	t.Setenv(compactDistinctAntiFinishOption, "0")
	t.Setenv("REDIS_ARROW_NATIVE_GROUP_PHASE_TIMING", "1")
	h.expectRows(terminal, "B|Regular|9|0", "A|Regular|3|4")
	ordinary := projectedJoinMetrics(t, h, terminal)
	t.Setenv(compactDistinctAntiFinishOption, "1")
	h.expectRows(terminal, "B|Regular|9|0", "A|Regular|3|4")
	finished := projectedJoinMetrics(t, h, terminal)
	if ordinary["compact_distinct_anti_finish_plans"] != 0 ||
		finished["compact_distinct_anti_finish_plans"] != 1 || finished["compact_distinct_anti_finish_rows"] != 2 ||
		ordinary["compact_distinct_anti_output_ns"] == 0 || finished["compact_distinct_anti_output_ns"] == 0 ||
		ordinary["projected_distinct_anti_groups"] != finished["projected_distinct_anti_groups"] ||
		ordinary["streamed_distinct_keys"] != finished["streamed_distinct_keys"] {
		t.Fatalf("unexpected compact finish receipts: ordinary=%v terminal=%v", ordinary, finished)
	}
	limited := terminal + " LIMIT 1"
	h.expectRows(limited, "B|Regular|9|0")
	if m := projectedJoinMetrics(t, h, limited); m["compact_distinct_anti_finish_plans"] != 0 {
		t.Fatalf("limited query bypassed its ordinary finish: %v", m)
	}
}
