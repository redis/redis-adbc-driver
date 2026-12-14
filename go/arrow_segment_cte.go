// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
)

func (e *executor) segmentCTEEnabled(ctx context.Context) bool {
	return arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_CTE") && e.managedSegmentStarAvailable(ctx)
}

func (e *executor) segmentDistinctSetRows(ctx context.Context, plan *selectPlan, params []Value) ([][]Value, bool, error) {
	if !e.segmentCTEEnabled(ctx) || plan.meta.join == nil || len(plan.items) == 0 || len(plan.items) > 4 {
		return nil, false, nil
	}
	sel := *plan.sel
	sel.GroupBy = make([]Expr, len(plan.items))
	for i, item := range plan.items {
		col, ok := item.expr.(*ColumnRef)
		if !ok || col.Outer != 0 || !item.typ.Kind.isInteger() {
			return nil, false, nil
		}
		sel.GroupBy[i] = col
	}
	branch := *plan
	branch.sel = &sel
	wp, err := e.planWhere(ctx, sel.Where, branch.meta, params)
	if err != nil {
		return nil, true, err
	}
	groups, used, err := e.arrowPreparedStarAggregate(context.WithValue(ctx, segmentFusionModeKey{}, segmentFusionSet), &branch, wp, []*Func{{Name: "COUNT", Star: true}}, params, true)
	if !used || err != nil {
		return nil, used, err
	}
	env := e.newEnv(ctx, branch.meta.types(), params)
	rows := make([][]Value, 0, len(groups))
	for _, group := range groups {
		env.row = group.rep
		values, err := evalItems(env, plan.items)
		if err != nil {
			return nil, true, err
		}
		rows = append(rows, values)
	}
	if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		m.managedCTESetBranches.Add(1)
	}
	return rows, true, nil
}

func segmentAveragePlan(plan *selectPlan, aggs []*Func) (*Func, *Binary, []*selectPlan) {
	lv := plan.meta.view
	if lv == nil || !lv.streamOnly || !streamedUnionSafe(lv.plan) ||
		plan.sel.Where != nil || len(plan.sel.GroupBy) != 0 || plan.grouping != nil ||
		plan.having != nil || len(plan.outerAggs) != 0 || len(plan.items) != 1 || len(aggs) != 1 || plan.items[0].expr != aggs[0] {
		return nil, nil, nil
	}
	avg := aggs[0]
	if avg.Name != "AVG" || len(avg.Args) != 1 || avg.Star || avg.Distinct || avg.Filter != nil ||
		avg.WithinGroup || len(avg.OrderBy) != 0 || plan.items[0].typ.Kind != KindDecimal {
		return nil, nil, nil
	}
	expr, ok := avg.Args[0].(*Binary)
	if !ok || expr.Op != "*" {
		return nil, nil, nil
	}
	left, lok := expr.L.(*ColumnRef)
	right, rok := expr.R.(*ColumnRef)
	if !lok || !rok || left.Outer != 0 || right.Outer != 0 || left.Name == right.Name || len(lv.names) != 2 {
		return nil, nil, nil
	}
	var branches []*selectPlan
	if !segmentAverageBranches(lv.plan, lv.plan.items, &branches) {
		return nil, nil, nil
	}
	return avg, expr, branches
}

// Delay only the shape the segment average can execute. Keep the original
// plan and let the normal statement subquery cache evaluate it on first use.
func (e *executor) deferSegmentAverage(ctx context.Context, plan *selectPlan) bool {
	if ctx.Value(segmentFusionKey{}) == nil || !e.segmentCTEEnabled(ctx) ||
		!e.store.client.(*directRedisClient).segmentFused || e.retained != nil || !plan.aggregate {
		return false
	}
	avg, _, branches := segmentAveragePlan(plan, plan.aggregateCalls())
	if avg == nil {
		return false
	}
	for _, branch := range branches {
		projected := 0
		for _, item := range branch.meta.join.items {
			if p := item.base.SnapshotArrow; p != nil && p.Price != "" && p.Group != "" {
				projected++
			}
		}
		if projected != 1 {
			return false
		}
	}
	return true
}

