// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

type arrowJoinProjectionGroup struct {
	output columnMeta
	year   bool
}

func (e *executor) arrowDerivedJoinFrom(ctx context.Context, sel *SelectStmt) *SelectStmt {
	sub := sel.FromSelect
	if sub == nil || sel.Where != nil || len(sel.GroupBy) == 0 ||
		sel.Distinct || sel.Qualify != nil || len(sel.GroupingSets) > 0 ||
		!e.managedSegmentStarAvailable(ctx) {
		return nil
	}
	direct := e.store.client.(*directRedisClient)
	if arrowLeftHistogramFromShape(sel) &&
		direct.segmentKeyset && direct.segmentGroupCount && arrowReadOptimizationEnabled("REDIS_ARROW_PROJECTED_LEFT_HISTOGRAM") {
		return sub
	}
	if len(sub.Joins) < 2 || !direct.segmentJoinProjection ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_TABLE_JOIN") || !arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_MULTI_JOIN") {
		return nil
	}
	return sub
}

func arrowDerivedJoinSource(inner *selectPlan) bool {
	sel := inner.sel
	return inner.meta != nil && inner.meta.join != nil && !inner.noRows &&
		!inner.aggregate && !inner.distinct && !inner.windowed() && inner.setop == nil &&
		len(inner.order) == 0 && sel.Limit == nil && sel.Offset == nil && len(inner.extraNeed) == 0
}

func (e *executor) arrowDerivedJoinAggregate(ctx context.Context, plan *selectPlan, aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	if plan.meta == nil {
		return nil, false, nil
	}
	if jp := plan.meta.join; plan.sel.FromColumns != nil && arrowLeftHistogramFromShape(plan.sel) && jp != nil && len(jp.items) == 1 {
		return e.arrowAliasedLeftHistogram(ctx, plan, jp.items[0], aggs, params)
	}
	if plan.meta.lazy == nil || !plan.meta.lazy.arrowJoinProjection {
		return nil, false, nil
	}
	inner := plan.meta.lazy.sq.plan
	if inner.aggregate {
		return e.arrowProjectedLeftHistogram(ctx, plan, inner, aggs)
	}
	lower, grouping, inputs, ok := bindArrowDerivedJoin(plan, inner, aggs)
	if !ok {
		return e.arrowDerivedConditionalShare(ctx, plan, inner, aggs, params)
	}
	groups, used, err := e.arrowSegmentTableJoinGroups(ctx, lower, wherePlan{residual: inner.sel.Where}, inputs, params, grouping, nil, nil, nil)
	if !used && err == nil && arrowReadOptimizationEnabled("REDIS_ARROW_DISJOINT_JOIN_BRANCHES") {
		if branches, ok := disjointDerivedJoinBranches(lower); ok {
			for _, where := range branches {
				var branch []aggGroup
				branch, used, err = e.arrowSegmentTableJoinGroups(ctx, lower, wherePlan{residual: where}, inputs, params, grouping, nil, nil, nil)
				if !used || err != nil {
					return nil, used, err
				}
				groups = append(groups, branch...)
			}
		}
	}
	if err != nil || !used {
		return nil, used, err
	}
	for i := range groups {
		results := make(map[*Func]Value, len(aggs))
		for j, fn := range aggs {
			results[fn] = groups[i].results[inputs[j]]
		}
		groups[i].results = results
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.managedDerivedJoinPlans.Add(1)
	}
	return groups, true, nil
}

// Split an OR of two exact text conjunctions only when a grouped source
// column takes different values in the branches. The branches then cannot
// share a group, so each module result is already the final aggregate for
// its keys. For example, opposite country pairs in a shipping query can
// narrow each of the joined country aliases independently.
func disjointDerivedJoinBranches(plan *selectPlan) ([2]Expr, bool) {
	var result [2]Expr
	var alternatives *Binary
	var common []Expr
	for _, term := range conjuncts(plan.sel.Where, nil) {
		if b, ok := term.(*Binary); ok && b.Op == "OR" && !b.nested {
			if alternatives != nil {
				return result, false
			}
			alternatives = b
		} else {
			common = append(common, term)
		}
	}
	if alternatives == nil {
		return result, false
	}
	terms := [2]Expr{alternatives.L, alternatives.R}
	values := [2]map[string]string{}
	for i, branch := range terms {
		values[i] = make(map[string]string)
		for _, term := range conjuncts(branch, nil) {
			col, op, value, ok := arrowMultiJoinTextComparison(plan.meta, term)
			if _, duplicate := values[i][col.Name]; !ok || op != "eq" || duplicate {
				return result, false
			}
			values[i][col.Name] = value
		}
		if len(values[i]) < 2 {
			return result, false
		}
	}
	for _, group := range plan.sel.GroupBy {
		col, ok := arrowFixedColumn(plan.meta, group)
		if !ok {
			continue
		}
		l, left := values[0][col.Name]
		r, right := values[1][col.Name]
		if left && right && l != r {
			for i, branch := range terms {
				result[i] = andAll(common)
				if result[i] == nil {
					result[i] = branch
				} else {
					result[i] = &Binary{Op: "AND", L: result[i], R: branch}
				}
			}
			return result, true
		}
	}
	return result, false
}

