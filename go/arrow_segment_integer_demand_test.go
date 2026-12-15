// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestArrowMultiJoinFactoredIntegerBounds(t *testing.T) {
	const sql = `WITH f(k,measure) AS (VALUES (1,10)),
		d(k,yr,q) AS (VALUES (1,2000,CAST(1 AS SMALLINT))),
		a(k,yr) AS (VALUES (1,2000))
		SELECT d.yr,d.q,SUM(f.measure) FROM f,d,a
		WHERE f.k=d.k AND f.k=a.k AND (%s) GROUP BY d.yr,d.q`
	const shape = "(d.yr=2000 AND d.q=1) OR (2=d.q AND 2000=d.yr) OR (d.q=3 AND d.yr=2000)"
	for _, tc := range []struct {
		name, filter, setting string
		want                  []string
	}{
		{"disabled", shape, "0", nil},
		{"automatic fastest", shape, "", []string{"yr:eq:2000", "q:ge:1", "q:le:3"}},
		{"shared demand", shape, "1", []string{"yr:eq:2000", "q:ge:1", "q:le:3"}},
		{"signed edge and duplicate", "(d.yr=2000 AND d.q=-32768) OR (d.yr=2000 AND d.q=-32767) OR (d.yr=2000 AND d.q=-32767)", "1", []string{"yr:eq:2000", "q:ge:-32768", "q:le:-32767"}},
		{"width overflow", "(d.yr=2000 AND d.q=-32768) OR (d.yr=2000 AND d.q=-32769)", "1", nil},
		{"integer gap", "(d.yr=2000 AND d.q=1) OR (d.yr=2000 AND d.q=3)", "1", nil},
		{"different qualifier", "(d.yr=2000 AND d.q=1) OR (a.yr=2000 AND d.q=2)", "1", nil},
		{"NULL qualifier", "(d.yr=2000 AND d.q=1) OR (d.yr=NULL AND d.q=2)", "1", nil},
		{"NULL discriminator", "(d.yr=2000 AND d.q=1) OR (d.yr=2000 AND d.q=NULL)", "1", nil},
		{"untyped integer text", "(d.yr=2000 AND d.q=1) OR (d.yr=2000 AND d.q='2')", "1", nil},
		{"arithmetic", "(d.yr=2000 AND d.q=1) OR (d.yr=2000 AND d.q=1+1)", "1", nil},
		{"arm cap", strings.TrimSuffix(strings.Repeat("(d.yr=2000 AND d.q=1) OR ", 9), " OR "), "1", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(arrowMultiJoinIntegerDemandOption, tc.setting)
			e, p := deferredTestPlan(t, fmt.Sprintf(sql, tc.filter))
			for _, item := range p.meta.join.items {
				rows := int64(1)
				item.base.SnapshotRows = &rows
				projection := &arrowSegmentProjection{
					Data: snapshotDataID(item.base.prefix()), Pages: []arrowSegmentBounds{{Rows: 1}},
					Scales: map[string]int32{},
				}
				for _, col := range item.base.Columns {
					projection.Scales[col.field()] = col.Type.Scale
				}
				item.base.SnapshotArrow = projection
			}
			ctx := context.WithValue(t.Context(), fastestArrowOptimizationsKey{}, true)
			env := e.newEnv(ctx, p.meta.types(), nil)
			_, program, _, ok := bindArrowMultiJoin(p, wherePlan{residual: p.sel.Where}, p.aggregateCalls(), env, true)
			if ok != (tc.want != nil) {
				t.Fatalf("native binder admitted=%t, filters %+v", ok, program.Aggregate.Filters)
			}
			if !ok {
				return
			}
			var got []string
			for _, f := range program.Aggregate.Filters {
				got = append(got, program.Fields[f.Field].Name+":"+f.Op+":"+f.Value)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("native filters=%v want %v", got, tc.want)
			}
			_, withOR, _, admitted := bindArrowMultiJoinLocalIntegerOR(p, wherePlan{residual: p.sel.Where},
				p.aggregateCalls(), env, false, false, false, false, false, true)
			if !admitted || len(withOR.IntegerAny) != 0 || !reflect.DeepEqual(withOR.Aggregate.Filters, program.Aggregate.Filters) {
				t.Fatalf("integer OR capability changed factored bounds: admitted=%v program=%+v", admitted, withOR)
			}
		})
	}
}

