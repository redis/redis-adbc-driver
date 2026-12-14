// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"strings"
	"testing"
)

const arrowMixedWhereQuery = `SELECT SUM(f.amount),CAST(AVG(f.amount) AS DECIMAL(7,2)),COUNT(*)
	FROM it_mixed_f f,it_mixed_d d,it_mixed_a a
	WHERE ((f.demo=d.k AND d.marital='M' AND f.price BETWEEN 10.00 AND 20.00)
		OR (f.demo=d.k AND d.marital='S' AND f.price BETWEEN 20.00 AND 30.00))
	AND ((f.addr=a.k AND a.country='US' AND a.state IN ('TX','OH') AND f.profit>=0)
		OR (f.addr=a.k AND a.country='US' AND a.state IN ('TX','VA') AND f.profit<=10))`

const arrowMixedWhereOnlyInOn = `SELECT SUM(f.amount)
	FROM it_mixed_f f JOIN it_mixed_d d
	  ON ((f.demo=d.k AND d.marital='M' AND f.price BETWEEN 10.00 AND 20.00)
		OR (f.demo=d.k AND d.marital='S' AND f.price BETWEEN 20.00 AND 30.00))
	JOIN it_mixed_a a ON f.addr=a.k WHERE a.country='US'`

func TestBindArrowMixedWhereArms(t *testing.T) {
	const tables = `WITH
		it_mixed_f(demo,addr,price,profit,amount) AS (VALUES
			(1,1,CAST(20 AS DECIMAL(7,2)),CAST(5 AS DECIMAL(7,2)),CAST(4 AS DECIMAL(7,2)))),
		it_mixed_d(k,marital) AS (VALUES (1,'M')),
		it_mixed_a(k,country,state) AS (VALUES (1,'US','TX')) `
	for _, test := range []struct {
		name, from, to string
		want           bool
	}{
		{name: "factored same edges", want: true},
		{name: "mixed only in ON", from: arrowMixedWhereQuery, to: arrowMixedWhereOnlyInOn},
		{name: "non-common join edge", from: "f.demo=d.k AND d.marital='S'", to: "f.addr=d.k AND d.marital='S'"},
		{name: "inexact decimal coefficient", from: "10.00 AND 20.00", to: "10.001 AND 20.00"},
		{name: "row-dependent expression", from: "f.profit>=0", to: "f.profit>=f.price"},
		{name: "NOT of a mixed group", from: "AND ((f.addr", to: "AND NOT ((f.addr"},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, plan := deferredTestPlan(t, tables+strings.Replace(arrowMixedWhereQuery, test.from, test.to, 1))
			for _, item := range plan.meta.join.items {
				var rows int64 = 3
				projection := &arrowSegmentProjection{Scales: map[string]int32{}, Strings: map[string]bool{},
					Pages: []arrowSegmentBounds{{Rows: 3, IPCBytes: 96}}}
				for _, col := range item.base.Columns {
					if col.Type.Kind == KindString {
						projection.Strings[col.field()] = true
					} else {
						projection.Scales[col.field()] = col.Type.Scale
					}
				}
				item.base.SnapshotRows, item.base.SnapshotArrow = &rows, projection
			}
			where := wherePlan{residual: plan.sel.Where}
			env := e.newEnv(t.Context(), plan.meta.types(), nil)
			_, _, _, legacy := bindArrowMultiJoinLocalIntegerOR(plan, where, plan.aggregateCalls(), env, true, true, true, false, false, true)
			if legacy {
				t.Fatal("mixed predicates must use V13")
			}
			_, program, _, ok := bindArrowMultiJoinMixedWhere(plan, where, plan.aggregateCalls(), env, true, true, true, false, false, true, true)
			if ok != test.want {
				t.Fatalf("admitted = %v, want %v", ok, test.want)
			}
			if !ok {
				return
			}
			if len(program.Dimensions) != 2 || len(program.WhereArms) != 2 ||
				len(program.WhereArms[0]) != 2 || len(program.WhereArms[1]) != 2 ||
				len(program.WhereArms[0][0]) != 3 || len(program.WhereArms[1][0]) != 2 ||
				len(program.TextFilters) != 1 {
				t.Fatalf("bad exact grouped program: %+v", program)
			}
		})
	}
}

func TestArrowMixedWhereArmsLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_MIXED_WHERE_ARMS_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with ARROW.SEGMENT.TABLEJOIN.PLAN.V13")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_mixed_f:demo,addr,price,profit,amount;public.it_mixed_d:k,marital;public.it_mixed_a:k,country,state")
	tables := []string{"it_mixed_f", "it_mixed_d", "it_mixed_a"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_mixed_f AS SELECT demo,addr,CAST(price AS DECIMAL(7,2)) AS price,
		CAST(profit AS DECIMAL(7,2)) AS profit,CAST(amount AS DECIMAL(7,2)) AS amount
		FROM (VALUES (1,1,20,5,4),(1,1,10,5,3),(1,2,25,5,8),(2,1,20,5,30),
			(1,1,NULL,5,40),(1,1,30,NULL,100),(1,3,10,5,20),(1,1,20,15,2))
		v(demo,addr,price,profit,amount)`)
	h.exec(`CREATE TABLE it_mixed_d AS SELECT * FROM (VALUES (1,'M'),(1,'S'),(1,NULL),(2,NULL)) v(k,marital)`)
	h.exec(`CREATE TABLE it_mixed_a AS SELECT * FROM (VALUES (1,'US','TX'),(2,'US','CA'),(3,'GB','TX')) v(k,country,state)`)
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_MIXED_WHERE_ARMS", mode)
		h.expectRows(arrowMixedWhereQuery, "15.00|3.00|5")
		m := projectedJoinMetrics(t, h, arrowMixedWhereQuery)
		if mode == "1" && (m["managed_mixed_where_plans"] != 1 || m["managed_mixed_where_groups"] != 2 ||
			m["managed_mixed_where_leaves"] != 10) || mode == "0" && m["managed_mixed_where_plans"] != 0 {
			t.Fatalf("mode %s: unexpected mixed WHERE receipt: %v", mode, m)
		}
	}
}
