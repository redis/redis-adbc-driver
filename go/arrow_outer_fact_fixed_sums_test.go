// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"math/big"
	"os"
	"slices"
	"strings"
	"testing"
)

const arrowOuterFactTestQuery = `
	SELECT o.name, SUM(f.sales), SUM(COALESCE(r.amount,0)), SUM(f.profit - COALESCE(r.loss,0))
	FROM it_outer_f f LEFT JOIN it_outer_r r ON f.ticket=r.ticket AND f.item=r.item,
	     it_outer_i i, it_outer_p p, it_outer_o o, it_outer_d d
	WHERE f.ds=d.k AND d.day BETWEEN DATE '2000-08-23' AND DATE '2000-09-22'
	  AND f.outlet=o.k AND f.item=i.k AND i.price>50 AND f.promo=p.k AND p.tv='N'
	GROUP BY o.name`

func TestBindArrowOuterFactSums(t *testing.T) {
	const fixtures = `WITH
		it_outer_f(ds,ticket,item,outlet,promo,sales,profit) AS
			(VALUES (1,10,2,1,1,CAST(4 AS DECIMAL(7,2)),CAST(3 AS DECIMAL(7,2)))),
		it_outer_r(ticket,item,amount,loss) AS
			(VALUES (10,2,CAST(2 AS DECIMAL(7,2)),CAST(1 AS DECIMAL(7,2)))),
		it_outer_i(k,price) AS (VALUES (2,CAST(51 AS DECIMAL(7,2)))),
		it_outer_p(k,tv) AS (VALUES (1,'N')),
		it_outer_o(k,name) AS (VALUES (1,'shop')),
		it_outer_d(k,day) AS (VALUES (1,DATE '2000-08-25'))`
	for _, tc := range []struct {
		name, query, prefix string
		want                bool
	}{
		{"independent dimensions", arrowOuterFactTestQuery, fixtures, true},
		{"return side selection", strings.Replace(arrowOuterFactTestQuery, "GROUP BY", "AND r.loss>0 GROUP BY", 1), fixtures, false},
		{"cross dimension equality", strings.Replace(arrowOuterFactTestQuery, "f.outlet=o.k", "i.k=o.k", 1), fixtures, false},
		{"duplicate left key", strings.Replace(arrowOuterFactTestQuery, "f.item=r.item", "f.ticket=r.ticket", 1), fixtures, false},
		{"nonzero default", strings.Replace(arrowOuterFactTestQuery, "COALESCE(r.loss,0)", "COALESCE(r.loss,1)", 1), fixtures, false},
		{"different profit scale", arrowOuterFactTestQuery, strings.Replace(fixtures, "CAST(1 AS DECIMAL(7,2))", "CAST(1 AS DECIMAL(7,3))", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, plan := deferredTestPlan(t, tc.prefix+tc.query)
			for _, item := range plan.meta.join.items {
				var rows int64 = 3
				projection := &arrowSegmentProjection{
					Scales:  map[string]int32{},
					Strings: map[string]bool{},
					Pages:   []arrowSegmentBounds{{Rows: 3, IPCBytes: 96}},
				}
				for _, col := range item.base.Columns {
					if col.Type.Kind == KindString {
						projection.Strings[col.field()] = true
					} else {
						projection.Scales[col.field()] = col.Type.Scale
					}
				}
				item.base.SnapshotRows, item.base.SnapshotArrow = &rows, projection
			}
			lowered, ok := bindArrowOuterFactSums(plan, plan.aggregateCalls())
			if ok != tc.want {
				t.Fatalf("native shape admitted = %v, want %v", ok, tc.want)
			}
			if !ok {
				return
			}
			env := e.newEnv(t.Context(), lowered.plan.meta.types(), nil)
			_, program, choice, ok := bindArrowMultiJoinCapabilities(lowered.plan, lowered.where, lowered.native[:],
				env, true, true, false, false, false)
			if !ok || len(program.Dimensions) != 5 || len(program.Aggregate.Reductions) != 4 {
				t.Fatalf("lowered fixed plan refused: %+v", program)
			}
			order := make([]string, len(choice.order))
			for i, relation := range choice.order {
				order[i] = lowered.plan.meta.join.items[relation].alias
			}
			if !slices.Equal(order, []string{"f", "d", "i", "p", "o", "r"}) ||
				!program.Dimensions[4].Left || len(program.Dimensions[4].Keys) != 2 ||
				program.Aggregate.Reductions[3].Input.Right.Op != "if_null" ||
				plan.meta.join.items[1].alias != "r" || plan.meta.join.items[2].on != nil {
				t.Fatalf("incorrect native order/program or mutated SQL join: %v %+v", order, program)
			}
		})
	}
}

