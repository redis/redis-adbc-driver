// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"sync/atomic"
)

// The admission observer records only fixed stage bits for the canonical
// store, catalog and web fact arms. It never reports keys, SQL or values.
const (
	groupedMembershipAggregateEntry = 1 << iota
	groupedMembershipDriverEntry
	groupedMembershipAggregateShape
	groupedMembershipOperandMatch
	groupedMembershipRHSTypeMismatch
	groupedMembershipBound
	groupedMembershipPinnedRHS
	groupedMembershipReadRHS
	groupedMembershipNativeEligible
	groupedMembershipNativeJoinOrder
	groupedMembershipNativeAggregateBound
	groupedMembershipNativeFieldTypeMismatch
	groupedMembershipNativeFieldMissing
	groupedMembershipNativeScaleMismatch
	groupedMembershipNativeFieldsBound
	groupedMembershipNativePayload
	groupedMembershipNativePrewire
)

type groupedMembershipAdmissionKey struct{}

func groupedMembershipAdmissionFor(ctx context.Context, plan *selectPlan) *atomic.Int64 {
	if os.Getenv("REDIS_ARROW_GROUPED_MEMBERSHIP_ADMISSION_TRACE") != "1" ||
		plan == nil || plan.meta == nil || plan.meta.join == nil || len(plan.meta.join.items) != 4 {
		return nil
	}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if metrics == nil || plan.meta.join.items[0].base == nil {
		return nil
	}
	switch plan.meta.join.items[0].base.Name {
	case "store_sales":
		return &metrics.groupedMembershipAdmissionStore
	case "catalog_sales":
		return &metrics.groupedMembershipAdmissionCatalog
	case "web_sales":
		return &metrics.groupedMembershipAdmissionWeb
	default:
		return nil
	}
}

func recordGroupedMembershipAdmission(trace *atomic.Int64, stage int64) {
	if trace != nil {
		trace.Or(stage)
	}
}

// A positive uncorrelated IN on the only grouping key has one truth value
// per group. For a direct exact SUM, filter raw native groups before any
// checked result conversion.
func bindArrowGroupedMembership(plan *selectPlan, wp wherePlan, aggs []*Func, trace *atomic.Int64) (wherePlan, *Subquery, bool) {
	if plan == nil || plan.meta == nil || plan.meta.join == nil || plan.grouping != nil || plan.windowed() ||
		len(plan.sel.GroupBy) != 1 || len(aggs) != 1 || wp.none || wp.keys != nil {
		return wherePlan{}, nil, false
	}
	group, ok := arrowFixedColumn(plan.meta, plan.sel.GroupBy[0])
	if !ok || group.Type.Fixed || group.Type.Collation != "" || group.Type.Alias != "" ||
		!group.Type.Kind.isInteger() && group.Type.Kind != KindString {
		return wherePlan{}, nil, false
	}
	sum := aggs[0]
	if _, ok := exactJoinSum(sum); !ok || sum.WithinGroup || sum.Nulls != NullsUnspecified || sum.JSON != nil {
		return wherePlan{}, nil, false
	}
	measure, ok := arrowFixedColumn(plan.meta, sum.Args[0])
	if !ok || measure.Type.Kind != KindDecimal || !arrowFixedComparable(measure.Type) {
		return wherePlan{}, nil, false
	}
	for _, item := range plan.meta.join.items {
		if item.on != nil || item.kind != "" && item.kind != "INNER" && item.kind != "CROSS" {
			return wherePlan{}, nil, false
		}
	}
	recordGroupedMembershipAdmission(trace, groupedMembershipAggregateShape)
	var membership *Subquery
	var remaining []Expr
	for _, term := range conjuncts(arrowWherePredicate(wp), nil) {
		if member, ok := term.(*Subquery); ok && member.Kind == SubqueryIn && !member.Not &&
			!member.correlated && member.Width == 0 && !member.rowCompare &&
			member.semi == nil && exprEqual(member.X, plan.sel.GroupBy[0]) && membership == nil {
			membership = member
			continue
		}
		if containsSubquery(term) {
			return wherePlan{}, nil, false
		}
		remaining = append(remaining, term)
	}
	if membership == nil {
		return wherePlan{}, nil, false
	}
	recordGroupedMembershipAdmission(trace, groupedMembershipOperandMatch)
	if membership.plan == nil || len(membership.plan.items) != 1 {
		return wherePlan{}, nil, false
	}
	if membership.plan.items[0].typ != group.Type {
		recordGroupedMembershipAdmission(trace, groupedMembershipRHSTypeMismatch)
		return wherePlan{}, nil, false
	}
	if !isSimpleView(membership.plan) {
		return wherePlan{}, nil, false
	}
	rhs := membership.plan
	if _, ok := arrowComputeColumn(rhs.items[0].expr); !ok || rhs.setop != nil || rhs.recursive != nil ||
		len(rhs.sel.With) > 0 || len(rhs.order) > 0 || !rowLocalExpr(rhs.sel.Where) {
		return wherePlan{}, nil, false
	}
	return wherePlan{residual: andAll(remaining)}, membership, true
}

