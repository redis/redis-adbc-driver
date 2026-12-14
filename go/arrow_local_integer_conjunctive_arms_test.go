// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const localIntegerSeason = "d.y=1999 OR (d.y=1999-1 AND d.m=12) OR (d.y=1999+1 AND d.m=1)"

func TestBindArrowLocalIntegerConjunctiveArms(t *testing.T) {
	const base = `WITH f(d,s,v) AS (VALUES (1,1,CAST(10 AS DECIMAL(7,2)))),
		d(k,y,m) AS (VALUES (1,CAST(1999 AS SMALLINT),1)), s(k) AS (VALUES (1))
		SELECT d.y,d.m,SUM(f.v),RANK() OVER (ORDER BY d.y,d.m)
		FROM f JOIN d ON f.d=d.k JOIN s ON f.s=s.k WHERE `
	const suffix = " GROUP BY d.y,d.m"
	for _, tc := range []struct {
		name, condition, flag string
		want                  int
	}{
		{"same-relation seasonal bounds", localIntegerSeason, "1", 4},
		{"disabled", localIntegerSeason, "0", 0},
		{"global budget", "(" + localIntegerSeason + ") AND (d.m=1 OR d.m=3) AND (d.m=2 OR d.m=4) AND (d.m=3 OR d.m=5)", "1", 0},
		{"expansion budget", localIntegerSeason + " OR (d.y=2001 AND d.m=2)", "1", 0},
		{"width", strings.Replace(localIntegerSeason, "1999-1", "32768", 1), "1", 0},
		{"NULL", strings.Replace(localIntegerSeason, "d.m=12", "d.m=NULL", 1), "1", 0},
		{"failing constant", strings.Replace(localIntegerSeason, "1999-1", "1999/0", 1), "1", 0},
		{"mixed owners", strings.Replace(localIntegerSeason, "d.m=12", "s.k=12", 1), "1", 0},
		{"column expression", strings.Replace(localIntegerSeason, "d.m=12", "d.m+1=12", 1), "1", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(arrowLocalIntegerConjunctiveArmsOption, tc.flag)
			e, plan := deferredTestPlan(t, base+tc.condition+suffix)
			for _, item := range plan.meta.join.items {
				rows := int64(3)
				proj := &arrowSegmentProjection{Scales: map[string]int32{},
					Pages: []arrowSegmentBounds{{Rows: 3, IPCBytes: 96}}}
				for _, col := range item.base.Columns {
					proj.Scales[col.field()] = col.Type.Scale
				}
				item.base.SnapshotRows, item.base.SnapshotArrow = &rows, proj
			}
			env := e.newEnv(t.Context(), plan.meta.types(), nil)
			_, program, _, ok := bindArrowMultiJoinLocalIntegerOR(plan,
				wherePlan{residual: plan.sel.Where}, plan.aggregateCalls(), env, true, true, true, false, false, true)
			if ok != (tc.want > 0) || len(program.IntegerAny) != tc.want {
				t.Fatalf("unexpected native admission %v: %+v", ok, program)
			}
			if ok {
				var want = [4][3]int64{{1999, 1998, 2000}, {1999, 12, 2000}, {1999, 1998, 1}, {1999, 12, 1}}
				for i, group := range program.IntegerAny {
					if len(group) != 3 {
						t.Fatalf("wrong arm count: %v", group)
					}
					for j, predicate := range group {
						if predicate.Value != want[i][j] ||
							program.Fields[predicate.Field].Relation != program.Fields[group[0].Field].Relation {
							t.Fatalf("wrong predicate groups: %+v", program.IntegerAny)
						}
					}
				}
			}
		})
	}
}

