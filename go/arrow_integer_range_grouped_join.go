// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"slices"
)

type arrowRangePrefixGroup struct {
	expr   *Func
	source string
	output string
}

func (e *executor) arrowIntegerRangeGroupedJoin(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	if !arrowProfileOptimization(ctx, "REDIS_ARROW_INTEGER_RANGE_GROUPS") || wp.none || wp.keys != nil ||
		len(params) != 0 || e.outer != nil || !e.managedSegmentStarAvailable(ctx) ||
		!e.store.client.(*directRedisClient).segmentJoinIntRanges ||
		plan.meta.join == nil || len(plan.meta.join.items) < 3 ||
		len(plan.sel.GroupBy) == 0 || plan.grouping != nil || plan.windowed() ||
		len(plan.outerAggs) != 0 || len(aggs) == 0 {
		return nil, false, nil
	}
	proof := arrowFixedBinding{star: true, tableJoin: true}
	for _, agg := range aggs {
		if agg.Name != "SUM" || len(agg.Args) != 1 || agg.Star || agg.Distinct ||
			agg.Filter != nil || agg.WithinGroup || len(agg.OrderBy) != 0 || agg.Nulls != NullsUnspecified {
			return nil, false, nil
		}
		test, ok := agg.Args[0].(*Case)
		result, err := inferType(agg, plan.meta.types(), nil)
		if !ok || err != nil || result != typeInt64 || proof.joinIntRange(plan.meta, test).expr == nil {
			return nil, false, nil
		}
	}
	lowered, prefix, err := e.lowerArrowRangePrefixGroup(ctx, plan, wp, aggs)
	if err != nil || lowered == nil {
		return nil, false, err
	}
	nativeCtx := context.WithValue(ctx, arrowIntRangeJoinKey{}, true)
	groups, used, err := e.arrowSegmentTableJoin(nativeCtx, lowered, wp, aggs, params)
	if err != nil || !used {
		return nil, used, err
	}
	if prefix.expr != nil {
		env := e.newEnv(ctx, plan.meta.types(), nil)
		groups, used, err = mergeArrowRangePrefixGroups(ctx, env, groups, plan.sel.GroupBy, aggs, prefix)
		if err != nil || !used {
			return nil, used, err
		}
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.managedIntegerRangeGroupPlans.Add(1)
	}
	return groups, true, nil
}

// Retain the original derived relation for fallback. Only replace a native
// join input whose star columns come from one pinned table and whose extra
// column is a total, fixed-length substring of one of those columns.
func (e *executor) lowerArrowRangePrefixGroup(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func) (*selectPlan, arrowRangePrefixGroup, error) {
	var prefix arrowRangePrefixGroup
	var index int
	var derived *SelectStmt
	for i, join := range plan.sel.Joins {
		if join.Select == nil {
			continue
		}
		if derived != nil || join.Lateral || join.Natural || len(join.Columns) != 0 || len(join.Using) != 0 {
			return nil, prefix, nil
		}
		index, derived = i+1, join.Select
	}
	if derived == nil {
		return plan, prefix, nil
	}
	if !arrowRangePureProjection(derived) || index >= len(plan.meta.join.items) {
		return nil, prefix, nil
	}
	inner, err := e.planSelect(ctx, derived, nil)
	if err != nil {
		return nil, prefix, cancelled(ctx)
	}
	if inner.meta == nil || !e.scalarCohortSource(ctx, inner.meta) || *inner.meta.SnapshotRows > 4096 {
		return nil, prefix, nil
	}
	item := plan.meta.join.items[index]
	prefix, ok := bindArrowRangePrefixGroup(plan, inner, wp, aggs, item)
	if !ok {
		return nil, prefix, nil
	}

	meta, joined, source := *plan.meta, *plan.meta.join, *item
	joined.items = slices.Clone(joined.items)
	source.base = inner.meta
	joined.items[index], meta.join = &source, &joined
	// The native reducer provides representative columns only for its
	// rewritten group keys. The normal evaluator still owns ORDER and LIMIT.
	groupBy := slices.Clone(plan.sel.GroupBy)
	for i, expr := range groupBy {
		if ref, ok := arrowComputeColumn(expr); ok && ref.Name == prefix.output {
			groupBy[i] = &ColumnRef{Name: prefix.source}
		}
	}
	return &selectPlan{meta: &meta, sel: &SelectStmt{GroupBy: groupBy}}, prefix, nil
}

