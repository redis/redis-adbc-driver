// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
)

const (
	arrowTableJoinGroupMembershipCommand = "ARROW.SEGMENT.TABLEJOIN.PLAN.V18"
	arrowNativeGroupedMembershipOption   = "REDIS_ARROW_NATIVE_GROUP_MEMBERSHIP"
	arrowNativeGroupedMembershipPages    = 32
	arrowNativeGroupedMembershipRows     = 65536
	arrowNativeGroupedMembershipBytes    = 16 << 20
)

type arrowGroupMembershipProgram struct {
	Field     int      `json:"field"`
	RHSKey    string   `json:"rhs_key"`
	RHSFilter string   `json:"rhs_filter"`
	Values    []string `json:"values"`
	Pages     int      `json:"pages"`
}

type arrowNativeGroupMembership struct {
	program arrowGroupMembershipProgram
	keys    []string
	rows    int64
}

func bindNativeGroupMembershipFilter(rhs *selectPlan) (columnMeta, columnMeta, []string, bool) {
	key, ok := arrowFixedColumn(rhs.meta, rhs.items[0].expr)
	if !ok || !key.Type.Kind.isInteger() || key.Type.Fixed || key.Type.Collation != "" || key.Encoding != "" {
		return columnMeta{}, columnMeta{}, nil, false
	}
	filter, predicate, ok := bindArrowMultiJoinText(rhs.meta, rhs.sel.Where, true)
	if !ok || filter.Encoding != "" || predicate.Op != "eq" && predicate.Op != "in" {
		return columnMeta{}, columnMeta{}, nil, false
	}
	values := predicate.Values
	if predicate.Op == "eq" {
		values = []string{*predicate.Value}
	}
	slices.Sort(values)
	values = slices.Compact(values)
	if len(values) > 8 {
		return columnMeta{}, columnMeta{}, nil, false
	}
	return key, filter, values, true
}

func (e *executor) nativeGroupMembership(ctx context.Context, rhs *selectPlan) (*arrowNativeGroupMembership, error) {
	direct, ok := e.store.client.(*directRedisClient)
	if !ok || !direct.segmentJoinGroupMembership || e.store.restrictedReader ||
		!arrowProfileOptimization(ctx, arrowNativeGroupedMembershipOption) {
		return nil, nil
	}
	key, filter, values, ok := bindNativeGroupMembershipFilter(rhs)
	m := rhs.meta
	if !ok || !e.scalarCohortSource(ctx, m) || m.SnapshotOverlay || len(m.SnapshotSegments) != 0 ||
		m.SnapshotArrow == nil || m.SnapshotArrow.Data != snapshotDataID(m.prefix()) ||
		*m.SnapshotRows < 1 || *m.SnapshotRows > arrowNativeGroupedMembershipRows {
		return nil, nil
	}
	projection := m.SnapshotArrow
	scale, found := projection.columnScale(key.field())
	if !found || scale != 0 || !projection.Strings[filter.field()] ||
		len(projection.Pages) > arrowNativeGroupedMembershipPages {
		return nil, nil
	}
	pages, err := projection.allPages(*m.SnapshotRows)
	if err != nil {
		return nil, err
	}
	var bytes int64
	keys := make([]string, len(pages))
	for i, page := range pages {
		size := projection.Pages[page].IPCBytes
		if size <= 0 {
			return nil, nil
		}
		bytes += int64(size)
		keys[i] = arrowSegmentKey(m.prefix(), page)
	}
	if bytes > arrowNativeGroupedMembershipBytes {
		return nil, nil
	}
	return &arrowNativeGroupMembership{
		program: arrowGroupMembershipProgram{
			RHSKey: key.field(), RHSFilter: filter.field(), Values: values, Pages: len(pages),
		},
		keys: keys,
		rows: *m.SnapshotRows,
	}, nil
}

// A positive uncorrelated IN on the only grouping key has one truth value
// per group. For a direct exact SUM, filter raw native groups before any
// checked result conversion.
func bindArrowGroupedMembership(plan *selectPlan, wp wherePlan, aggs []*Func) (wherePlan, *Subquery, bool) {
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
	if membership == nil || membership.plan == nil || len(membership.plan.items) != 1 ||
		membership.plan.items[0].typ != group.Type || !isSimpleView(membership.plan) {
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
	if !arrowProfileOptimization(ctx, "REDIS_ARROW_FILTER_NATIVE_GROUP_MEMBERSHIP") {
		return nil, false, nil
	}
	private, membership, ok := bindArrowGroupedMembership(plan, wp, aggs)
	if !ok || !e.publishedJoinSource(ctx, membership.plan.meta) {
		return nil, false, nil
	}
	sum := aggs[0]
	typ, err := inferType(sum, plan.meta.types(), nil)
	if err != nil {
		return nil, false, nil
	}
	shape, sel := *plan, *plan.sel
	sel.Where = private.residual
	shape.sel = &sel
	var partials []*arrowFixedGroupState
	var used bool
	native, err := e.nativeGroupMembership(ctx, membership.plan)
	if err != nil {
		return nil, true, err
	}
	if native != nil {
		capture := projectedRollupStates{plan: &shape, membership: native}
		_, used, err = e.arrowSegmentTableJoin(context.WithValue(ctx, projectedRollupStatesKey{}, &capture),
			&shape, private, aggs, params)
		if err != nil {
			return nil, used, err
		}
		partials = capture.groups
	}

	env := e.newEnv(ctx, plan.meta.types(), params)
	var set *inSet
	if !used {
		if *membership.plan.meta.SnapshotRows > 4096 {
			return nil, false, nil
		}
		// The prior path remains available for unsupported native shapes
		// and older modules. An unsuccessful speculative RHS read leaves
		// ordinary execution to determine whether it needs the RHS.
		members, readErr := e.subqueryRows(ctx, membership, env)
		if readErr != nil {
			return nil, false, cancelled(ctx)
		}
		set = e.cachedInSet(membership, members)
		partials, used, err = e.readProjectedRollupStates(ctx, &shape, private, sum, params, false)
		if !used || err != nil {
			return nil, used, err
		}
	}
	out := make([]aggGroup, 0, len(partials))
	for _, partial := range partials {
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		env.row = partial.rep
		if set != nil {
			key, err := env.eval(membership.X)
			if err != nil {
				return nil, false, nil
			}
			if included, valid := truthy(set.eval(key, false)); !valid || !included {
				continue
			}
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