// Lower the module's reduction inputs only. The caller still evaluates the
// outer SELECT with its own scope, aggregate identities and result types.
func bindArrowDerivedJoin(outer, inner *selectPlan, aggs []*Func) (*selectPlan, []arrowJoinProjectionGroup, []*Func, bool) {
	if !arrowDerivedJoinSource(inner) || len(outer.meta.Columns) != len(inner.items) ||
		outer.grouping != nil || outer.sel.Where != nil || len(outer.outerAggs) != 0 ||
		len(outer.sel.GroupBy) == 0 || len(aggs) == 0 {
		return nil, nil, nil, false
	}
	projected := make(map[string]Expr, len(inner.items))
	for i, item := range inner.items {
		projected[outer.meta.Columns[i].Name] = item.expr
	}
	if len(projected) != len(inner.items) {
		return nil, nil, nil, false
	}
	used := make(map[string]bool, len(projected))
	lookup := func(expr Expr) (columnMeta, Expr, bool) {
		ref, ok := arrowComputeColumn(expr)
		if !ok {
			return columnMeta{}, nil, false
		}
		col, exists := outer.meta.column(ref.Name)
		input := projected[ref.Name]
		if !exists || input == nil {
			return columnMeta{}, nil, false
		}
		used[ref.Name] = true
		return col, input, true
	}

	repNeed := aggregateRepresentativeNeed(outer, aggs)
	sel := *inner.sel
	sel.GroupBy = make([]Expr, 0, len(outer.sel.GroupBy))
	grouping := make([]arrowJoinProjectionGroup, 0, len(outer.sel.GroupBy))
	for _, expr := range outer.sel.GroupBy {
		output, input, ok := lookup(expr)
		if !ok {
			return nil, nil, nil, false
		}
		source, year := arrowJoinYearSource(inner.meta, input)
		if year {
			input = source
		}
		if _, ok := arrowFixedColumn(inner.meta, input); !ok {
			return nil, nil, nil, false
		}
		delete(repNeed, output.Name)
		sel.GroupBy = append(sel.GroupBy, input)
		grouping = append(grouping, arrowJoinProjectionGroup{output: output, year: year})
	}
	if len(repNeed) != 0 {
		return nil, nil, nil, false
	}

	aggInputs := make([]*Func, len(aggs))
	outerTypes, innerTypes := outer.meta.types(), inner.meta.types()
	for i, fn := range aggs {
		// The fixed-point binder checks the lowered expression separately.
		// Aggregate modifiers may have their own references to the outer scope.
		if fn.Filter != nil || fn.Distinct || len(fn.OrderBy) > 0 || fn.WithinGroup {
			return nil, nil, nil, false
		}
		f := *fn
		if !fn.Star {
			if len(fn.Args) != 1 {
				return nil, nil, nil, false
			}
			_, input, ok := lookup(fn.Args[0])
			if !ok {
				return nil, nil, nil, false
			}
			f.Args = []Expr{input}
		}
		outerType, outerErr := inferType(fn, outerTypes, nil)
		innerType, innerErr := inferType(&f, innerTypes, nil)
		if outerErr != nil || innerErr != nil || outerType != innerType {
			return nil, nil, nil, false
		}
		aggInputs[i] = &f
	}
	// Materializing the original subquery evaluates every projected
	// expression. Do not erase an unused expression that could fail.
	if len(used) != len(projected) {
		return nil, nil, nil, false
	}
	return &selectPlan{meta: inner.meta, sel: &sel}, grouping, aggInputs, true
}

func arrowJoinYearSource(meta *tableMeta, expr Expr) (Expr, bool) {
	f, ok := expr.(*Func)
	if !ok || f.Name != "__EXTRACT" || len(f.Args) != 2 {
		return nil, false
	}
	field, ok := f.Args[0].(*Literal)
	if !ok || field.V.T.Kind != KindString || field.V.Null || field.V.S != "year" {
		return nil, false
	}
	col, ok := arrowFixedColumn(meta, f.Args[1])
	return f.Args[1], ok && col.Type.Kind == KindDate
}
