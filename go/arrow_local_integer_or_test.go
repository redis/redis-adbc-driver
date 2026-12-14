// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"strings"
	"testing"
)

const arrowIntegerORWeekend = `SELECT f.ticket,f.customer,a.city,SUM(f.amount) amt,SUM(f.profit) profit
	FROM it_local_or_f f,it_local_or_d d,it_local_or_s s,it_local_or_h h,it_local_or_a a
	WHERE f.day=d.k AND f.shop=s.k AND f.house=h.k AND f.addr=a.k
	  AND (h.deps=4 OR h.vehicles=3) AND d.dow IN (6,0)
	  AND d.yr IN (1999,1999+1,1999+2) AND s.city IN ('West','East')
	GROUP BY f.ticket,f.customer,a.city,f.addr`

const arrowIntegerORWeekday = `SELECT f.ticket,f.customer,s.city,SUM(f.amount) amt,SUM(f.profit) profit
	FROM it_local_or_f f,it_local_or_d d,it_local_or_s s,it_local_or_h h
	WHERE f.day=d.k AND f.shop=s.k AND f.house=h.k
	  AND (h.deps=6 OR h.vehicles>2) AND d.dow=1
	  AND d.yr IN (1999,1999+1,1999+2) AND s.employees BETWEEN 200 AND 295
	GROUP BY f.ticket,f.customer,s.city,f.addr`

func TestBindArrowLocalIntegerOR(t *testing.T) {
	const tables = `WITH
		it_local_or_f(day,shop,house,addr,ticket,customer,amount,profit) AS
			(VALUES (1,1,1,1,1,1,CAST(1 AS DECIMAL(7,2)),CAST(1 AS DECIMAL(7,2)))),
		it_local_or_d(k,yr,dow) AS (VALUES (1,1999,0)),
		it_local_or_s(k,city,employees) AS (VALUES (1,'West',250)),
		it_local_or_h(k,deps,vehicles) AS (VALUES (1,CAST(4 AS SMALLINT),3)),
		it_local_or_a(k,city) AS (VALUES (1,'Bought')) `
	tests := []struct {
		name, sql string
		groups    int
	}{
		{"weekend and household", arrowIntegerORWeekend, 2},
		{"weekday and household", arrowIntegerORWeekday, 1},
		{"fold an exact integer", strings.Replace(arrowIntegerORWeekend, "h.deps=4", "h.deps=2+2", 1), 2},
		{"cross relation", strings.Replace(arrowIntegerORWeekend, "h.vehicles=3", "d.dow=3", 1), 0},
		{"arithmetic on a column", strings.Replace(arrowIntegerORWeekend, "h.deps=4", "h.deps+1=5", 1), 0},
		{"constant outside the declared width", strings.Replace(arrowIntegerORWeekend, "h.deps=4", "h.deps=32768", 1), 0},
		{"NULL comparison", strings.Replace(arrowIntegerORWeekend, "h.deps=4", "h.deps=NULL", 1), 0},
		{"too many OR groups", strings.Replace(arrowIntegerORWeekend, "GROUP BY",
			strings.Repeat("AND (h.deps=1 OR h.vehicles=2) ", 7)+"GROUP BY", 1), 0},
		{"too many leaves in one OR", strings.Replace(arrowIntegerORWeekend, "h.vehicles=3",
			strings.Repeat("h.vehicles>2 OR ", 15)+"h.vehicles=3", 1), 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			e, plan := deferredTestPlan(t, tables+test.sql)
			for _, item := range plan.meta.join.items {
				var rows int64 = 3
				proj := &arrowSegmentProjection{Scales: map[string]int32{}, Strings: map[string]bool{},
					Pages: []arrowSegmentBounds{{Rows: 3, IPCBytes: 96}}}
				for _, col := range item.base.Columns {
					if col.Type.Kind == KindString {
						proj.Strings[col.field()] = true
					} else {
						proj.Scales[col.field()] = col.Type.Scale
					}
				}
				item.base.SnapshotRows, item.base.SnapshotArrow = &rows, proj
			}
			where := wherePlan{residual: plan.sel.Where}
			env := e.newEnv(t.Context(), plan.meta.types(), nil)
			_, _, _, legacy := bindArrowMultiJoinCapabilities(plan, where, plan.aggregateCalls(), env, true, true, true, false, false)
			if legacy {
				t.Fatal("legacy planning admitted a non-contiguous integer OR")
			}
			_, program, _, ok := bindArrowMultiJoinLocalIntegerOR(plan, where, plan.aggregateCalls(), env,
				true, true, true, false, false, true)
			if ok != (test.groups != 0) || len(program.IntegerAny) != test.groups {
				t.Fatalf("unexpected grouped join admission: %v, %+v", ok, program)
			}
			for _, group := range program.IntegerAny {
				rel := program.Fields[group[0].Field].Relation
				if len(group) != 2 || program.Fields[group[1].Field].Relation != rel {
					t.Fatalf("invalid scope for local integer OR: %+v", program)
				}
			}
		})
	}
}

