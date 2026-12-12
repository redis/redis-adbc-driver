// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"testing"
)

func TestArrowCostUsesFrequencyAndPages(t *testing.T) {
	t.Setenv("REDIS_ARROW_PLAN_COST", "1")
	total := int64(arrowIndexMinSegmentRows)
	meta := &tableMeta{
		Columns:      []columnMeta{{Name: "k", Type: typeInt64, Indexed: true}, {Name: "d", Type: typeInt64, Indexed: true}},
		SnapshotRows: &total,
		SnapshotArrow: &arrowSegmentProjection{
			Filter: "d",
			Pages:  make([]arrowSegmentBounds, arrowIndexMinSegmentRows/arrowManagedSegmentRows),
			Stats:  map[string]arrowProjectionColumnStats{"k": {Distinct: 1024, MaxFrequency: 26}},
		},
	}
	for i := range meta.SnapshotArrow.Pages {
		meta.SnapshotArrow.Pages[i] = arrowSegmentBounds{Rows: arrowManagedSegmentRows, Min: int64(i * 10), Max: int64(i*10 + 9), HasFilter: true}
	}
	wp := wherePlan{query: "@k:[3 3]"}
	bound := arrowFixedBinding{fields: []string{"k", "d"}, spec: arrowFixedPlan{
		Filters: []arrowFixedFilter{{Field: 0, Op: "eq", Value: "3"}},
	}}
	if !arrowFixedIndexPreferred(meta, wp, bound) {
		t.Fatal("selective index should beat a large segment scan")
	}
	meta.SnapshotArrow.Stats["k"] = arrowProjectionColumnStats{Distinct: 1024, MaxFrequency: 4000}
	if arrowFixedIndexPreferred(meta, wp, bound) {
		t.Fatal("a skewed indexed predicate should keep the segment route")
	}
	meta.SnapshotArrow.Stats["k"] = arrowProjectionColumnStats{Distinct: 1024, MaxFrequency: 26}
	bound.spec.Filters = append(bound.spec.Filters, arrowFixedFilter{Field: 1, Op: "eq", Value: "61"})
	if arrowFixedIndexPreferred(meta, wp, bound) {
		t.Fatal("a segment range that retains only one page should keep the segment route")
	}
	bound.spec.Filters[1].Value = "10000"
	if arrowFixedIndexPreferred(meta, wp, bound) {
		t.Fatal("a segment range that prunes every page should keep the segment route")
	}
}

func TestArrowCostReorientsSelectivelyPrunedProbe(t *testing.T) {
	e, plan := deferredTestPlan(t, `WITH
		a(k,d) AS (VALUES (1,4)),
		b(k,d) AS (VALUES (1,4))
		SELECT COUNT(*) FROM a,b WHERE a.k=b.k AND a.d=100`)
	jp := plan.meta.join
	for i, item := range jp.items {
		item.base.SnapshotArrow = &arrowSegmentProjection{
			Data:   snapshotDataID(item.base.prefix()),
			Filter: "d",
			Scales: map[string]int32{"d": 0, "k": 0},
			Stats:  map[string]arrowProjectionColumnStats{"k": {Distinct: 500}},
			Pages: []arrowSegmentBounds{{
				Rows: 10000 + i*1000, IPCBytes: 800000, Min: 1, Max: 99, HasFilter: true,
			}},
		}
	}
	var conditions []Expr
	conditions = conjuncts(plan.sel.Where, conditions)
	env := e.newEnv(context.Background(), plan.meta.types(), nil)
	if got := costArrowStarPair(jp, []int64{10000, 11000}, conditions, nil, env, 1); got != 0 {
		t.Fatalf("probe should use the projection that prunes every page, got %d", got)
	}
	delete(jp.items[0].base.SnapshotArrow.Scales, "d")
	if got := costArrowStarPair(jp, []int64{10000, 11000}, conditions, map[string]bool{"a.d": true}, env, 1); got != 1 {
		t.Fatalf("unprojected predicate must keep the original orientation, got %d", got)
	}
}
