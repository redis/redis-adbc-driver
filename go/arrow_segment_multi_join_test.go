// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestArrowProjectedMultiJoin(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a Redis Software fixture with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_multijoin_f:k,measure;public.it_multijoin_d:k,parent;public.it_multijoin_p:k,aux,region")
	for _, table := range []string{"it_multijoin_f", "it_multijoin_d", "it_multijoin_p"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_multijoin_f AS SELECT * FROM (VALUES
		(1,10),(1,15),(2,100),(3,5),(NULL,9)) vals(k,measure)`)
	h.exec(`CREATE TABLE it_multijoin_d AS SELECT * FROM (VALUES
		(1,7),(1,7),(1,8),(2,8),(3,NULL)) vals(k,parent)`)
	h.exec(`CREATE TABLE it_multijoin_p AS SELECT * FROM (VALUES
		(7,1,'north'),(8,2,'south'),(9,3,NULL)) vals(k,aux,region)`)
	const snowflake = `SELECT p.region,COUNT(*),SUM(f.measure) FROM it_multijoin_f f
		JOIN it_multijoin_d d ON f.k=d.k JOIN it_multijoin_p p ON d.parent=p.k
		WHERE p.region='north' GROUP BY p.region`
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "0")
	h.expectRows(snowflake, "north|4|50")
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "1")
	h.expectRows(snowflake, "north|4|50")
	metrics := projectedJoinMetrics(t, h, snowflake)
	if metrics["managed_multi_join_plans"] != 1 || metrics["managed_table_join_build_pages"] != 2 {
		t.Fatalf("expected one multiway module join using two build pages: %v", metrics)
	}
	const outer = `SELECT p.region,COUNT(*),SUM(f.measure) FROM it_multijoin_f f
		JOIN it_multijoin_d d ON f.k=d.k LEFT JOIN it_multijoin_p p ON d.parent=p.k AND f.k=p.aux
		GROUP BY p.region ORDER BY p.region NULLS LAST`
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "0")
	h.expectRows(outer, "north|4|50", "south|1|100", "NULL|3|30")
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "1")
	h.expectRows(outer, "north|4|50", "south|1|100", "NULL|3|30")
	if metrics := projectedJoinMetrics(t, h, outer); metrics["managed_multi_join_plans"] != 1 {
		t.Fatalf("expected a projected multiway composite LEFT join: %v", metrics)
	}
	const counts = `SELECT COUNT(*) FROM it_multijoin_f f JOIN it_multijoin_d d ON f.k=d.k`
	t.Setenv("REDIS_ARROW_SEGMENT_PREAGGREGATE", "0")
	h.expectRows(counts, "8")
	t.Setenv("REDIS_ARROW_SEGMENT_PREAGGREGATE", "1")
	h.expectRows(counts, "8")
	if metrics := projectedJoinMetrics(t, h, counts); metrics["managed_preaggregated_join_rows"] != 2 {
		t.Fatalf("expected two build duplicates to be preaggregated: %v", metrics)
	}
	oldMinimum := snowflakeMinFactRows
	snowflakeMinFactRows = 1
	t.Cleanup(func() { snowflakeMinFactRows = oldMinimum })
	const plain = `SELECT v FROM (SELECT f.measure AS v FROM it_multijoin_f f LEFT JOIN it_multijoin_p p ON f.k=p.aux) joined ORDER BY v`
	t.Setenv("REDIS_ARROW_COLUMNAR_PROBE", "0")
	h.expectRows(plain, "5", "9", "10", "15", "100")
	if metrics := projectedJoinMetrics(t, h, plain); metrics["columnar_join_probe_rows"] != 0 {
		t.Fatalf("columnar probe is disabled: %v", metrics)
	}
	t.Setenv("REDIS_ARROW_COLUMNAR_PROBE", "1")
	h.expectRows(plain, "5", "9", "10", "15", "100")
	if metrics := projectedJoinMetrics(t, h, plain); metrics["columnar_join_probe_rows"] == 0 {
		t.Fatalf("expected the serial join to use the columnar probe: %v", metrics)
	}
}

func TestArrowProjectedSixWayJoin(t *testing.T) {
	if os.Getenv("REDIS_ARROW_TABLE_JOIN_V3_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_TABLE_JOIN_V3_EXTERNAL_TEST=1 on Redis Software with ARROW.SEGMENT.TABLEJOIN.PLAN.V3")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_six_f:orderkey,suppkey,price,discount;"+
		"public.it_six_o:orderdate,orderkey,custkey;public.it_six_c:custkey,nationkey;"+
		"public.it_six_s:suppkey,nationkey;public.it_six_n:nationkey,regionkey,name;"+
		"public.it_six_r:regionkey,name")
	for _, table := range []string{"it_six_f", "it_six_o", "it_six_c", "it_six_s", "it_six_n", "it_six_r"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_six_f AS SELECT orderkey,suppkey,
		CAST(price AS DECIMAL(10,2)) AS price,CAST(discount AS DECIMAL(10,2)) AS discount
		FROM (VALUES (10,10,50,0.10),(11,10,100,0.20),(12,11,30,0.20),
		(13,10,70,0.10),(10,NULL,100,0),(NULL,10,100,0),(10,10,NULL,0)) v(orderkey,suppkey,price,discount)`)
	h.exec(`CREATE TABLE it_six_o AS SELECT orderkey,custkey,CAST(day AS DATE) AS orderdate
		FROM (VALUES (10,1,'1994-01-01'),(11,2,'1994-12-31'),(12,2,'1994-03-01'),(13,1,'1995-01-01'))
		v(orderkey,custkey,day)`)
	h.exec(`CREATE TABLE it_six_c AS SELECT * FROM (VALUES (1,7),(2,8)) v(custkey,nationkey)`)
	h.exec(`CREATE TABLE it_six_s AS SELECT * FROM (VALUES (10,7),(11,8)) v(suppkey,nationkey)`)
	h.exec(`CREATE TABLE it_six_n AS SELECT * FROM (VALUES (7,1,'East'),(8,2,'West')) v(nationkey,regionkey,name)`)
	h.exec(`CREATE TABLE it_six_r AS SELECT * FROM (VALUES (1,'ASIA'),(2,'EUROPE')) v(regionkey,name)`)
	const query = `SELECT n.name,CAST(SUM(f.price * (1 - f.discount)) AS DECIMAL(12,2)) AS revenue
		FROM it_six_c c,it_six_o o,it_six_f f,it_six_s s,it_six_n n,it_six_r r
		WHERE c.custkey=o.custkey AND f.orderkey=o.orderkey AND f.suppkey=s.suppkey
		AND c.nationkey=s.nationkey AND s.nationkey=n.nationkey AND n.regionkey=r.regionkey
		AND r.name='ASIA' AND o.orderdate>=CAST('1994-01-01' AS DATE)
		AND o.orderdate<CAST('1995-01-01' AS DATE) GROUP BY n.name ORDER BY revenue DESC`
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "0")
	h.expectRows(query, "East|45.00")
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "1")
	h.expectRows(query, "East|45.00")
	metrics := projectedJoinMetrics(t, h, query)
	if metrics["managed_expanded_join_plans"] != 1 || metrics["managed_table_join_build_pages"] != 5 {
		t.Fatalf("expected one V3 module join using five build pages, got %v", metrics)
	}
}