func TestArrowSharedCTEIntegerDemand(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a Redis Software fixture with the Arrow module")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_int_dem_store:dt,addr,measure;public.it_int_dem_web:dt,addr,measure;public.it_int_dem_date:k,yr,q;public.it_int_dem_addr:k,county:text")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, table := range []string{"it_int_dem_store", "it_int_dem_web", "it_int_dem_date", "it_int_dem_addr"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_int_dem_date AS SELECT * FROM
		(VALUES (1,2000,1),(2,2000,2),(3,2000,3),(4,1999,2),(5,2000,4),(6,2000,NULL),(7,NULL,2)) d(k,yr,q)`)
	h.exec(`CREATE TABLE it_int_dem_addr AS SELECT * FROM (VALUES (1,'East'),(1,'East'),(2,NULL)) a(k,county)`)
	h.exec(`CREATE TABLE it_int_dem_store AS SELECT dt,addr,CAST(v AS DECIMAL(10,2)) AS measure FROM
		(VALUES (1,1,2),(1,1,3),(2,1,4),(3,1,6),(4,1,100),(5,1,100),(6,1,100),(7,1,100),(2,2,50)) f(dt,addr,v)`)
	h.exec(`CREATE TABLE it_int_dem_web AS SELECT dt,addr,CAST(v AS DECIMAL(10,2)) AS measure FROM
		(VALUES (1,1,3),(2,1,5),(3,1,9),(4,1,100),(5,1,100),(6,1,100),(7,1,100),(2,2,50)) f(dt,addr,v)`)
	const query = `WITH ss(county,yr,period,total) AS (
		SELECT a.county,d.yr,d.q,SUM(s.measure) FROM it_int_dem_store s,it_int_dem_date d,it_int_dem_addr a
		WHERE s.dt=d.k AND s.addr=a.k GROUP BY a.county,d.yr,d.q
	), ws(county,yr,period,total) AS (
		SELECT a.county,d.yr,d.q,SUM(w.measure) FROM it_int_dem_web w,it_int_dem_date d,it_int_dem_addr a
		WHERE w.dt=d.k AND w.addr=a.k GROUP BY a.county,d.yr,d.q
	)
	SELECT s1.county,s1.yr,s1.total,s2.total,s3.total,w1.total,w2.total,w3.total
	FROM ss s1, ss s2, ss s3, ws w1, ws w2, ws w3
	WHERE s1.county=s2.county AND s2.county=s3.county AND s1.county=w1.county
		AND w1.county=w2.county AND w1.county=w3.county
		AND s1.yr=2000 AND s1.period=1 AND s2.period=2 AND s2.yr=2000 AND s3.yr=2000 AND s3.period=3
		AND w1.yr=2000 AND w1.period=1 AND w2.period=2 AND w2.yr=2000 AND w3.yr=2000 AND w3.period=3`
	for _, tc := range []struct {
		mode  string
		plans int64
	}{{"0", 0}, {"1", 2}} {
		t.Setenv(arrowMultiJoinIntegerDemandOption, tc.mode)
		h.expectRows(query, "East|2000|10.00|8.00|12.00|6.00|10.00|18.00")
		if m := projectedJoinMetrics(t, h, query); m["managed_multi_join_plans"] != tc.plans {
			t.Fatalf("mode %s native grouped joins=%d, want %d (%+v)", tc.mode, m["managed_multi_join_plans"], tc.plans, m)
		}
	}
}