func arrowRangePureProjection(sel *SelectStmt) bool {
	return sel.From != nil && sel.FromSelect == nil && sel.FromFunc == nil && !sel.FromLateral &&
		len(sel.FromGroup) == 0 && len(sel.FromColumns) == 0 && len(sel.Joins) == 0 &&
		sel.Where == nil && len(sel.With) == 0 && sel.SetOp == nil && len(sel.GroupBy) == 0 &&
		len(sel.GroupingSets) == 0 && sel.Having == nil && len(sel.Windows) == 0 && sel.Qualify == nil &&
		!sel.Distinct && len(sel.DistinctOn) == 0 && len(sel.OrderBy) == 0 && sel.Limit == nil &&
		sel.LimitExpr == nil && sel.Offset == nil && sel.OffsetExpr == nil && len(sel.Values) == 0 &&
		len(sel.Items) == 2 && !sel.Items[0].Star && sel.Items[0].Alias != "" &&
		sel.Items[1].Star && len(sel.Items[1].StarOf) == 0
}

func bindArrowRangePrefixGroup(plan, inner *selectPlan, wp wherePlan, aggs []*Func, item *joinItem) (arrowRangePrefixGroup, bool) {
	var prefix arrowRangePrefixGroup
	if len(inner.items) < 2 || len(inner.items) != len(item.base.Columns) || len(inner.extraNeed) != 0 ||
		inner.aggregate || inner.noRows || item.nullable || item.isolated || item.lateral != nil ||
		len(item.scopeRels) != 0 {
		return prefix, false
	}
	computed, ok := inner.items[0].expr.(*Func)
	if !ok || computed.Name != "SUBSTRING" || len(computed.Args) != 3 {
		return prefix, false
	}
	raw, rawOK := arrowFixedColumn(inner.meta, computed.Args[0])
	start, startOK := arrowRangeIntegerLiteral(computed.Args[1])
	size, sizeOK := arrowRangeIntegerLiteral(computed.Args[2])
	if !rawOK || raw.Type.Kind != KindString || raw.Type.Fixed || raw.Type.Collation != "" ||
		!startOK || start != 1 || !sizeOK || size < 1 || size > 128 {
		return prefix, false
	}
	seenSource := false
	for i, output := range inner.items {
		materialized := item.base.Columns[i]
		if output.name != materialized.Name || output.typ != materialized.Type {
			return prefix, false
		}
		if i == 0 {
			continue
		}
		input, ok := arrowFixedColumn(inner.meta, output.expr)
		if !ok || input.Name != output.name || input.Type != output.typ {
			return prefix, false
		}
		seenSource = seenSource || input.Name == raw.Name
	}
	if !seenSource || inner.items[0].typ.Kind != KindString ||
		inner.items[0].typ.Fixed || inner.items[0].typ.Collation != "" {
		return prefix, false
	}
	qualifiedOutput, qualifiedRaw := item.prefix+inner.items[0].name, item.prefix+raw.Name
	need := make(map[string]bool)
	columnRefs(arrowWherePredicate(wp), need)
	for _, join := range plan.meta.join.items {
		columnRefs(join.on, need)
	}
	for _, agg := range aggs {
		columnRefs(agg, need)
	}
	if need[qualifiedOutput] {
		return prefix, false
	}
	need = aggregateRepresentativeNeed(plan, aggs)
	found := false
	for _, expr := range plan.sel.GroupBy {
		col, ok := arrowFixedColumn(plan.meta, expr)
		if !ok || col.Name == qualifiedRaw {
			return prefix, false
		}
		if col.Name == qualifiedOutput {
			found = true
		}
		delete(need, col.Name)
	}
	if !found || len(need) != 0 {
		return prefix, false
	}
	expr := *computed
	expr.Args = []Expr{&ColumnRef{Name: qualifiedRaw}, computed.Args[1], computed.Args[2]}
	return arrowRangePrefixGroup{expr: &expr, source: qualifiedRaw, output: qualifiedOutput}, true
}

func mergeArrowRangePrefixGroups(ctx context.Context, env *evalEnv, groups []aggGroup, groupBy []Expr,
	aggs []*Func, prefix arrowRangePrefixGroup) ([]aggGroup, bool, error) {
	out := make([]aggGroup, 0, len(groups))
	index := make(map[string]int, len(groups))
	keys := make([]Value, len(groupBy))
	for i, group := range groups {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, false, err
		}
		env.row = group.rep
		prefixValue, err := env.eval(prefix.expr)
		if err != nil {
			return nil, false, err
		}
		delete(group.rep, prefix.source)
		group.rep[prefix.output] = prefixValue
		for j, expr := range groupBy {
			ref := expr.(*ColumnRef) // validated by the prefix binder
			keys[j] = group.rep[ref.Name]
		}
		key := rowKey(keys)
		pos, ok := index[key]
		if !ok {
			index[key] = len(out)
			out = append(out, group)
			continue
		}
		for _, agg := range aggs {
			old, next := out[pos].results[agg], group.results[agg]
			if old.T != typeInt64 || next.T != typeInt64 || old.Null || next.Null ||
				old.I < 0 || next.I < 0 || next.I > math.MaxInt64-old.I {
				return nil, false, nil
			}
			out[pos].results[agg] = intValue(typeInt64, old.I+next.I)
		}
	}
	return out, true, nil
}
