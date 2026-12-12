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
		})
	}
}
