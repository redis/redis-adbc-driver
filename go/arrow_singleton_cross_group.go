// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strings"
)

type expandedSingletonGroupsKey struct{}

func (e *executor) arrowSingletonCrossGroupedJoin(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	if !e.managedSegmentStarAvailable(ctx) || !arrowReadOptimizationEnabled("REDIS_ARROW_SINGLETON_CROSS_GROUP") {
		return nil, false, nil
	}
	lower, calls, constants, ok := bindArrowSingletonCrossGroup(plan, wp, aggs)
	if !ok {
		if plan.meta.join != nil && len(plan.meta.join.items) == 3 && len(plan.sel.GroupBy) == 1 && plan.having != nil {
			traceArrowJoin(ctx, "singleton", "binding", "declined")
		}
		return nil, false, nil
	}
	traceArrowJoin(ctx, "singleton", "binding", "accepted")
	if os.Getenv("REDIS_ARROW_EXPANDED_SINGLETON_GROUPS") == "1" {
		ctx = context.WithValue(ctx, expandedSingletonGroupsKey{}, true)
	}
	groups, used, err := e.arrowSegmentTableJoin(ctx, lower, wp, calls, params)
	if err != nil || !used {
		traceArrowJoin(ctx, "singleton", "result", "unavailable")
		return nil, used, err
	}
	traceArrowJoin(ctx, "singleton", "result", "accepted")
	for _, group := range groups {
		for call, value := range constants {
			group.results[call] = value
		}
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.managedSingletonCrossPlans.Add(1)
	}
	return groups, true, nil
}

// A single materialized cross row preserves each input's multiplicity.
// A direct MIN or MAX of that row's value is constant for every nonempty
// group. Leave the original output and HAVING evaluation in the caller.
func bindArrowSingletonCrossGroup(plan *selectPlan, wp wherePlan, aggs []*Func) (*selectPlan, []*Func, map[*Func]Value, bool) {
	join := plan.meta.join
	if join == nil || len(join.items) < 3 || len(join.merged) != 0 || len(join.unseen) != 0 ||
		len(plan.sel.GroupBy) == 0 || plan.grouping != nil || len(plan.outerAggs) != 0 || plan.windowed() {
		return nil, nil, nil, false
	}
	last := len(join.items) - 1
	leaf := join.items[last]
	m := leaf.base
	if leaf.kind != "CROSS" || leaf.on != nil || leaf.nullable ||
		leaf.isolated || leaf.natural || len(leaf.using) != 0 || len(leaf.scopeRels) != 0 ||
		leaf.lateral != nil || len(leaf.pushed)+len(leaf.extra) != 0 ||
		!m.isMem || m.lazy != nil || m.view != nil || m.group != nil || m.join != nil || m.memLen() != 1 {
		return nil, nil, nil, false
	}
	readLeaf := func(expr Expr) bool {
		refs, _ := join.itemsOf(expr)
		return len(refs) > 0 && refs[len(refs)-1] == last
	}
	if readLeaf(plan.sel.Where) || readLeaf(arrowWherePredicate(wp)) {
		return nil, nil, nil, false
	}
	for _, expr := range plan.sel.GroupBy {
		if readLeaf(expr) {
			return nil, nil, nil, false
		}
	}
	for key := range aggregateRepresentativeNeed(plan, aggs) {
		if strings.HasPrefix(key, leaf.prefix) {
			return nil, nil, nil, false
		}
	}
	for _, item := range join.items[:last] {
		if readLeaf(item.on) || readLeaf(andAll(item.pushed)) || readLeaf(andAll(item.extra)) {
			return nil, nil, nil, false
		}
	}

	row := m.memRows()[0]
	var inputs []*Func
	constants := make(map[*Func]Value)
	for _, call := range aggs {
		if !readLeaf(call) {
			inputs = append(inputs, call)
			continue
		}
		if (call.Name != "MIN" && call.Name != "MAX") || call.Star || call.Distinct || call.Filter != nil ||
			len(call.Args) != 1 || len(call.OrderBy) != 0 || call.WithinGroup {
			return nil, nil, nil, false
		}
		column, ok := arrowFixedColumn(plan.meta, call.Args[0])
		if !ok || !strings.HasPrefix(column.Name, leaf.prefix) ||
			!column.Type.Kind.isInteger() && column.Type.Kind != KindDecimal {
			return nil, nil, nil, false
		}
		value, ok := row[strings.TrimPrefix(column.Name, leaf.prefix)]
		if !ok {
			return nil, nil, nil, false
		}
		constants[call] = value
	}
	if len(inputs) == 0 || len(constants) == 0 {
		return nil, nil, nil, false
	}
	joined, meta, lower := *join, *plan.meta, *plan
	joined.items, meta.join, lower.meta = join.items[:last], &joined, &meta
	return &lower, inputs, constants, true
}
