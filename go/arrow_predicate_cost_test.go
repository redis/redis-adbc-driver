// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"slices"
	"testing"
)

func predicateCostFixture() *tableMeta {
	return &tableMeta{Columns: []columnMeta{{Name: "n", Type: typeInt64}, {Name: "a", Type: typeString}, {Name: "b", Type: typeString}}, SnapshotArrow: &arrowSegmentProjection{Stats: map[string]arrowProjectionColumnStats{
		"n": {Distinct: 3, Nulls: 10, Common: []arrowProjectionFrequency{{Value: "1", Rows: 50}, {Value: "2", Rows: 30}, {Value: "3", Rows: 10}}},
		"a": {Distinct: 2, Nulls: 10, Common: []arrowProjectionFrequency{{Value: "x", Rows: 50}, {Value: "z", Rows: 40}}},
		"b": {Distinct: 2, Nulls: 10, Common: []arrowProjectionFrequency{{Value: "y", Rows: 50}, {Value: "w", Rows: 40}}},
	}, PairStats: []arrowProjectionPairStats{{Fields: [2]string{"a", "b"}, Distinct: 4, Frequencies: []arrowProjectionPairFrequency{{Common: [2]int{0, 0}, Rows: 40}, {Common: [2]int{0, 1}, Rows: 10}, {Common: [2]int{1, 0}, Rows: 10}, {Common: [2]int{1, 1}, Rows: 30}}}}}}
}

func costEq(field, value string) Expr {
	return &Binary{Op: "=", L: &ColumnRef{Name: field}, R: &Literal{V: stringValue(value)}}
}

func costOr(a, b Expr) Expr { return &Binary{Op: "OR", L: a, R: b} }

func costRange(field, op string, value int64) Expr {
	return &Binary{Op: op, L: &ColumnRef{Name: field}, R: &Literal{V: intValue(typeInt64, value)}}
}

func TestProjectionPredicateExactFactors(t *testing.T) {
	for _, name := range []string{arrowRangeCostStatsOption, arrowOrCostStatsOption, arrowSetPairCostStatsOption, arrowSetCostStatsOption} {
		t.Setenv(name, "1")
	}
	for _, tc := range []struct {
		name               string
		filters            []Expr
		want               float64
		ranges, ors, pairs int
	}{
		{"range conjunction", []Expr{costRange("n", ">=", 2), costRange("n", "<=", 3)}, .4, 1, 0, 0},
		{"range equality no double count", []Expr{costRange("n", ">=", 2), costRange("n", "=", 2)}, .3, 1, 0, 0},
		{"contradictory range", []Expr{costRange("n", ">", 3), costRange("n", "<", 2)}, 0, 1, 0, 0},
		{"cross-column union", []Expr{costOr(costEq("a", "x"), costEq("b", "y"))}, .6, 0, 1, 0},
		{"reverse-column union", []Expr{costOr(costEq("b", "y"), costEq("a", "x"))}, .6, 0, 1, 0},
		{"NULL union leaf", []Expr{costOr(costEq("a", "x"), &Binary{Op: "=", L: &ColumnRef{Name: "b"}, R: &Literal{V: nullValue(typeString)}})}, .5, 0, 1, 0},
		{"joint set scalar", []Expr{costOr(costEq("a", "x"), costEq("a", "x")), costEq("b", "y")}, .4, 0, 0, 1},
		{"two joint sets", []Expr{costOr(costEq("a", "x"), costEq("a", "missing")), costOr(costEq("b", "y"), costEq("b", "y"))}, .4, 0, 0, 1},
		{"intersect same-field sets", []Expr{costOr(costEq("a", "x"), costEq("a", "z")), costOr(costEq("a", "x"), costEq("a", "absent")), costEq("b", "y")}, .4, 0, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view := predicateCostFixture()
			fraction, _, extra := multiJoinSelectivityDetailed(view, tc.filters, 100, 100, true)
			if math.Abs(fraction-tc.want) > 1e-12 || extra.ranges != tc.ranges || extra.ors != tc.ors || extra.sets != tc.pairs {
				t.Fatalf("got %g / %+v, want %g / %d,%d,%d", fraction, extra, tc.want, tc.ranges, tc.ors, tc.pairs)
			}
		})
	}
}