func TestArrowProjectedAntiJoinBeforeInnerJoin(t *testing.T) {
	if os.Getenv("REDIS_ARROW_TABLE_JOIN_V8_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_TABLE_JOIN_V8_EXTERNAL_TEST=1 on Redis Software with ARROW.SEGMENT.TABLEJOIN.PLAN.V8")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_antijoin_f:d,k,s,v;"+
		"public.it_antijoin_r:k,s,payload;public.it_antijoin_date:d,yr")
	for _, table := range []string{"it_antijoin_f", "it_antijoin_r", "it_antijoin_date"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_antijoin_f AS SELECT * FROM (VALUES
		(1,7,1,3),(2,8,1,5),(2,NULL,1,8),(NULL,7,1,13),(3,7,2,21),(4,7,1,34)) vals(k,s,d,v)
		UNION ALL SELECT 9,9,CAST(x AS INTEGER),1 FROM generate_series(10000,19000) s(x)`)
	h.exec(`CREATE TABLE it_antijoin_r AS SELECT * FROM (VALUES
		(1,7,NULL),(1,7,NULL),(2,8,9),(4,NULL,8),(NULL,7,7)) vals(k,s,payload)`)
	h.exec(`CREATE TABLE it_antijoin_date AS SELECT * FROM (VALUES (1,2000),(1,2000)) vals(d,yr)`)
	const eligible = `SELECT day.yr,COUNT(*),SUM(f.v) FROM it_antijoin_f f
		LEFT JOIN it_antijoin_r r ON f.k=r.k AND f.s=r.s
		JOIN it_antijoin_date day ON f.d=day.d
		WHERE r.k IS NULL GROUP BY day.yr`
	t.Setenv("REDIS_ARROW_SEGMENT_JOIN_ANTI", "0")
	h.expectRows(eligible, "2000|6|110")
	t.Setenv("REDIS_ARROW_SEGMENT_JOIN_ANTI", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_JOIN_ANTI_ORDER", "0")
	h.expectRows(eligible, "2000|6|110")
	original := projectedJoinMetrics(t, h, eligible)
	t.Setenv("REDIS_ARROW_SEGMENT_JOIN_ANTI_ORDER", "1")
	h.expectRows(eligible, "2000|6|110")
	if reordered := projectedJoinMetrics(t, h, eligible); reordered["managed_join_anti_plans"] != 1 ||
		original["managed_join_anti_plans"] != 1 ||
		reordered["managed_table_join_probe_pages"] >= original["managed_table_join_probe_pages"] ||
		reordered["managed_table_join_pruned_pages"] == 0 {
		t.Fatalf("expected reordered projected anti join to skip a fact page: original=%v reordered=%v", original, reordered)
	}
	const nonKey = `SELECT day.yr,COUNT(*),SUM(f.v) FROM it_antijoin_f f
		LEFT JOIN it_antijoin_r r ON f.k=r.k AND f.s=r.s
		JOIN it_antijoin_date day ON f.d=day.d
		WHERE r.payload IS NULL GROUP BY day.yr`
	h.expectRows(nonKey, "2000|10|122")
	if metrics := projectedJoinMetrics(t, h, nonKey); metrics["managed_join_anti_plans"] != 0 {
		t.Fatalf("a nullable non-key is not proof of an anti join: %v", metrics)
	}
	const compact = `SELECT day.yr,SUM(f.v) FROM it_antijoin_f f
		LEFT JOIN it_antijoin_r r ON f.k=r.k AND f.s=r.s
		JOIN it_antijoin_date day ON f.d=day.d
		WHERE r.k IS NULL GROUP BY day.yr`
	t.Setenv("REDIS_ARROW_COMPACT_ANTI_GROUPS", "0")
	h.expectRows(compact, "2000|110")
	t.Setenv("REDIS_ARROW_COMPACT_ANTI_GROUPS", "1")
	h.expectRows(compact, "2000|110")
	if metrics := projectedJoinMetrics(t, h, compact); metrics["managed_compact_anti_group_plans"] != 1 {
		t.Fatalf("expected a completed compact anti group: %v", metrics)
	}
}

func TestBindArrowMultiJoinAntiKey(t *testing.T) {
	const query = `WITH
		f(k,s,d,v) AS (VALUES (1,7,1,3)),
		r(k,s,payload) AS (VALUES (1,7,10)),
		day(d,yr) AS (VALUES (1,2000))
		SELECT day.yr, COUNT(*), SUM(f.v) FROM f
		LEFT JOIN r ON f.k=r.k AND f.s=r.s JOIN day ON %s
		WHERE %s GROUP BY day.yr`
	for _, test := range []struct {
		name, where                      string
		supports, want, anti, dependency bool
	}{
		{"strict joined key", "r.k IS NULL", true, true, true, false},
		{"other strict joined key", "r.s IS NULL", true, true, true, false},
		{"dependent inner join", "r.k IS NULL", true, true, true, true},
		{"legacy module", "r.k IS NULL", false, false, false, false},
		{"nullable payload", "r.payload IS NULL", true, false, false, false},
		{"negative null test", "r.k IS NOT NULL", true, true, false, false},
		{"disjunction", "r.k IS NULL OR f.v=3", true, false, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			inner := "f.d=day.d"
			if test.dependency {
				inner = "r.k=day.d"
			}
			e, plan := deferredTestPlan(t, fmt.Sprintf(query, inner, test.where))
			for _, item := range plan.meta.join.items {
				rows := int64(1)
				item.base.SnapshotRows = &rows
				projection := &arrowSegmentProjection{
					Data:   snapshotDataID(item.base.prefix()),
					Pages:  []arrowSegmentBounds{{Rows: 1}},
					Scales: map[string]int32{},
				}
				for _, col := range item.base.Columns {
					projection.Scales[col.field()] = 0
				}
				item.base.SnapshotArrow = projection
			}
			env := e.newEnv(context.Background(), plan.meta.types(), nil)
			_, program, choice, ok := bindArrowMultiJoinCapabilities(plan, wherePlan{residual: plan.sel.Where},
				plan.aggregateCalls(), env, true, true, true, true, test.supports)
			if ok != test.want {
				t.Fatalf("binder admitted = %t, want %t, plan %+v", ok, test.want, program)
			}
			if ok && slices.ContainsFunc(program.Dimensions, func(d arrowMultiJoinDimension) bool { return d.Anti }) != test.anti {
				t.Fatalf("anti dimension mismatch: %+v", program)
			}
			if test.anti {
				wantOrder := []int{0, 2, 1}
				antiDimension := 1
				if test.dependency {
					wantOrder = []int{0, 1, 2}
					antiDimension = 0
				}
				if !slices.Equal(choice.order, wantOrder) || len(program.Dimensions) != 2 ||
					!program.Dimensions[antiDimension].Anti || program.Dimensions[1-antiDimension].Anti ||
					len(program.Aggregate.Filters) != 0 {
					t.Fatalf("join order = %v, want %v, program: %+v", choice.order, wantOrder, program)
				}
			}
		})
	}
}

func TestArrowSixWayPlanKeepsCountryMatchAndFactProbe(t *testing.T) {
	const query = `WITH
		c(custkey,nationkey) AS (VALUES (1,7)),
		o(orderkey,custkey,orderdate) AS (VALUES (10,1,DATE '1994-01-01')),
		f(orderkey,suppkey,price,discount) AS (VALUES (10,10,CAST(50 AS DECIMAL(10,2)),CAST(0.1 AS DECIMAL(10,2)))),
		s(suppkey,nationkey) AS (VALUES (10,7)),
		n(nationkey,regionkey,name) AS (VALUES (7,1,'East')),
		r(regionkey,name) AS (VALUES (1,'ASIA'))
		SELECT n.name, SUM(f.price * (1 - f.discount)) AS revenue FROM c,o,f,s,n,r
		WHERE c.custkey=o.custkey AND f.orderkey=o.orderkey AND f.suppkey=s.suppkey
		AND c.nationkey=s.nationkey AND s.nationkey=n.nationkey AND n.regionkey=r.regionkey
		AND r.name='ASIA' AND o.orderdate>=CAST('1994-01-01' AS DATE)
		AND o.orderdate<CAST('1995-01-01' AS DATE) GROUP BY n.name ORDER BY revenue DESC`
	e, plan := deferredTestPlan(t, query)
	rowsByTable := map[string]int64{"c": 15_000, "o": 150_000, "f": 600_572, "s": 1_000, "n": 25, "r": 5}
	for _, item := range plan.meta.join.items {
		rows := rowsByTable[item.alias]
		item.base.SnapshotRows = &rows
		projected := &arrowSegmentProjection{Data: snapshotDataID(item.base.prefix()),
			Scales: map[string]int32{}, Strings: map[string]bool{}, Stats: map[string]arrowProjectionColumnStats{}}
		for remaining := rows; remaining > 0; remaining -= arrowManagedSegmentRows {
			pageRows := int(min(remaining, arrowManagedSegmentRows))
			projected.Pages = append(projected.Pages, arrowSegmentBounds{Rows: pageRows, IPCBytes: 16 * pageRows})
		}
		for _, col := range item.base.Columns {
			if col.Type.Kind == KindString {
				projected.Strings[col.field()] = true
			} else {
				projected.Scales[col.field()] = int32(col.Type.Scale)
			}
			if col.Name == "nationkey" && (item.alias == "c" || item.alias == "s") {
				projected.Stats[col.field()] = arrowProjectionColumnStats{Distinct: 25, MaxFrequency: int(rows) / 25}
			}
		}
		item.base.SnapshotArrow = projected
	}
	env := e.newEnv(context.Background(), plan.meta.types(), nil)
	_, program, choice, ok := bindArrowMultiJoin(plan, wherePlan{residual: plan.sel.Where}, plan.aggregateCalls(), env, true)
	if !ok || len(program.Dimensions) != 5 || plan.meta.join.items[choice.order[0]].alias != "f" {
		t.Fatalf("expected five build relations and a fact probe, got order %+v and program %+v", choice.order, program)
	}
	if len(program.TextFilters) != 1 || len(program.Aggregate.Filters) != 2 {
		t.Fatalf("expected text region and two order-date bounds, got %+v", program)
	}
	for _, dimension := range program.Dimensions {
		if len(dimension.Keys) == 2 {
			for _, pair := range dimension.Keys {
				if program.Fields[pair[0]].Name == "nationkey" && program.Fields[pair[1]].Name == "nationkey" {
					return
				}
			}
		}
	}
	t.Fatal("customer/supplier nation equality was not part of the composite lookup")
}

func projectedJoinMetrics(t *testing.T, h *sqlHarness, sql string) map[string]int64 {
	t.Helper()
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	if err := stmt.SetSqlQuery(h.ctx, sql); err != nil {
		t.Fatal(err)
	}
	reader, _, err := stmt.ExecuteQuery(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for reader.Next() {
	}
	err = reader.Err()
	reader.Release()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
	if err != nil {
		t.Fatal(err)
	}
	var metrics map[string]int64
	if err := json.Unmarshal([]byte(raw), &metrics); err != nil {
		t.Fatal(err)
	}
	return metrics
}

func TestArrowReusesGroupedJoinMembership(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a Redis Software fixture with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_reuse_grouped_fact:k,measure")
	for _, table := range []string{"it_reuse_grouped_fact", "it_reuse_grouped_order", "it_reuse_grouped_customer"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_reuse_grouped_fact AS SELECT k,CAST(v AS DECIMAL(12,2)) AS measure
		FROM (VALUES (1,9),(1,16),(2,1),(2,NULL),(3,NULL),(NULL,40)) pairs(k,v)`)
	h.exec(`CREATE TABLE it_reuse_grouped_order AS SELECT * FROM (VALUES (1,9),(1,9),(2,9),(NULL,9)) orders(ok,ck)`)
	h.exec(`CREATE TABLE it_reuse_grouped_customer AS SELECT * FROM (VALUES (9,'a'),(2,'b')) c(ck,name)`)
	const query = `SELECT c.name,o.ok,SUM(f.measure)
		FROM it_reuse_grouped_customer c,it_reuse_grouped_order o,it_reuse_grouped_fact f
		WHERE o.ok IN (SELECT k FROM it_reuse_grouped_fact GROUP BY k HAVING SUM(measure)>10)
		  AND c.ck=o.ck AND o.ok=f.k
		GROUP BY c.name,o.ok ORDER BY o.ok`
	t.Setenv("REDIS_ARROW_REUSE_GROUPED_JOIN", "0")
	h.expectRows(query, "a|1|50.00")
	t.Setenv("REDIS_ARROW_REUSE_GROUPED_JOIN", "1")
	h.expectRows(query, "a|1|50.00")
	if metrics := projectedJoinMetrics(t, h, query); metrics["reused_grouped_join"] != 1 {
		t.Fatalf("expected the grouped membership to supply the fact rows: %v", metrics)
	}
}