func TestArrowOuterFactSumNulls(t *testing.T) {
	ret, profit := &Func{Name: "SUM"}, &Func{Name: "SUM"}
	typ := decimalType(38, 2)
	bound := arrowOuterFactSums{native: [4]*Func{{}, {}, {}, {}}, returnsType: typ, profitType: typ}
	cents := func(n int64) Value { return decimalValue(big.NewInt(n), 38, 2) }
	null := nullValue(typ)
	for _, tc := range []struct {
		name            string
		rawReturn, a, b Value
		returns, profit string
	}{
		{"both partials", cents(150), cents(250), cents(-50), "1.50", "2.00"},
		{"all profits null", cents(200), null, null, "2.00", ""},
		{"unmatched or null returns", null, null, cents(-125), "0.00", "-1.25"},
		{"loss on every eligible row", null, cents(730), cents(0), "0.00", "7.30"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			group := aggGroup{results: map[*Func]Value{
				bound.native[1]: tc.rawReturn, bound.native[2]: tc.a, bound.native[3]: tc.b,
			}}
			if !bound.finish(group, ret, profit) {
				t.Fatal("exact fixed sums were declined")
			}
			a, b := group.results[ret], group.results[profit]
			if a.T != typ || b.T != typ || a.Null || a.Text() != tc.returns ||
				b.Null != (tc.profit == "") || !b.Null && b.Text() != tc.profit {
				t.Fatalf("returns=%+v profit=%+v", a, b)
			}
		})
	}
}

func TestArrowOuterFactFixedSumsLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_OUTER_FACT_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with native expanded table joins")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", strings.Join([]string{
		"public.it_outer_f:ds,ticket,item,outlet,promo,sales,profit", "public.it_outer_r:ticket,item,amount,loss",
		"public.it_outer_i:k,price", "public.it_outer_p:k,tv", "public.it_outer_o:k,name", "public.it_outer_d:day,k",
	}, ";"))
	for _, table := range []string{"it_outer_f", "it_outer_r", "it_outer_i", "it_outer_p", "it_outer_o", "it_outer_d"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_outer_f AS
		SELECT ds,ticket,item,outlet,promo,CAST(sales AS DECIMAL(7,2)) AS sales,CAST(profit AS DECIMAL(7,2)) AS profit
		FROM (VALUES (1,100,10,1,1,12.00,5.00),(2,200,20,1,1,8.00,-3.00),(2,201,20,2,1,NULL,NULL),
			(2,202,20,1,1,7.00,2.00),(1,206,20,3,1,3.00,1.00),
			(3,203,20,1,1,500.00,500.00),(1,204,30,1,1,500.00,500.00),
			(1,205,20,1,2,500.00,500.00),(1,207,20,1,3,500.00,500.00),
			(4,208,20,1,1,500.00,500.00)) v(ds,ticket,item,outlet,promo,sales,profit)`)
	h.exec(`CREATE TABLE it_outer_r AS
		SELECT ticket,item,CAST(amount AS DECIMAL(7,2)) AS amount,CAST(loss AS DECIMAL(7,2)) AS loss
		FROM (VALUES (100,10,2.00,1.50),(100,10,NULL,NULL),(100,20,99.00,99.00),
			(201,20,1.25,4.00),(202,NULL,99.00,99.00)) v(ticket,item,amount,loss)`)
	h.exec(`CREATE TABLE it_outer_i AS SELECT k,CAST(price AS DECIMAL(7,2)) AS price
		FROM (VALUES (10,51),(10,52),(20,55),(30,50)) v(k,price)`)
	h.exec(`CREATE TABLE it_outer_p AS SELECT * FROM (VALUES (1,'N'),(2,NULL),(3,'Y')) v(k,tv)`)
	h.exec(`CREATE TABLE it_outer_o AS SELECT * FROM (VALUES (1,'main'),(2,'nulls'),(3,'unmatched')) v(k,name)`)
	h.exec(`CREATE TABLE it_outer_d AS SELECT * FROM
		(VALUES (1,DATE '2000-08-23'),(2,DATE '2000-09-22'),(3,DATE '2000-09-23'),(4,DATE '2000-08-22')) v(k,day)`)
	want := []string{"main|63.00|4.00|16.00", "nulls|NULL|1.25|NULL", "unmatched|3.00|0.00|1.00"}
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_OUTER_FACT_FIXED_SUMS", mode)
		got, _ := h.query(arrowOuterFactTestQuery)
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("mode %s: rows=%q want %q", mode, got, want)
		}
		m := projectedJoinMetrics(t, h, arrowOuterFactTestQuery)
		if (m["managed_outer_fact_fixed_sums"] == 1) != (mode == "1") {
			t.Fatalf("mode %s: unexpected native receipt: %v", mode, m)
		}
	}
}
