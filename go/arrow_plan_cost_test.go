// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
	"strconv"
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

func TestArrowProjectionEqualityUsesSkewAndBoundsCommonValues(t *testing.T) {
	column := columnMeta{Name: "region", Type: typeString}
	buffer := arrowProjectionBuffer{
		projection: &arrowSegmentProjection{},
		columns:    []arrowProjectionColumn{{meta: column, stringIDs: map[string]int{}}},
		pageRows:   arrowManagedSegmentRows,
	}
	rows := make([][]Value, 0, 100)
	for range 72 {
		rows = append(rows, []Value{stringValue("hot")})
	}
	for i := range 18 {
		rows = append(rows, []Value{stringValue(strconv.Itoa(100 + i))})
	}
	for range 10 {
		rows = append(rows, []Value{nullValue(typeString)})
	}
	buffer.capture(rows)
	if err := buffer.collectCostStats(context.Background()); err != nil {
		t.Fatal(err)
	}
	stats := buffer.projection.Stats[column.field()]
	if stats.Distinct != 19 || stats.Nulls != 10 || len(stats.Common) != maxProjectionCommonValues {
		t.Fatalf("unexpected projected distribution: %+v", stats)
	}
	if want := []arrowProjectionFrequency{{Value: "hot", Rows: 72}, {Value: "100", Rows: 1}}; !slices.Equal(stats.Common[:2], want) {
		t.Fatalf("common values %v, want prefix %v", stats.Common, want)
	}
	for _, tc := range []struct {
		value Value
		want  float64
		known bool
	}{
		{stringValue("hot"), 72, true},
		{stringValue("115"), 1, true}, // Estimated from the tail.
		{nullValue(typeString), 0, false},
		{intValue(typeInt64, 9), 0, false},
	} {
		got, known := projectionEqualityRows(column, &Literal{V: tc.value}, stats, int64(len(rows)))
		if got != tc.want || known != tc.known {
			t.Errorf("estimate for %v = %v, %t, want %v, %t", tc.value, got, known, tc.want, tc.known)
		}
	}
	view := &tableMeta{Columns: []columnMeta{column}, SnapshotArrow: buffer.projection}
	filter := &Binary{Op: "=", L: &ColumnRef{Name: "region"}, R: &Literal{V: stringValue("hot")}}
	if got := multiJoinSelectivity(view, []Expr{filter}, 100, 100); got != 0.72 {
		t.Errorf("join selectivity for hot = %v, want 0.72", got)
	}
}

func TestArrowProjectionEqualityAcceptsExactMissAndOlderStatistics(t *testing.T) {
	stats := arrowProjectionColumnStats{
		Distinct: 2, Nulls: 4,
		Common: []arrowProjectionFrequency{{Value: "-10", Rows: 75}, {Value: "100", Rows: 21}},
	}
	for _, typ := range []ColType{typeInt64, typeDate} {
		column := columnMeta{Name: "k", Type: typ}
		for _, tc := range []struct {
			value int64
			want  float64
		}{{-10, 75}, {2, 0}} {
			got, known := projectionEqualityRows(column, &Literal{V: intValue(typ, tc.value)}, stats, 100)
			if got != tc.want || !known {
				t.Errorf("%v %d estimated as %v, %t, want %v", typ.Kind, tc.value, got, known, tc.want)
			}
		}
	}
	stats.Common = nil
	if _, known := projectionEqualityRows(columnMeta{Type: typeInt64}, &Literal{V: intValue(typeInt64, -10)}, stats, 100); known {
		t.Fatal("older projection unexpectedly supplied a common value estimate")
	}
}

func TestArrowMultiJoinKeepsUnfilteredFactAsProbe(t *testing.T) {
	t.Setenv("REDIS_ARROW_PLAN_COST", "1")
	e, plan := deferredTestPlan(t, `WITH
		d(day,year,month) AS (VALUES (1,2000,11)),
		f(day,item,price) AS (VALUES (1,1,1)),
		i(item,manager,category) AS (VALUES (1,1,'other'))
		SELECT d.year,i.category,SUM(f.price) FROM d,f,i
		WHERE d.day=f.day AND f.item=i.item AND d.year=2000 AND d.month=11 AND i.manager=1
		GROUP BY d.year,i.category`)
	rows := [...]int64{73049, 288464, 1800}
	width := [...]int{24, 24, 20}
	stats := [...]map[string]arrowProjectionColumnStats{
		{"year": {Distinct: 201, MaxFrequency: 366, Common: []arrowProjectionFrequency{{Value: "2000", Rows: 366}}},
			"month": {Distinct: 12, MaxFrequency: 6200, Common: []arrowProjectionFrequency{{Value: "11", Rows: 6000}}}},
		{},
		{"item": {Distinct: 1800}, "manager": {Distinct: 100, MaxFrequency: 35,
			Common: []arrowProjectionFrequency{{Value: "1", Rows: 23}}}},
	}
	for i, item := range plan.meta.join.items {
		item.base.SnapshotRows = &rows[i]
		projection := &arrowSegmentProjection{
			Data: snapshotDataID(item.base.prefix()), Stats: stats[i],
			Scales: map[string]int32{}, Strings: map[string]bool{},
		}
		for _, col := range item.base.Columns {
			if col.Type.Kind == KindString {
				projection.Strings[col.field()] = true
			} else {
				projection.Scales[col.field()] = 0
			}
		}
		for remaining := int(rows[i]); remaining > 0; {
			pageRows := min(remaining, arrowManagedSegmentRows)
			projection.Pages = append(projection.Pages, arrowSegmentBounds{Rows: pageRows, IPCBytes: pageRows * width[i]})
			remaining -= pageRows
		}
		item.base.SnapshotArrow = projection
	}
	env := e.newEnv(context.Background(), plan.meta.types(), nil)
	_, _, choice, ok := bindArrowMultiJoin(plan, wherePlan{residual: plan.sel.Where}, plan.aggregateCalls(), env, true)
	if !ok || !slices.Equal(choice.order, []int{1, 0, 2}) {
		t.Fatalf("expected the fact probe to prune with the date dimension first, got %+v, bound %t", choice, ok)
	}
}
