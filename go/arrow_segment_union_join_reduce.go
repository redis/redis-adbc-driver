// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
)

type segmentUnionJoinKey struct {
	column   *ColumnRef
	constant Value
}

type segmentUnionJoinBranch struct {
	plan *selectPlan
	keys []segmentUnionJoinKey
	aggs []*Func
}

// Reduce each UNION ALL branch next to its managed join, then merge the
// exact partial groups. Branch-local literals (such as a channel name)
// become group keys again before the merge.
func (e *executor) segmentUnionJoinReduce(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	if plan.meta.view == nil || !plan.meta.view.streamOnly ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_UNION_JOIN_REDUCE") ||
		!e.managedSegmentStarAvailable(ctx) || !e.store.client.(*directRedisClient).segmentTableJoin {
		return nil, false, nil
	}
	branches, keys, types, ok := e.segmentUnionJoinBranches(ctx, plan, wp, aggs)
	if !ok {
		return nil, false, nil
	}
	out, used, err := e.mergeNativeUnionJoinBranches(ctx, plan, aggs, params, branches, keys, types)
	if used && err == nil {
		if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
			metrics.managedUnionJoinBranches.Add(int64(len(branches)))
		}
	}
	return out, used, err
}

func (e *executor) mergeNativeUnionJoinBranches(ctx context.Context, plan *selectPlan, aggs []*Func, params []Value,
	branches []segmentUnionJoinBranch, keys []string, types []ColType) ([]aggGroup, bool, error) {
	type group struct {
		rep  map[string]Value
		accs []*accumulator
	}
	groups := map[string]*group{}
	var order []*group
	values := make([]Value, len(keys))
	for _, branch := range branches {
		branchWhere, err := e.planWhere(ctx, branch.plan.sel.Where, branch.plan.meta, params)
		if err != nil {
			return nil, true, err
		}
		partial, used, err := e.arrowSegmentTableJoin(ctx, branch.plan, branchWhere, branch.aggs, params)
		if !used || err != nil {
			return nil, used, err
		}
		for _, p := range partial {
			if err := cancelled(ctx); err != nil {
				return nil, true, err
			}
			for i, key := range branch.keys {
				values[i] = key.constant
				if key.column != nil {
					values[i] = p.rep[key.column.Name]
				}
			}
			key := rowKey(values)
			g := groups[key]
			if g == nil {
				if len(groups) >= arrowFixedGroupLimit {
					return nil, false, nil
				}
				g = &group{rep: make(map[string]Value, len(keys)), accs: make([]*accumulator, len(aggs))}
				for i, name := range keys {
					g.rep[name] = values[i]
				}
				for i, f := range aggs {
					g.accs[i] = newAccumulator(f)
				}
				groups[key] = g
				order = append(order, g)
			}
			for i, f := range branch.aggs {
				v, a := p.results[f], g.accs[i]
				if f.Name == "COUNT" {
					if v.I > math.MaxInt64-a.count {
						return nil, false, nil
					}
					a.count += v.I
				} else {
					a.add(v)
				}
			}
		}
	}
	env := e.newEnv(ctx, plan.meta.types(), params)
	out := make([]aggGroup, 0, len(order))
	for _, g := range order {
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		env.row = g.rep
		results := make(map[*Func]Value, len(aggs))
		for i, f := range aggs {
			v, err := g.accs[i].result(env, types[i])
			if err != nil {
				return nil, true, invalidArg(err)
			}
			results[f] = v
		}
		out = append(out, aggGroup{rep: g.rep, results: results})
	}
	return out, true, nil
}

