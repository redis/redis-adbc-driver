// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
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
	if got, _ := multiJoinSelectivity(view, []Expr{filter}, 100, 100, true); got != 0.72 {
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

func TestArrowProjectionPairStatsEstimateCorrelatedEqualities(t *testing.T) {
	year := columnMeta{Name: "year", Type: typeDate}
	category := columnMeta{Name: "category", Type: typeString}
	buffer := arrowProjectionBuffer{
		projection: &arrowSegmentProjection{Filter: year.field()},
		columns: []arrowProjectionColumn{
			{meta: year},
			{meta: category, index: 1, stringIDs: map[string]int{}},
		},
		pageRows: arrowManagedSegmentRows,
	}
	for i := range 100 {
		date, text := intValue(year.Type, 2000), stringValue("hot")
		switch {
		case i >= 80:
			date, text = nullValue(year.Type), nullValue(category.Type)
		case i >= 40:
			date, text = intValue(year.Type, 2001), stringValue("cold")
		}
		buffer.capture([][]Value{{date, text}})
	}
	if err := buffer.collectCostStats(context.Background()); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(buffer.projection)
	if err != nil {
		t.Fatal(err)
	}
	var projection arrowSegmentProjection
	if err := json.Unmarshal(raw, &projection); err != nil {
		t.Fatal(err)
	}
	if len(projection.PairStats) != 1 || projectionPairDistinct(&projection, [2]string{"category", "year"}) != 2 {
		t.Fatalf("projection lost correlated distinct pairs: %+v", projection.PairStats)
	}

	view := &tableMeta{Columns: []columnMeta{year, category}, SnapshotArrow: &projection}
	filter := &Binary{Op: "=", L: &ColumnRef{Name: "year"}, R: &Literal{V: intValue(year.Type, 2000)}}
	for _, tc := range []struct {
		desc     string
		category string
		pages    float64
		pair     bool
		want     float64
		matched  int
	}{
		{"joint hit", "hot", 100, true, .4, 1},
		{"joint miss", "cold", 100, true, 0, 1},
		{"cost toggle", "hot", 100, false, .4 * .4, 0},
		{"page bounds account for the date column", "cold", 50, true, .5 * .4, 0},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			other := &Binary{Op: "=", L: &Literal{V: stringValue(tc.category)}, R: &ColumnRef{Name: "category"}}
			got, pairs := multiJoinSelectivity(view, []Expr{other, filter}, 100, tc.pages, tc.pair)
			if delta := got - tc.want; delta < -1e-12 || delta > 1e-12 || pairs != tc.matched {
				t.Fatalf("selectivity = %g (%d pairs), want %g (%d)", got, pairs, tc.want, tc.matched)
			}
		})
	}
	projection.PairStats = nil
	if got, pairs := multiJoinSelectivity(view, []Expr{filter}, 100, 100, true); got != .4 || pairs != 0 {
		t.Fatalf("single-column fallback = %g (%d pairs), want 0.4 (0)", got, pairs)
	}
}

func TestArrowProjectionPairStatsAvoidAdditionalSourceValues(t *testing.T) {
	buffer := arrowProjectionBuffer{
		projection: &arrowSegmentProjection{},
		columns: []arrowProjectionColumn{
			{meta: columnMeta{Name: "a", Type: typeInt64}},
			{meta: columnMeta{Name: "b", Type: typeString}, index: 1, stringIDs: map[string]int{}},
		},
		pageRows: arrowManagedSegmentRows,
	}
	const tail = "unpublished"
	for i := range maxProjectionCommonValues {
		buffer.capture([][]Value{{intValue(typeInt64, int64(i)), stringValue(strconv.Itoa(i))}})
	}
	buffer.capture([][]Value{{intValue(typeInt64, 99), stringValue(tail)}})
	if err := buffer.collectCostStats(context.Background()); err != nil {
		t.Fatal(err)
	}
	projection := buffer.projection
	pair := projection.PairStats[0]
	if pair.Distinct != maxProjectionCommonValues+1 || len(pair.Frequencies) != maxProjectionCommonValues {
		t.Fatalf("unexpected projected pair: %+v", pair)
	}
	if _, known := projectionPairEqualityRows(projection, pair, [2]string{"99", tail}, int64(buffer.rows)); known {
		t.Fatal("pair estimated an equality on a value outside the common lists")
	}
	raw, err := json.Marshal(projection)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), tail) {
		t.Fatal("metadata contains a source value outside the common lists")
	}
}