func TestArrowLocalIntegerConjunctiveArmsWindow(t *testing.T) {
	if os.Getenv("REDIS_ARROW_LOCAL_INTEGER_OR_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with ARROW.SEGMENT.TABLEJOIN.PLAN.V12")
	}
	t.Setenv("REDIS_ARROW_LOCAL_INTEGER_OR", "1")
	t.Setenv("REDIS_ARROW_DISJOINT_GROUP_BRANCHES", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_local_and_f:d,s,v;public.it_local_and_d:k,y,m;public.it_local_and_s:k,v")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	tables := []string{"it_local_and_f", "it_local_and_d", "it_local_and_s"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_local_and_f AS SELECT d,s,CAST(v AS DECIMAL(7,2)) v FROM (VALUES
		(1,1,4),(2,1,3),(2,1,NULL),(3,1,12),(4,1,90),(5,1,90),(6,1,90),(7,1,5),(8,1,NULL)) vals(d,s,v)
		UNION ALL SELECT 999,1,CAST(20 AS DECIMAL(7,2)) FROM generate_series(1,8192) filler(i)`)
	h.exec(`CREATE TABLE it_local_and_d AS SELECT * FROM (VALUES
		(1,1999,NULL),(2,1998,12),(2,1998,12),(3,2000,1),(4,1998,NULL),(5,2000,12),
		(6,NULL,1),(7,1999,1),(8,1999,2)) vals(k,y,m)`)
	h.exec(`CREATE TABLE it_local_and_s AS SELECT CAST(i AS INTEGER) k, 1 v FROM generate_series(1,1000) stores(i)`)
	query := `SELECT y,m,total,rn FROM (
			SELECT d.y,d.m,SUM(f.v) total,RANK() OVER (ORDER BY d.y,d.m NULLS LAST) rn
			FROM it_local_and_f f JOIN it_local_and_d d ON f.d=d.k JOIN it_local_and_s s ON f.s=s.k
			WHERE ` + localIntegerSeason + `
			GROUP BY d.y,d.m) computed ORDER BY rn`
	for _, flag := range []string{"0", "1"} {
		t.Setenv(arrowLocalIntegerConjunctiveArmsOption, flag)
		h.expectRows(query, "1998|12|6.00|1", "1999|1|5.00|2", "1999|2|NULL|3", "1999|NULL|4.00|4", "2000|1|12.00|5")
		m := projectedJoinMetrics(t, h, query)
		if flag == "0" && (m["managed_local_integer_or_plans"] != 0 || m["managed_window_join_plans"] != 3) ||
			flag == "1" && (m["managed_local_integer_or_plans"] != 1 || m["managed_local_integer_or_groups"] != 4 ||
				m["managed_window_join_plans"] != 1 || m["managed_table_join_plans"] != 1) {
			t.Fatalf("unexpected native path in mode %s: %v", flag, m)
		}
	}
}

func TestArrowConjunctivePageInventory(t *testing.T) {
	e, plan := deferredTestPlan(t, `WITH f(d,s,v) AS (VALUES (1,1,10)),
		d(k,y,m) AS (VALUES (1,1999,12)), s(k) AS (VALUES (1))
		SELECT d.y,SUM(f.v) FROM f JOIN d ON f.d=d.k JOIN s ON f.s=s.k
		WHERE `+localIntegerSeason+` GROUP BY d.y`)
	jp := plan.meta.join
	zero := int32(0)
	for i, item := range jp.items {
		filter := "k"
		if i == 0 {
			filter = "d"
		}
		p := &arrowSegmentProjection{Filter: filter, Scales: map[string]int32{filter: 0, "y": 0}}
		if i == 1 {
			for j := int64(0); j < 5; j++ {
				year := 1997 + j
				p.Pages = append(p.Pages, arrowSegmentBounds{Rows: 1, HasFilter: true, Min: j, Max: j,
					IntegerBounds: map[string]arrowSegmentIntegerBounds{"y": {Min: year, Max: year}}})
			}
		} else {
			p.Pages = []arrowSegmentBounds{{Rows: 1, HasFilter: true, Min: 1, Max: 1}}
		}
		rows := int64(len(p.Pages))
		item.base.SnapshotRows, item.base.SnapshotArrow = &rows, p
	}
	wp := wherePlan{residual: plan.sel.Where}
	env := e.newEnv(t.Context(), plan.meta.types(), nil)
	for _, changeOrder := range []bool{false, true} {
		seen := 0
		bind := func(_ wherePlan, _ []int) (arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool) {
			year := []int{1999, 2000, 1998}[seen]
			seen++
			order := []int{0, 1, 2}
			if changeOrder && seen == 2 {
				order = []int{0, 2, 1}
			}
			return arrowFixedBinding{}, arrowTableJoinProgram{
				Fields: []arrowTableJoinField{{Name: "d"}, {Name: "k", Relation: 1}, {Name: "y", Relation: 1},
					{Name: "s"}, {Name: "k", Relation: 2}},
				Dimensions: []arrowMultiJoinDimension{{Keys: [][2]int{{0, 1}}}, {Keys: [][2]int{{3, 4}}}},
				Aggregate: arrowFixedPlan{Scales: []*int32{&zero, &zero, &zero, &zero, &zero},
					Filters: []arrowFixedFilter{{Field: 2, Op: "eq", Value: strconv.Itoa(year)}}},
			}, arrowMultiJoinChoice{order: order}, true
		}
		inventory, ok := proveArrowConjunctivePageInventory(plan, wp, env, arrowTableJoinProgram{
			conjunctiveArms: 1, conjunctiveTerm: plan.sel.Where,
		}, bind)
		if ok == changeOrder {
			t.Fatalf("inventory use %v with differing leading orders %t", ok, changeOrder)
		}
		if !changeOrder && (!slices.Equal(inventory.order, []int{0, 1, 2}) ||
			!slices.Equal(inventory.buildPages[1], []int{1, 2, 3}) || !slices.Equal(inventory.buildPages[2], []int{0})) {
			t.Fatalf("wrong union of exact branch build pages: %+v", inventory)
		}
	}
}