func (e *executor) segmentUnionJoinBranches(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func) ([]segmentUnionJoinBranch, []string, []ColType, bool) {
	lv := plan.meta.view
	if lv == nil || !lv.streamOnly || plan.grouping != nil || plan.sel.Where != nil || wp.none ||
		len(plan.sel.GroupBy) == 0 || len(aggs) == 0 || plan.windowed() || len(plan.outerAggs) != 0 || len(plan.extraNeed) != 0 {
		return nil, nil, nil, false
	}
	positions := make(map[string]int, len(lv.names))
	for i, name := range lv.names {
		positions[name] = i
	}
	need := aggregateRepresentativeNeed(plan, aggs)
	keys, keySlots := make([]string, 0, len(plan.sel.GroupBy)), make([]int, 0, len(plan.sel.GroupBy))
	for _, expr := range plan.sel.GroupBy {
		col, ok := arrowComputeColumn(expr)
		if !ok {
			return nil, nil, nil, false
		}
		slot, ok := positions[col.Name]
		if !ok {
			return nil, nil, nil, false
		}
		delete(need, col.Name)
		keys, keySlots = append(keys, col.Name), append(keySlots, slot)
	}
	if len(need) != 0 {
		return nil, nil, nil, false
	}
	types := make([]ColType, len(aggs))
	inputs := make([]int, len(aggs))
	cols := plan.meta.types()
	for i, f := range aggs {
		if f.Distinct || f.Filter != nil || f.WithinGroup || len(f.OrderBy) != 0 {
			return nil, nil, nil, false
		}
		if f.Name == "COUNT" && f.Star {
			inputs[i], types[i] = -1, typeInt64
			continue
		}
		if f.Star || len(f.Args) != 1 || f.Name != "COUNT" && f.Name != "SUM" {
			return nil, nil, nil, false
		}
		col, ok := arrowComputeColumn(f.Args[0])
		if !ok {
			return nil, nil, nil, false
		}
		slot, ok := positions[col.Name]
		if !ok {
			return nil, nil, nil, false
		}
		if f.Name == "SUM" {
			// A fixed-decimal SUM has room for at least 19 additional
			// coefficient digits. No branch can overflow before another
			// branch cancels it, and no rounding occurs between stages.
			t := lv.plan.items[slot].typ
			if t.Kind != KindDecimal || t.Precision <= 0 || t.Precision > 38 {
				return nil, nil, nil, false
			}
		}
		t, err := inferType(f, cols, nil)
		if err != nil {
			return nil, nil, nil, false
		}
		inputs[i], types[i] = slot, t
	}
	var branches []segmentUnionJoinBranch
	var collect func(*selectPlan) bool
	collect = func(p *selectPlan) bool {
		for i, it := range p.items {
			if it.typ != lv.plan.items[i].typ {
				return false
			}
		}
		if sp := p.setop; sp != nil {
			// streamOnly already established a tree of simple UNION ALLs.
			return collect(sp.left) && collect(sp.right)
		}
		branch, ok := e.segmentUnionJoinBranch(ctx, p, keySlots, inputs, aggs)
		if ok {
			branches = append(branches, branch)
		}
		return ok
	}
	if !collect(lv.plan) {
		return nil, nil, nil, false
	}
	return branches, keys, types, true
}

func (e *executor) segmentUnionJoinBranch(ctx context.Context, p *selectPlan, keySlots, inputs []int, aggs []*Func) (segmentUnionJoinBranch, bool) {
	var branch segmentUnionJoinBranch
	if p.meta.join == nil {
		return branch, false
	}
	// A branch originally evaluates every projection before its caller sees
	// any of them. Only discard projections that cannot fail at execution.
	constants := make(map[int]Value)
	env := e.newEnv(ctx, nil, nil)
	for i, it := range p.items {
		if col, ok := arrowComputeColumn(it.expr); ok {
			c, ok := p.meta.column(col.Name)
			if !ok || it.typ != c.Type || c.Type.Alias != "" {
				return branch, false
			}
			// These well-typed storage values undergo an identity conversion
			// in the original union. Nested and special types may revalidate
			// their value during coercion even when the SQL type is unchanged.
			kind := c.Type.Kind
			if !(kind.isInteger() || kind == KindDate || kind == KindDecimal || kind == KindString || kind == KindBool) {
				return branch, false
			}
			continue
		}
		if !unionConstant(it.expr) {
			return branch, false
		}
		v, err := env.eval(it.expr)
		if err != nil {
			return branch, false
		}
		v, err = coerceIn(v, it.typ, e.zone())
		if err != nil {
			return branch, false
		}
		constants[i] = v
	}
	sel := *p.sel
	var items []planItem
	for _, slot := range keySlots {
		if v, ok := constants[slot]; ok {
			branch.keys = append(branch.keys, segmentUnionJoinKey{constant: v})
			continue
		}
		it := p.items[slot]
		branch.keys = append(branch.keys, segmentUnionJoinKey{column: it.expr.(*ColumnRef)})
		sel.GroupBy = append(sel.GroupBy, it.expr)
		items = append(items, it)
	}
	if len(sel.GroupBy) == 0 {
		// An empty branch must contribute zero groups, including when all
		// GROUP BY keys in that branch are constants.
		return branch, false
	}
	for i, f := range aggs {
		copy := *f
		if inputs[i] >= 0 {
			if _, ok := constants[inputs[i]]; ok {
				return branch, false
			}
			copy.Args = []Expr{p.items[inputs[i]].expr}
		}
		branch.aggs = append(branch.aggs, &copy)
		items = append(items, planItem{expr: &copy})
	}
	bound := *p
	bound.sel, bound.items, bound.aggregate = &sel, items, true
	branch.plan = &bound
	return branch, true
}