func TestArrowProjectionPairStatsAbortAboveTupleCap(t *testing.T) {
	buffer := arrowProjectionBuffer{
		projection: &arrowSegmentProjection{},
		columns: []arrowProjectionColumn{
			{meta: columnMeta{Name: "a", Type: typeInt64}},
			{meta: columnMeta{Name: "b", Type: typeInt64}, index: 1},
		},
		pageRows: arrowManagedSegmentRows,
	}
	for i := range 9 {
		for j := range 9 {
			buffer.capture([][]Value{{intValue(typeInt64, int64(i)), intValue(typeInt64, int64(j))}})
		}
	}
	if err := buffer.collectCostStats(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(buffer.projection.PairStats) != 0 || len(buffer.projection.Stats) != 2 {
		t.Fatalf("above-cap distribution = %+v", buffer.projection)
	}
}

func TestArrowMultiJoinOrdersBuildsByCorrelatedSelectivity(t *testing.T) {
	t.Setenv("REDIS_ARROW_PLAN_COST", "1")
	e, plan := deferredTestPlan(t, `WITH
		f(ka,kb,amount) AS (VALUES (1,1,1)),
		a(id,region,nation) AS (VALUES (1,'west','example')),
		b(id,flag) AS (VALUES (1,1))
		SELECT a.nation,SUM(f.amount) FROM f,a,b
		WHERE f.ka=a.id AND f.kb=b.id AND a.region='west' AND a.nation='example' AND b.flag=1
		GROUP BY a.nation`)
	projections := make([]*arrowSegmentProjection, 3)
	for i, item := range plan.meta.join.items {
		physical := int64(100)
		if i == 0 {
			physical = arrowTableJoinBuildRows + 1
		}
		item.base.SnapshotRows = &physical
		projection := &arrowSegmentProjection{
			Data: snapshotDataID(item.base.prefix()), Scales: map[string]int32{}, Strings: map[string]bool{},
		}
		for _, col := range item.base.Columns {
			if col.Type.Kind == KindString {
				projection.Strings[col.field()] = true
			} else {
				projection.Scales[col.field()] = 0
			}
		}
		projection.Pages = []arrowSegmentBounds{{Rows: int(physical), IPCBytes: int(physical) * 32}}
		projections[i], item.base.SnapshotArrow = projection, projection
	}
	projections[1].Stats = map[string]arrowProjectionColumnStats{
		"region": {Distinct: 2, Common: []arrowProjectionFrequency{{Value: "west", Rows: 50}, {Value: "east", Rows: 50}}},
		"nation": {Distinct: 2, Common: []arrowProjectionFrequency{{Value: "example", Rows: 50}, {Value: "other", Rows: 50}}},
	}
	projections[1].PairStats = []arrowProjectionPairStats{{
		Fields: [2]string{"region", "nation"}, Distinct: 2,
		Frequencies: []arrowProjectionPairFrequency{
			{Common: [2]int{0, 0}, Rows: 50},
			{Common: [2]int{1, 1}, Rows: 50},
		},
	}}
	projections[2].Stats = map[string]arrowProjectionColumnStats{
		"flag": {Distinct: 2, Common: []arrowProjectionFrequency{{Value: "1", Rows: 30}, {Value: "0", Rows: 70}}},
	}
	env := e.newEnv(context.Background(), plan.meta.types(), nil)
	for _, tc := range []struct {
		switchValue string
		wantOrder   []int
		pairs       int
	}{
		{"0", []int{0, 1, 2}, 0},
		{"1", []int{0, 2, 1}, 1},
	} {
		t.Setenv(arrowPairCostStatsOption, tc.switchValue)
		_, _, choice, ok := bindArrowMultiJoin(plan, wherePlan{residual: plan.sel.Where}, plan.aggregateCalls(), env, true)
		if !ok || !slices.Equal(choice.order, tc.wantOrder) || choice.equalityPairs != tc.pairs {
			t.Fatalf("pair costing %v chose %+v (bound %t), want order %v with %d pairs", tc.switchValue, choice, ok, tc.wantOrder, tc.pairs)
		}
	}
}

func TestArrowProjectionPairCostPreservesSQL(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a Redis Software fixture with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_pair_fact:k,amount;public.it_pair_geo:k,region,nation;public.it_pair_other:k,flag")
	t.Setenv("REDIS_ARROW_PLAN_COST", "1")
	for _, table := range []string{"it_pair_fact", "it_pair_geo", "it_pair_other"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_pair_fact AS SELECT * FROM (VALUES (1,10),(2,100),(3,40)) f(k,amount)`)
	h.exec(`CREATE TABLE it_pair_geo AS SELECT * FROM (VALUES
		(1,'west','example'),(2,'east','other'),(3,NULL,NULL)) d(k,region,nation)`)
	h.exec(`CREATE TABLE it_pair_other AS SELECT * FROM (VALUES (1,1),(2,1),(3,0)) d(k,flag)`)
	const sql = `SELECT g.nation, SUM(f.amount) FROM it_pair_fact f JOIN it_pair_geo g ON g.k=f.k
		JOIN it_pair_other d ON d.k=f.k WHERE g.region='west' AND g.nation='example' AND d.flag=1 GROUP BY g.nation`
	for _, tc := range []struct {
		setting string
		pairs   float64
	}{
		{"0", 0},
		{"1", 1},
	} {
		t.Setenv(arrowPairCostStatsOption, tc.setting)
		dir := t.TempDir()
		if err := h.conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, dir); err != nil {
			t.Fatal(err)
		}
		h.expectRows(sql, "example|10")
		files := diagnosticsFiles(t, dir)
		if len(files) != 1 {
			t.Fatalf("want one execution diagnostics file, got %d", len(files))
		}
		plan, _ := readDiagnostics(t, files[0])["plan"].(map[string]any)
		if plan["kind"] != "managed_arrow_multiway_join" || plan["correlated_equality_pairs"] != tc.pairs {
			t.Fatalf("pair costing %s did not report %.0f applied pair estimates: %v", tc.setting, tc.pairs, plan)
		}
	}
}