// A plain exact AVG over a streamed UNION ALL may merge per-leaf exact sums
// and non-NULL counts. Check each UNION coercion before changing the input
// representation, and round only once after merging all branches.
func (e *executor) segmentUnionAverage(ctx context.Context, plan *selectPlan, wp wherePlan,
	aggs []*Func, env *evalEnv, params []Value) ([]aggGroup, bool, error) {
	if !e.segmentCTEEnabled(ctx) || wp.none || wp.keys != nil {
		return nil, false, nil
	}
	avg, expr, branches := segmentAveragePlan(plan, aggs)
	if avg == nil {
		return nil, false, nil
	}
	lv := plan.meta.view
	acc := newAccumulator(avg)
	native := arrowProfileOptimization(ctx, "REDIS_ARROW_NATIVE_UNION_AVERAGE")
	nativeBranches := int64(0)
	for _, branch := range branches {
		repl := map[string]Expr{lv.names[0]: branch.items[0].expr, lv.names[1]: branch.items[1].expr}
		input, ok := substitute(expr, repl)
		if !ok {
			return nil, false, nil
		}
		sum := &Func{Name: "SUM", Args: []Expr{input}}
		count := &Func{Name: "COUNT", Args: []Expr{input}}
		partial := *branch
		partial.items = []planItem{{expr: sum}, {expr: count}}
		where, err := e.planWhere(ctx, branch.sel.Where, branch.meta, params)
		if err != nil {
			return nil, true, err
		}
		calls := []*Func{sum, count}
		var groups []aggGroup
		var used bool
		if native {
			groups, used, err = e.arrowSegmentTableJoin(ctx, &partial, where, calls, params)
			if used && err == nil {
				nativeBranches++
			}
		}
		if !used && err == nil {
			groups, used, err = e.arrowPreparedStarAggregate(context.WithValue(ctx, segmentFusionModeKey{}, segmentFusionAverage), &partial, where, calls, params, true)
		}
		if err != nil {
			return nil, true, err
		}
		if !used || len(groups) != 1 {
			return nil, false, nil
		}
		state := groups[0].results
		if n := state[count].I; n > 0 {
			acc.sum.add(state[sum])
			acc.count += n
		}
	}
	acc.sum.n = acc.count
	value, err := acc.result(env, plan.items[0].typ)
	if err != nil {
		return nil, true, invalidArg(err)
	}
	if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		m.managedCTEAvgBranches.Add(int64(len(branches)))
		m.nativeUnionAverageBranches.Add(nativeBranches)
	}
	return []aggGroup{{rep: map[string]Value{}, results: map[*Func]Value{avg: value}}}, true, nil
}

func segmentAverageBranches(plan *selectPlan, types []planItem, branches *[]*selectPlan) bool {
	if len(plan.items) != 2 || len(*branches) >= 8 {
		return false
	}
	integers := 0
	for i, item := range plan.items {
		t, top := item.typ, types[i].typ
		if t.Kind != top.Kind || t.Scale != top.Scale || t.Precision != top.Precision || t.Alias != "" ||
			t.Kind != KindDecimal && !t.Kind.isInteger() {
			return false
		}
		if t.Kind.isInteger() {
			integers++
		}
	}
	if integers != 1 {
		return false
	}
	if sp := plan.setop; sp != nil {
		return segmentAverageBranches(sp.left, types, branches) && segmentAverageBranches(sp.right, types, branches)
	}
	if plan.meta.join == nil {
		return false
	}
	for _, item := range plan.items {
		if col, ok := item.expr.(*ColumnRef); !ok || col.Outer != 0 {
			return false
		}
	}
	*branches = append(*branches, plan)
	return true
}