func TestArrowPreaggregatesFilteredLeftJoinCounts(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a Redis Software fixture with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	for _, table := range []string{"it_left_count_customers", "it_left_count_orders"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_left_count_customers AS SELECT * FROM (VALUES (1),(1),(2),(NULL)) c(k)`)
	h.exec(`CREATE TABLE it_left_count_orders AS SELECT * FROM (VALUES
		(1,1,'ok'),(1,2,'special extra requests'),(1,NULL,'ok'),(NULL,4,'ok'),(1,5,NULL)) o(k,n,comment)`)
	const query = `SELECT n,COUNT(*) FROM (
		SELECT c.k,COUNT(o.n) FROM it_left_count_customers c
		LEFT JOIN it_left_count_orders o ON c.k=o.k AND o.comment NOT LIKE '%special%requests%'
		GROUP BY c.k) counts(k,n) GROUP BY n ORDER BY n`
	t.Setenv("REDIS_ARROW_SEGMENT_PREAGGREGATE", "0")
	h.expectRows(query, "0|2", "2|1")
	t.Setenv("REDIS_ARROW_SEGMENT_PREAGGREGATE", "1")
	h.expectRows(query, "0|2", "2|1")
	if metrics := projectedJoinMetrics(t, h, query); metrics["preaggregated_left_join"] != 1 {
		t.Fatalf("expected one preaggregated left join: %v", metrics)
	}
}

func TestColumnarJoinProbeKeepsDuplicateAndNullSelections(t *testing.T) {
	dimension := newStarDimRows()
	for _, value := range []int64{7, 9} {
		dimension.add(map[string]Value{"dim_key": intValue(typeInt64, 1), "dim_value": intValue(typeInt64, value)}, []string{"dim_key"}, nil)
	}
	page := &colStore{}
	for _, row := range []map[string]Value{
		{"fact_key": intValue(typeInt64, 1)},
		{"fact_key": intValue(typeInt64, 2)},
		{"fact_key": nullValue(typeInt64)},
	} {
		page.add(row, nil)
	}
	shape := &starShape{dims: []starDimension{{factCols: []string{"fact_key"}, rows: dimension, outer: true}}}
	selection := make([]int32, 1)
	var got [][2]int32
	err := probeArrowJoinColumns(context.Background(), shape, page, selection, func(_ *colStore, row int) error {
		got = append(got, [2]int32{int32(row), selection[0]})
		return nil
	}, func() bool { return false })
	if want := [][2]int32{{0, 0}, {0, 1}, {1, outerMiss}, {2, outerMiss}}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("selections = %v, want %v, err %v", got, want, err)
	}
}

func TestArrowMultiJoinStringSetAndAdjacentIntegerBounds(t *testing.T) {
	const query = `WITH
		f(k,measure) AS (VALUES (1,10)),
		p(k,brand,category) AS (VALUES (1,'MFGR#1','retail')),
		d(k,yr) AS (VALUES (1,1997))
		SELECT d.yr,p.category,SUM(f.measure) FROM f,p,d
		WHERE f.k=p.k AND f.k=d.k AND %s GROUP BY d.yr,p.category`
	for _, tc := range []struct {
		name, condition string
		v2, want        bool
	}{
		{"Q4.1 disjunction", "(p.brand='MFGR#1' OR 'MFGR#2'=p.brand)", true, true},
		{"Q4.2 adjacent years", "p.brand IN ('MFGR#1','MFGR#2') AND (d.yr=1998 OR d.yr=1997)", true, true},
		{"Q23 contiguous years", "p.brand IN ('MFGR#1','MFGR#2') AND d.yr IN (2000,2000+1,2000+2,2000+3)", true, true},
		{"legacy module", "p.brand IN ('MFGR#1','MFGR#2')", false, false},
		{"mixed fields", "(p.brand='MFGR#1' OR p.category='MFGR#2')", true, false},
		{"null constant", "p.brand IN ('MFGR#1',NULL)", true, false},
		{"gaps in year list", "p.brand IN ('MFGR#1','MFGR#2') AND (d.yr=1997 OR d.yr=2000)", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := deferredTestPlan(t, fmt.Sprintf(query, tc.condition))
			for _, item := range p.meta.join.items {
				rows := int64(1)
				item.base.SnapshotRows = &rows
				projection := &arrowSegmentProjection{
					Data:   snapshotDataID(item.base.prefix()),
					Pages:  []arrowSegmentBounds{{Rows: 1}},
					Scales: map[string]int32{}, Strings: map[string]bool{},
				}
				for _, col := range item.base.Columns {
					if col.Type.Kind == KindString {
						projection.Strings[col.field()] = true
					} else {
						projection.Scales[col.field()] = 0
					}
				}
				item.base.SnapshotArrow = projection
			}
			env := e.newEnv(context.Background(), p.meta.types(), nil)
			_, program, _, ok := bindArrowMultiJoin(p, wherePlan{residual: p.sel.Where}, p.aggregateCalls(), env, tc.v2)
			if ok != tc.want {
				t.Fatalf("binder admitted = %t, want %t", ok, tc.want)
			}
			if !ok {
				return
			}
			filter := program.TextFilters[0]
			if len(program.TextFilters) != 1 || filter.Op != "in" || filter.Value != nil ||
				!slices.Equal(filter.Values, []string{"MFGR#1", "MFGR#2"}) ||
				program.Fields[filter.Field].Name != "brand" {
				t.Fatalf("unexpected membership filter: %+v", program.TextFilters)
			}
			if tc.name == "Q4.2 adjacent years" {
				if len(program.Aggregate.Filters) != 2 ||
					program.Aggregate.Filters[0].Op != "ge" || program.Aggregate.Filters[0].Value != "1997" ||
					program.Aggregate.Filters[1].Op != "le" || program.Aggregate.Filters[1].Value != "1998" {
					t.Fatalf("unexpected year bounds: %+v", program.Aggregate.Filters)
				}
			}
			if tc.name == "Q23 contiguous years" &&
				(len(program.Aggregate.Filters) != 2 ||
					program.Aggregate.Filters[0].Op != "ge" || program.Aggregate.Filters[0].Value != "2000" ||
					program.Aggregate.Filters[1].Op != "le" || program.Aggregate.Filters[1].Value != "2003") {
				t.Fatalf("expected the complete contiguous year range: %+v", program.Aggregate.Filters)
			}
		})
	}
}