func TestProjectionPredicateIncompleteAndOverlapFallback(t *testing.T) {
	rangeExpr := []Expr{costRange("n", ">", 1)}
	union := []Expr{costOr(costEq("a", "x"), costEq("b", "y"))}
	set := []Expr{costOr(costEq("a", "x"), costEq("a", "z")), costEq("b", "y")}
	for _, tc := range []struct {
		name    string
		filters []Expr
		mutate  func(*tableMeta)
	}{
		{"truncated marginal", rangeExpr, func(v *tableMeta) { s := v.SnapshotArrow.Stats["n"]; s.Distinct++; v.SnapshotArrow.Stats["n"] = s }},
		{"inconsistent marginal", rangeExpr, func(v *tableMeta) {
			s := v.SnapshotArrow.Stats["n"]
			s.Common[0].Rows--
			v.SnapshotArrow.Stats["n"] = s
		}},
		{"duplicate marginal", rangeExpr, func(v *tableMeta) {
			s := v.SnapshotArrow.Stats["n"]
			s.Common[1].Value = "1"
			v.SnapshotArrow.Stats["n"] = s
		}},
		{"missing pair", union, func(v *tableMeta) { v.SnapshotArrow.PairStats = nil }},
		{"truncated pair", union, func(v *tableMeta) { v.SnapshotArrow.PairStats[0].Distinct++ }},
		{"duplicate pair", set, func(v *tableMeta) { v.SnapshotArrow.PairStats[0].Frequencies[1].Common = [2]int{0, 0} }},
		{"overlarge joint marginal", union, func(v *tableMeta) { v.SnapshotArrow.PairStats[0].Frequencies[0].Rows = 60 }},
		{"unsupported overlap", []Expr{union[0], costEq("a", "x")}, func(*tableMeta) {}},
		{"unsupported range/set overlap", []Expr{rangeExpr[0], costOr(costRange("n", "=", 1), costRange("n", "=", 3))}, func(*tableMeta) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view := predicateCostFixture()
			tc.mutate(view)
			extra := projectionPredicateCostFactors(view, tc.filters, 100, 100, true)
			if extra.ranges+extra.ors+extra.sets != 0 || len(extra.filters) != 0 {
				t.Fatalf("unsafe/incomplete input used: %+v", extra)
			}
		})
	}
	view := predicateCostFixture()
	view.SnapshotArrow.Filter = "n"
	if got := projectionPredicateCostFactors(view, rangeExpr, 100, 50, true); got.ranges != 0 {
		t.Fatal("double-counted page pruning")
	}
}

func TestProjectionRangeExtremeAndDateBounds(t *testing.T) {
	view := predicateCostFixture()
	view.SnapshotArrow.Stats["n"] = arrowProjectionColumnStats{Distinct: 2, Common: []arrowProjectionFrequency{{Value: "-9223372036854775808", Rows: 50}, {Value: "9223372036854775807", Rows: 50}}}
	for _, tc := range []struct {
		op   string
		n    int64
		want float64
	}{{">", math.MaxInt64, 0}, {"<", math.MinInt64, 0}, {">=", math.MaxInt64, .5}, {"<=", math.MinInt64, .5}} {
		x := projectionPredicateCostFactors(view, []Expr{costRange("n", tc.op, tc.n)}, 100, 100, true)
		if x.ranges != 1 || x.fraction != tc.want {
			t.Fatalf("extreme %+v => %+v", tc, x)
		}
	}
	view.Columns[0].Type = typeDate
	filter := &Binary{Op: ">=", L: &ColumnRef{Name: "n"}, R: &Literal{V: intValue(typeDate, math.MaxInt64)}}
	if x := projectionPredicateCostFactors(view, []Expr{filter}, 100, 100, true); x.ranges != 1 || x.fraction != .5 {
		t.Fatalf("date %+v", x)
	}
}

func TestProjectionUnionLargePopulationDoesNotOverflow(t *testing.T) {
	view := predicateCostFixture()
	n := int(^uint(0) >> 1)
	view.SnapshotArrow.Stats["a"] = arrowProjectionColumnStats{Distinct: 1, Common: []arrowProjectionFrequency{{Value: "x", Rows: n}}}
	view.SnapshotArrow.Stats["b"] = arrowProjectionColumnStats{Distinct: 1, Common: []arrowProjectionFrequency{{Value: "y", Rows: n}}}
	view.SnapshotArrow.PairStats = []arrowProjectionPairStats{{Fields: [2]string{"a", "b"}, Distinct: 1, Frequencies: []arrowProjectionPairFrequency{{Common: [2]int{0, 0}, Rows: n}}}}
	x := projectionPredicateCostFactors(view, []Expr{costOr(costEq("a", "x"), costEq("b", "y"))}, int64(n), float64(n), true)
	if x.ors != 1 || x.fraction != 1 {
		t.Fatalf("large union overflow: %+v", x)
	}
}