func (e *executor) arrowGroupedMembership(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	if os.Getenv("REDIS_ARROW_FILTER_NATIVE_GROUP_MEMBERSHIP") != "1" {
		return nil, false, nil
	}
	trace := groupedMembershipAdmissionFor(ctx, plan)
	recordGroupedMembershipAdmission(trace, groupedMembershipDriverEntry)
	private, membership, ok := bindArrowGroupedMembership(plan, wp, aggs, trace)
	if !ok {
		return nil, false, nil
	}
	recordGroupedMembershipAdmission(trace, groupedMembershipBound)
	if !e.publishedJoinSource(ctx, membership.plan.meta) || *membership.plan.meta.SnapshotRows > 4096 {
		return nil, false, nil
	}
	recordGroupedMembershipAdmission(trace, groupedMembershipPinnedRHS)
	sum := aggs[0]
	typ, err := inferType(sum, plan.meta.types(), nil)
	if err != nil {
		return nil, false, nil
	}
	// Obtain the exact RHS through the ordinary subquery path before
	// pushing the predicate past the join. An unsuccessful speculative
	// read leaves the original query to determine whether it needs the RHS.
	env := e.newEnv(ctx, plan.meta.types(), params)
	members, err := e.subqueryRows(ctx, membership, env)
	if err != nil {
		return nil, false, cancelled(ctx)
	}
	set := e.cachedInSet(membership, members)
	shape, sel := *plan, *plan.sel
	sel.Where = private.residual
	shape.sel = &sel
	recordGroupedMembershipAdmission(trace, groupedMembershipReadRHS)
	if trace != nil {
		ctx = context.WithValue(ctx, groupedMembershipAdmissionKey{}, trace)
	}
	partials, used, err := e.readProjectedRollupStates(ctx, &shape, private, sum, params)
	if !used || err != nil {
		return nil, used, err
	}
	out := make([]aggGroup, 0, len(partials))
	for _, partial := range partials {
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		env.row = partial.rep
		key, err := env.eval(membership.X)
		if err != nil {
			return nil, false, nil
		}
		if included, valid := truthy(set.eval(key, false)); !valid || !included {
			continue
		}
		value, err := partial.accs[0].result(env, typ)
		if err != nil {
			return nil, false, nil
		}
		out = append(out, aggGroup{rep: partial.rep, results: map[*Func]Value{sum: value}})
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.managedGroupedMembershipPlans.Add(1)
		metrics.managedGroupedMembershipGroupsRead.Add(int64(len(partials)))
		metrics.managedGroupedMembershipGroupsKept.Add(int64(len(out)))
	}
	return out, true, nil
}