func TestArrowLocalIntegerORGroupedJoinLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_LOCAL_INTEGER_OR_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with ARROW.SEGMENT.TABLEJOIN.PLAN.V12")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", strings.Join([]string{
		"public.it_local_or_f:day,shop,house,addr,ticket,customer,amount,profit",
		"public.it_local_or_d:yr,k,dow", "public.it_local_or_s:k,city,employees",
		"public.it_local_or_h:k,deps,vehicles", "public.it_local_or_a:k,city",
	}, ";"))
	tables := []string{"it_local_or_f", "it_local_or_d", "it_local_or_s", "it_local_or_h", "it_local_or_a"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_local_or_f AS SELECT day,shop,house,addr,ticket,customer,
		CAST(amount AS DECIMAL(7,2)) AS amount,CAST(profit AS DECIMAL(7,2)) AS profit
		FROM (VALUES (1,1,1,1,1,100,5,4),(2,1,2,2,2,100,3,1),(2,1,3,1,3,100,60,40),
			(2,1,4,1,4,100,60,40),(3,1,5,1,5,100,8,6),(4,1,6,1,6,100,2,-1),
			(3,1,1,2,7,100,9,1),(5,1,1,1,8,100,60,40),(6,1,1,1,9,100,60,40))
		v(day,shop,house,addr,ticket,customer,amount,profit)`)
	h.exec(`CREATE TABLE it_local_or_d AS SELECT * FROM (VALUES
		(1,1999,0),(2,2000,6),(3,2001,1),(4,2001,1),(5,2002,0),(6,2000,NULL)) v(k,yr,dow)`)
	h.exec(`CREATE TABLE it_local_or_s AS SELECT * FROM (VALUES (1,'West',250)) v(k,city,employees)`)
	h.exec(`CREATE TABLE it_local_or_h AS SELECT * FROM (VALUES
		(1,4,3),(1,4,NULL),(2,NULL,3),(3,NULL,NULL),(4,2,NULL),(5,6,1),(6,2,4)) v(k,deps,vehicles)`)
	h.exec(`CREATE TABLE it_local_or_a AS SELECT * FROM (VALUES (1,'Bought'),(2,'Elsewhere')) v(k,city)`)
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_LOCAL_INTEGER_OR", mode)
		for _, test := range []struct {
			sql    string
			groups int64
			want   []string
		}{
			{arrowIntegerORWeekend, 2, []string{"1|100|Bought|10.00|8.00", "2|100|Elsewhere|3.00|1.00"}},
			{arrowIntegerORWeekday, 1, []string{"5|100|West|8.00|6.00", "6|100|West|2.00|-1.00", "7|100|West|9.00|1.00"}},
		} {
			query := "SELECT * FROM (" + test.sql + ") reduced ORDER BY ticket"
			h.expectRows(query, test.want...)
			metrics := projectedJoinMetrics(t, h, query)
			if mode == "1" && (metrics["managed_local_integer_or_plans"] != 1 ||
				metrics["managed_local_integer_or_groups"] != test.groups) ||
				mode == "0" && metrics["managed_local_integer_or_plans"] != 0 {
				t.Fatalf("mode %s, expected %d local native groups: %v", mode, test.groups, metrics)
			}
		}
	}
}