func TestProjectionPredicateCostPlanOrders(t *testing.T) {
	t.Setenv("REDIS_ARROW_PLAN_COST", "1")
	t.Setenv(arrowPairCostStatsOption, "1")
	for _, tc := range []struct {
		name, predicate, option string
		off, on                 []int
		competitor              int
	}{
		{"range", "a.n>=2 AND a.n<=3", arrowRangeCostStatsOption, []int{0, 2, 1}, []int{0, 1, 2}, 60},
		{"union", "a.a='x' OR a.b='y'", arrowOrCostStatsOption, []int{0, 2, 1}, []int{0, 1, 2}, 70},
		{"set pair", "a.a IN ('x','x') AND a.b='y'", arrowSetPairCostStatsOption, []int{0, 1, 2}, []int{0, 2, 1}, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, plan := deferredTestPlan(t, `WITH f(ka,kb,amount) AS (VALUES(1,1,1)),a(id,n,a,b) AS (VALUES(1,1,'x','y')),b(id,flag) AS (VALUES(1,1)) SELECT COUNT(*),SUM(f.amount) FROM f,a,b WHERE f.ka=a.id AND f.kb=b.id AND (`+tc.predicate+`) AND b.flag=1`)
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
			fixture := predicateCostFixture()
			plan.meta.join.items[1].base.SnapshotArrow.Stats = fixture.SnapshotArrow.Stats
			plan.meta.join.items[1].base.SnapshotArrow.PairStats = fixture.SnapshotArrow.PairStats
			plan.meta.join.items[2].base.SnapshotArrow.Stats["flag"] = arrowProjectionColumnStats{Distinct: 2, Common: []arrowProjectionFrequency{{Value: "1", Rows: tc.competitor}, {Value: "0", Rows: 100 - tc.competitor}}}
			env := e.newEnv(context.Background(), plan.meta.types(), nil)
			for _, setting := range []string{"0", "1"} {
				t.Setenv(tc.option, setting)
				_, _, choice, ok := bindArrowMultiJoinOptionsAny(plan, wherePlan{residual: plan.sel.Where}, plan.aggregateCalls(), env, true, true, true, true)
				want := tc.off
				if setting == "1" {
					want = tc.on
				}
				if !ok || !slices.Equal(choice.order, want) {
					t.Fatalf("%s=%s choice%+v bound%t want%v", tc.option, setting, choice, ok, want)
				}
			}
		})
	}
}

func TestProjectionPredicateCostNegativePathsDoNotAllocate(t *testing.T) {
	view := predicateCostFixture()
	filters := []Expr{costEq("a", "x"), costEq("b", "y")}
	for _, noStats := range []bool{false, true} {
		if noStats {
			view.SnapshotArrow.Stats = nil
		}
		if n := testing.AllocsPerRun(100, func() {
			extra := projectionPredicateCostFactors(view, filters, 100, 100, true)
			if extra.fraction != 1 || extra.filters != nil {
				panic("negative path used")
			}
		}); n != 0 {
			t.Fatalf("noStats=%t allocated %g", noStats, n)
		}
	}
}

func TestProjectionSetPairRespectsLegacySwitches(t *testing.T) {
	t.Setenv(arrowSetPairCostStatsOption, "1")
	view := predicateCostFixture()
	filters := []Expr{costOr(costEq("a", "x"), costEq("a", "x")), costEq("b", "y")}
	for _, tc := range []struct {
		set     string
		pairs   bool
		want    float64
		applied int
	}{
		{"0", true, .5, 0}, {"1", false, .25, 0}, {"1", true, .4, 1},
	} {
		t.Setenv(arrowSetCostStatsOption, tc.set)
		got, _, extra := multiJoinSelectivityDetailed(view, filters, 100, 100, tc.pairs)
		if got != tc.want || extra.sets != tc.applied {
			t.Fatalf("parents %+v got%g/%+v", tc, got, extra)
		}
	}
}

var predicateCostBenchmarkResult projectionCostFactors

func BenchmarkProjectionPredicateCostNegativePaths(b *testing.B) {
	for _, noStats := range []bool{false, true} {
		name := "scalar_equalities"
		view := predicateCostFixture()
		if noStats {
			name = "no_statistics"
			view.SnapshotArrow.Stats = nil
		}
		filters := []Expr{costEq("a", "x"), costEq("b", "y")}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				predicateCostBenchmarkResult = projectionPredicateCostFactors(view, filters, 100, 100, true)
			}
		})
	}
}
