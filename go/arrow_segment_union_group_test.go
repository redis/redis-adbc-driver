// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestArrowSegmentUnionGroupedBinding(t *testing.T) {
	e, p := deferredTestPlan(t, `WITH
 dates(d,w,day) AS (VALUES (1,7,'Sunday'),(2,7,'Monday')),
 a(web_key,web_price) AS (VALUES (1,CAST(10.05 AS DECIMAL(7,2)))),
 b(catalog_key,catalog_price) AS (VALUES (2,CAST(4.10 AS DECIMAL(7,2)))),
 combined AS (SELECT sold,price FROM (
   SELECT web_key AS sold,web_price AS price FROM a
   UNION ALL
   SELECT catalog_key AS sold,catalog_price AS price FROM b
 ) branches)
 SELECT d.w,
 SUM(CASE WHEN d.day='Sunday' THEN u.price ELSE NULL END),
 SUM(CASE WHEN d.day='Monday' THEN u.price ELSE NULL END)
 FROM combined u, dates d WHERE u.sold=d.d GROUP BY d.w`)
	if p.meta.join == nil || p.meta.join.items[0].base.view == nil || !p.meta.join.items[0].base.view.unionDemand {
		t.Fatal("fixture lost its shared CTE's deferred UNION")
	}
	e.store = &store{snapshots: true}
	ctx := context.WithValue(context.Background(), snapshotContextKey{}, &snapshotScope{store: e.store, pin: &snapshotPin{}})
	managed := func(meta *tableMeta, scales map[string]int32) {
		const id = "0123456789abcdef0123456789abcdef"
		rows := int64(2)
		meta.Schema, meta.isMem = defaultSchema, false
		meta.SnapshotRows, meta.SnapshotAccessID = &rows, id
		meta.KeyPrefix, meta.IndexName = snapshotRows(id), snapshotIndexPrefix(id)
		if scales != nil {
			meta.SnapshotArrow = &arrowSegmentProjection{Data: id, Scales: scales}
		}
	}
	fact, dim := p.meta.join.items[0], p.meta.join.items[1]
	managed(dim.base, nil)
	union := fact.base.view.plan.meta.view.plan.setop
	managed(union.left.meta, map[string]int32{"web_key": 0, "web_price": 2})
	managed(union.right.meta, map[string]int32{"catalog_key": 0, "catalog_price": 2})
	wp, err := e.planWhere(ctx, p.sel.Where, p.meta, nil)
	if err != nil {
		t.Fatal(err)
	}
	aggs := p.aggregateCalls()
	shape, ok := e.segmentUnionGroupShape(ctx, p, wp, aggs)
	if !ok || len(shape.leaves) != 2 {
		t.Fatalf("weekly aggregation refused: %+v", shape)
	}
	for i, want := range []string{"web_key", "catalog_key"} {
		leaf := shape.leaves[i]
		if leaf.key.Name != want {
			t.Fatalf("branch %d groups by %q, want %q", i, leaf.key.Name, want)
		}
		env := e.newEnv(ctx, leaf.plan.meta.types(), nil)
		if _, ok := bindManagedSegmentFixed(leaf.plan, wherePlan{query: "*"}, []*Func{leaf.sum}, env); !ok {
			t.Fatalf("module refused branch %d", i)
		}
	}
	delete(union.right.meta.SnapshotArrow.Scales, "catalog_price")
	if _, ok := e.segmentUnionGroupShape(ctx, p, wp, aggs); ok {
		t.Fatal("admitted an unprojected branch")
	}
}

func TestArrowSegmentUnionGroupedResults(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 with REDIS_URI for an Arrow segment module database")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_union_web:k,k2,v;public.it_union_catalog:k,k2,v")
	for _, table := range []string{"it_union_web", "it_union_catalog", "it_union_dates"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_union_web AS SELECT CAST(d AS BIGINT) AS k, 0 AS k2, CAST(p AS DECIMAL(7,2)) AS v
		FROM (VALUES (1,10.05),(1,0.10),(2,NULL),(3,NULL),(4,1.00),(NULL,99.00)) w(d,p)`)
	h.exec(`CREATE TABLE it_union_catalog AS SELECT CAST(d AS BIGINT) AS k, 0 AS k2, CAST(p AS DECIMAL(7,2)) AS v
		FROM (VALUES (1,4.10),(2,2.20),(5,999.00),(NULL,999.00)) c(d,p)`)
	h.exec(`CREATE TABLE it_union_dates AS SELECT CAST(d AS BIGINT) AS k,week,day
		FROM (VALUES (1,7,'Sunday'),(1,7,'Sunday'),(2,7,'Monday'),(3,8,'Tuesday'),(4,NULL,'Sunday'),(NULL,9,'Sunday')) d(d,week,day)`)
	const query = `WITH
		sales AS (SELECT sold,price FROM (
			SELECT k AS sold,v AS price FROM it_union_web
			UNION ALL
			SELECT k,v FROM it_union_catalog
		) branches),
		weekly AS (
			SELECT d.week,
				SUM(CASE WHEN d.day='Sunday' THEN s.price ELSE NULL END) AS sun,
				SUM(CASE WHEN d.day='Monday' THEN s.price ELSE NULL END) AS mon
			FROM sales s,it_union_dates d WHERE s.sold=d.k GROUP BY d.week
		)
		SELECT w.*,m.n FROM weekly w CROSS JOIN (SELECT COUNT(*) AS n FROM weekly) m
		ORDER BY w.week NULLS LAST`
	want := []string{"7|28.50|2.20|3", "8|NULL|NULL|3", "NULL|1.00|NULL|3"}
	t.Setenv("REDIS_ARROW_SEGMENT_UNION_GROUPS", "0")
	h.expectRows(query, want...)
	t.Setenv("REDIS_ARROW_SEGMENT_UNION_GROUPS", "1")
	t.Setenv(segmentUnionTypedSumOption, "0")
	h.expectRows(query, want...)

	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	if err := stmt.SetSqlQuery(h.ctx, query); err != nil {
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
	if err := json.Unmarshal([]byte(raw), &metrics); err != nil ||
		metrics["managed_cte_grouped_branches"] != 2 || metrics["managed_segment_pages"] != 2 ||
		metrics["managed_cte_typed_sum_branches"] != 0 {
		t.Fatalf("expected one grouped reduction per branch for shared CTE: %s (%v)", raw, err)
	}
	t.Setenv(segmentUnionTypedSumOption, "1")
	h.expectRows(query, want...)
	typed := projectedJoinMetrics(t, h, query)
	if typed["managed_cte_grouped_branches"] != 2 || typed["managed_cte_typed_sum_branches"] != 2 ||
		typed["managed_cte_typed_sum_groups"] != 9 || typed["managed_segment_pages"] != metrics["managed_segment_pages"] ||
		typed["wire_batches"] != metrics["wire_batches"] {
		t.Fatalf("expected same two native branches, now merged as typed groups: %v", typed)
	}
}
