// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

// Defer only grouped readers of a simple two-column derived query. The
// execution-time binder still proves the precise predicates and projection.
func (e *executor) segmentPrefixAggregateFrom(ctx context.Context, sel *SelectStmt) *SelectStmt {
	sub := sel.FromSelect
	if sub == nil || sub.From == nil || sub.Where == nil || len(sub.Items) != 2 ||
		sel.Where != nil || len(sel.GroupBy) != 1 || sel.Distinct || sel.Qualify != nil ||
		len(sel.GroupingSets) != 0 || e.store == nil || !managedSegmentReadsAllowed(ctx) ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_PREFIX_AGGREGATE") ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_PREFIX_ANTI_AGGREGATE") {
		return nil
	}
	var hasPrefix, hasValue bool
	for _, item := range sub.Items {
		switch expr := item.Expr.(type) {
		case *Func:
			hasPrefix = (expr.Name == "SUBSTRING" || expr.Name == "SUBSTR") && len(expr.Args) == 3
		case *ColumnRef:
			hasValue = true
		}
	}
	direct, ok := e.store.client.(*directRedisClient)
	if !hasPrefix || !hasValue || !ok || !direct.segmentPrefixAggregate || !direct.segmentKeyset {
		return nil
	}
	return sub
}

// The simple view projects a country-code prefix and a fixed-point measure.
// Its qualifying rows can be reduced on the pinned Arrow projection, using
// the same exact anti-membership bitmap as the existing HASH scan.
func (e *executor) managedSegmentPrefixAnti(ctx context.Context, outer *selectPlan, aggs []*Func, env *evalEnv) ([]aggGroup, bool, error) {
	derived := outer.meta.lazy
	if !arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_PREFIX_ANTI_AGGREGATE") ||
		derived == nil || !derived.arrowPrefixAggregate || outer.sel.Where != nil || outer.grouping != nil ||
		len(outer.outerAggs) != 0 || len(outer.extraNeed) != 0 || len(outer.sel.GroupBy) != 1 ||
		len(outer.meta.Columns) != 2 || len(aggs) != 2 || !directScalarAggregateInputs(aggs) {
		return nil, false, nil
	}
	inner := derived.sq.plan
	if !isSimpleView(inner) || len(inner.items) != len(outer.meta.Columns) || !e.segmentPrefixSource(ctx, inner.meta) ||
		len(inner.outerAggs) != 0 || len(inner.sel.OrderBy) != 0 || inner.hasSetReturning() {
		return nil, false, nil
	}
	group, ok := arrowComputeColumn(outer.sel.GroupBy[0])
	if !ok {
		return nil, false, nil
	}
	var count, sum *Func
	var groupExpr, valueExpr Expr
	for i, col := range outer.meta.Columns {
		if col.Name == group.Name {
			groupExpr = inner.items[i].expr
		} else {
			valueExpr = inner.items[i].expr
		}
	}
	valueColumn, ok := arrowFixedColumn(inner.meta, valueExpr)
	if !ok {
		return nil, false, nil
	}
	for _, call := range aggs {
		if call.Name == "COUNT" && call.Star {
			count = call
		} else if call.Name == "SUM" && !call.Star {
			ref, ok := arrowComputeColumn(call.Args[0])
			if ok && ref.Name != group.Name {
				sum = call
			}
		}
	}
	if count == nil || sum == nil {
		return nil, false, nil
	}
	var prefix Expr
	var mean, anti *Subquery
	for _, term := range conjuncts(inner.sel.Where, nil) {
		if not, ok := term.(*Unary); ok && not.Op == "NOT" && anti == nil {
			sq, ok := not.X.(*Subquery)
			if ok && sq.semi != nil {
				anti = sq
				continue
			}
		}
		ref, op, value, compared := comparison(term)
		if sq, ok := value.(*Subquery); mean == nil && ok && compared && op == ">" && ref.Name == valueColumn.Name &&
			sq.Kind == SubqueryScalar && !sq.correlated && sq.plan != nil && sq.plan.meta != nil && sq.plan.meta.prefix() == inner.meta.prefix() {
			mean = sq
			continue
		}
		if prefix != nil {
			return nil, false, nil
		}
		prefix = term
	}
	if mean == nil || anti == nil || !prefixAggregateGroupExpr(groupExpr, prefix, inner.meta.types()) {
		return nil, false, nil
	}
	meanPlan := mean.plan
	meanCalls := meanPlan.aggregateCalls()
	// An empty prefix filter can short-circuit the scalar. Eager evaluation
	// is safe only when the scalar projects the direct, non-failing AVG.
	if len(meanCalls) != 1 || len(meanPlan.items) != 1 || !exprEqual(meanPlan.items[0].expr, meanCalls[0]) ||
		meanPlan.having != nil || meanPlan.qualify != nil || meanPlan.distinct || meanPlan.setop != nil ||
		meanPlan.windowed() || len(meanPlan.order) != 0 || meanPlan.sel.Limit != nil ||
		meanPlan.sel.Offset != nil || meanPlan.sel.LimitExpr != nil || meanPlan.sel.OffsetExpr != nil {
		return nil, false, nil
	}
	if _, ok := e.segmentPrefixMeanPlan(ctx, meanPlan, meanCalls); !ok {
		return nil, false, nil
	}
	if _, ok := e.projectedSemiKeyColumn(ctx, anti); !ok {
		return nil, false, nil
	}
	ref := anti.semi.outer[0]
	key, ok := inner.meta.column(ref.name)
	scale, projected := inner.meta.SnapshotArrow.columnScale(key.field())
	if !ok || ref.up != 0 || !key.Type.Kind.isInteger() || key.Encoding != "" ||
		key.MissingThrough != 0 || !projected || scale != 0 {
		return nil, false, nil
	}

	// The correlated anti subquery contributes its one outer operand to
	// extraNeed. No other dependency is supplied by the aggregate reply.
	for need := range inner.extraNeed {
		if need != ref.name {
			return nil, false, nil
		}
	}

	innerEnv := e.newEnv(ctx, inner.meta.types(), env.params)
	minimum, err := innerEnv.eval(mean)
	if err != nil {
		return nil, true, invalidArg(err)
	}
	if minimum.Null {
		return nil, true, nil
	}
	spec, ok := bindSegmentPrefixPlan(inner.meta, prefix, valueColumn, minimum)
	if !ok {
		return nil, false, nil
	}
	e.ensureCache()
	cached := e.cache.semi[anti]
	if cached == nil {
		cached = &semiResult{}
		if !e.buildProjectedSemiKeys(ctx, anti, cached) {
			return nil, false, nil
		}
		e.cache.semi[anti] = cached
	}
	set := cached.projectedKeys
	if cached.projectedErr != nil || !cached.built || set == nil {
		return nil, false, nil
	}
	spec.AntiKey, spec.AntiBase = key.field(), &set.lo
	states, used, err := e.readSegmentPrefixAggregate(ctx, inner.meta, spec, set.bits)
	if err != nil || !used {
		return nil, used, err
	}
	resultType, err := inferType(sum, outer.meta.types(), e.paramTypes)
	if err != nil {
		return nil, true, err
	}
	groups := make([]aggGroup, 0, len(states))
	for i := range states {
		state := &states[i]
		if state.count == 0 {
			continue
		}
		acc := exactSum{n: state.count, scale: spec.ValueScale, exp: -int(spec.ValueScale)}
		acc.sum.Set(&state.sum)
		value, err := acc.sumValue(resultType)
		if err != nil {
			return nil, true, err
		}
		groups = append(groups, aggGroup{
			rep:     map[string]Value{group.Name: stringValue(spec.Prefixes[i])},
			results: map[*Func]Value{count: intValue(typeInt64, state.count), sum: value},
		})
	}
	return groups, true, nil
}

func prefixAggregateGroupExpr(group, predicate Expr, types map[string]ColType) bool {
	spec, ok := scanPrefixList(predicate, types)
	call, valid := group.(*Func)
	if !ok || !valid || call.Name != "SUBSTRING" && call.Name != "SUBSTR" ||
		call.quotedCase || call.Star || call.Distinct || call.Filter != nil || len(call.OrderBy) != 0 ||
		call.WithinGroup || call.Nulls != NullsUnspecified || call.JSON != nil ||
		len(call.Args) != 3 || !exprEqual(call.Args[0], spec.column) {
		return false
	}
	start, startOK := call.Args[1].(*Literal)
	length, lengthOK := call.Args[2].(*Literal)
	return startOK && lengthOK && start.V.T.Kind.isInteger() && length.V.T.Kind.isInteger() &&
		!start.V.Null && !length.V.Null && start.V.I == 1 && length.V.I == int64(spec.length)
}
