// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
	"testing"
)

func TestArrowSetCostExactAlternatives(t *testing.T) {
	column := columnMeta{Name: "city", Type: typeString}
	view := &tableMeta{Columns: []columnMeta{column, {Name: "other", Type: typeString}}, SnapshotArrow: &arrowSegmentProjection{Stats: map[string]arrowProjectionColumnStats{
		"city": {Distinct: 3, Nulls: 10, Common: []arrowProjectionFrequency{{Value: "hot", Rows: 70}, {Value: "cold", Rows: 15}, {Value: "rare", Rows: 5}}},
	}}}
	eq := func(name, value string) Expr {
		return &Binary{Op: "=", L: &ColumnRef{Name: name}, R: &Literal{V: stringValue(value)}}
	}
	or := func(a, b Expr) Expr { return &Binary{Op: "OR", L: a, R: b} }
	for _, tc := range []struct {
		name  string
		expr  Expr
		want  float64
		known bool
	}{
		{"skew", or(eq("city", "cold"), eq("city", "rare")), .2, true},
		{"duplicates", or(eq("city", "hot"), eq("city", "hot")), .7, true},
		{"absent", or(eq("city", "missing"), eq("city", "rare")), .05, true},
		{"null", or(eq("city", "rare"), &Binary{Op: "=", L: &ColumnRef{Name: "city"}, R: &Literal{V: nullValue(typeString)}}), .05, true},
		{"different columns", or(eq("city", "hot"), eq("other", "hot")), 0, false},
		{"scalar", eq("city", "hot"), 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, got, known := projectionSetSelectivity(view, tc.expr, 100)
			if got != tc.want || known != tc.known {
				t.Fatalf("got %g,%t want %g,%t", got, known, tc.want, tc.known)
			}
		})
	}
	stats := view.SnapshotArrow.Stats["city"]
	stats.Distinct = 4
	view.SnapshotArrow.Stats["city"] = stats
	if _, _, known := projectionSetSelectivity(view, or(eq("city", "missing"), eq("city", "rare")), 100); known {
		t.Fatal("unknown tail frequency must retain old estimate")
	}
	oversized := eq("city", "hot")
	for i := 0; i < arrowMultiJoinTextSetLimit; i++ {
		oversized = or(oversized, eq("city", "hot"))
	}
	if _, _, known := projectionSetSelectivity(view, oversized, 100); known {
		t.Fatal("accepted oversized tree")
	}
}

func TestArrowSetCostChangesJoinOrder(t *testing.T) {
	t.Setenv("REDIS_ARROW_PLAN_COST", "1")
	e, plan := deferredTestPlan(t, `WITH f(ka,kb,amount) AS (VALUES(1,1,1)),a(id,city) AS (VALUES(1,'rare')),b(id,flag) AS (VALUES(1,1)) SELECT COUNT(*),SUM(f.amount) FROM f,a,b WHERE f.ka=a.id AND f.kb=b.id AND a.city IN ('rare','cold','rare') AND b.flag=1`)
	for i, item := range plan.meta.join.items {
		physical := int64(100)
		if i == 0 {
			physical = arrowTableJoinBuildRows + 1
		}
		item.base.SnapshotRows = &physical
		p := &arrowSegmentProjection{Data: snapshotDataID(item.base.prefix()), Scales: map[string]int32{}, Strings: map[string]bool{}, Stats: map[string]arrowProjectionColumnStats{}}
		for _, col := range item.base.Columns {
			if col.Type.Kind == KindString {
				p.Strings[col.field()] = true
			} else {
				p.Scales[col.field()] = 0
			}
		}
		p.Pages = []arrowSegmentBounds{{Rows: int(physical), IPCBytes: int(physical) * 32}}
		item.base.SnapshotArrow = p
	}
	plan.meta.join.items[1].base.SnapshotArrow.Stats["city"] = arrowProjectionColumnStats{Distinct: 3, Common: []arrowProjectionFrequency{{Value: "hot", Rows: 98}, {Value: "rare", Rows: 1}, {Value: "cold", Rows: 1}}}
	plan.meta.join.items[2].base.SnapshotArrow.Stats["flag"] = arrowProjectionColumnStats{Distinct: 2, Common: []arrowProjectionFrequency{{Value: "1", Rows: 30}, {Value: "0", Rows: 70}}}
	env := e.newEnv(context.Background(), plan.meta.types(), nil)
	for _, tc := range []struct {
		setting string
		want    []int
	}{{"0", []int{0, 2, 1}}, {"1", []int{0, 1, 2}}} {
		t.Setenv(arrowSetCostStatsOption, tc.setting)
		_, _, choice, ok := bindArrowMultiJoin(plan, wherePlan{residual: plan.sel.Where}, plan.aggregateCalls(), env, true)
		if !ok || !slices.Equal(choice.order, tc.want) {
			t.Fatalf("setting %s got %+v bound %t want %v", tc.setting, choice, ok, tc.want)
		}
	}
}

func TestArrowSetCostDoesNotBecomeScalarPairEquality(t *testing.T) {
	t.Setenv(arrowSetPairCostStatsOption, "0")
	t.Setenv(arrowSetCostStatsOption, "1")
	view := &tableMeta{Columns: []columnMeta{{Name: "city", Type: typeString}, {Name: "flag", Type: typeInt64}}, SnapshotArrow: &arrowSegmentProjection{Stats: map[string]arrowProjectionColumnStats{
		"city": {Distinct: 3, Common: []arrowProjectionFrequency{{Value: "hot", Rows: 80}, {Value: "rare", Rows: 10}, {Value: "cold", Rows: 10}}},
		"flag": {Distinct: 2, Common: []arrowProjectionFrequency{{Value: "1", Rows: 50}, {Value: "0", Rows: 50}}},
	}, PairStats: []arrowProjectionPairStats{{Fields: [2]string{"city", "flag"}, Distinct: 4, Frequencies: []arrowProjectionPairFrequency{
		{Common: [2]int{0, 0}, Rows: 50}, {Common: [2]int{0, 1}, Rows: 30}, {Common: [2]int{1, 1}, Rows: 10}, {Common: [2]int{2, 1}, Rows: 10},
	}}}}}
	eq := func(name string, value Value) Expr {
		return &Binary{Op: "=", L: &ColumnRef{Name: name}, R: &Literal{V: value}}
	}
	set := &Binary{Op: "OR", L: eq("city", stringValue("rare")), R: eq("city", stringValue("cold"))}
	flag := eq("flag", intValue(typeInt64, 1))
	for _, filters := range [][]Expr{{set, flag}, {flag, set}} {
		if got, pairs := multiJoinSelectivity(view, filters, 100, 100, true); got != .1 || pairs != 0 {
			t.Fatalf("set incorrectly replaced by scalar pair: %g, %d pairs", got, pairs)
		}
	}
	// Repeated predicates on one field must not multiply the same distribution.
	if got, pairs := multiJoinSelectivity(view, []Expr{set, set}, 100, 100, true); got != .2 || pairs != 0 {
		t.Fatalf("set double-counted: %g, %d pairs", got, pairs)
	}
}
