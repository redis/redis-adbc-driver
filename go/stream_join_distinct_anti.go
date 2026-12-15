// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"slices"
	"strings"
)

type streamedDistinctAntiKey struct{}
type projectedDistinctAntiKey struct{}

var errStreamedDistinctKeyLimit = errors.New("streamed distinct join key limit exceeded")

const streamedDistinctKeyLimit = 64 * 1024

// A grouped integer COUNT(DISTINCT) can consume a qualified join directly.
// A bounded single-column NOT IN supplies exact exclusions for the sink;
// the sink retains only representative group values and distinct integers.
func (e *executor) streamJoinedDistinctAnti(ctx context.Context, plan *selectPlan, aggs []*Func,
	params []Value,
) ([]aggGroup, bool, error) {
	jp := plan.meta.join
	if jp == nil || !managedSegmentReadsAllowed(ctx) ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_STREAMED_DISTINCT_ANTI") ||
		plan.grouping != nil || len(plan.outerAggs) != 0 || len(plan.sel.GroupBy) == 0 || len(aggs) != 1 {
		return nil, false, nil
	}
	count := aggs[0]
	if count.Name != "COUNT" || !count.Distinct || count.Star || len(count.Args) != 1 ||
		count.Filter != nil || len(count.OrderBy) != 0 || count.WithinGroup {
		return nil, false, nil
	}
	key, ok := arrowFixedColumn(plan.meta, count.Args[0])
	if !ok || !key.Type.Kind.isInteger() {
		return nil, false, nil
	}
	types := plan.meta.types()
	for _, item := range jp.items {
		if item.kind != "" && item.kind != "INNER" && item.kind != "CROSS" ||
			item.nullable || !e.scalarCohortSource(ctx, item.base) || !starPurePredicate(item.on, types) {
			return nil, false, nil
		}
	}
	columns := make([]columnMeta, 0, len(plan.sel.GroupBy))
	need := map[string]bool{key.Name: true}
	for _, expr := range plan.sel.GroupBy {
		c, ok := arrowFixedColumn(plan.meta, expr)
		if !ok || !snowflakeKeyType(c.Type) || c.Type.Fixed {
			return nil, false, nil
		}
		columns = append(columns, c)
		need[c.Name] = true
	}
	for name := range aggregateRepresentativeNeed(plan, aggs) {
		if !need[name] {
			return nil, false, nil
		}
	}

	var anti *Subquery
	var terms []Expr
	for _, part := range conjuncts(plan.sel.Where, nil) {
		if sq, ok := part.(*Subquery); ok && anti == nil {
			anti = sq
			continue
		}
		if !starPurePredicate(part, types) {
			if _, _, _, ok := bindArrowSegmentLike(plan.meta, part); !ok {
				return nil, false, nil
			}
		}
		terms = append(terms, part)
	}
	if anti == nil || anti.Kind != SubqueryIn || !anti.Not || anti.correlated || anti.plan == nil ||
		!isSimpleView(anti.plan) || !e.scalarCohortSource(ctx, anti.plan.meta) ||
		len(anti.plan.items) != 1 || !sameEqClass(anti.plan.items[0].typ, key.Type) ||
		len(anti.plan.order) != 0 || hasVolatile(anti.plan.sel.Where) || containsSubquery(anti.plan.sel.Where) {
		return nil, false, nil
	}
	if _, ok := arrowFixedColumn(anti.plan.meta, anti.plan.items[0].expr); !ok {
		return nil, false, nil
	}
	ref, ok := arrowComputeColumn(anti.X)
	if !ok || ref.Name != key.Name {
		return nil, false, nil
	}
	rows, err := e.subqueryRows(ctx, anti, e.newEnv(ctx, types, params))
	if err != nil {
		return nil, false, nil
	}
	blocked := make(map[int64]bool)
	for _, row := range rows {
		if len(row) != 1 {
			return nil, false, nil
		}
		value := row[0]
		if value.Null {
			return nil, true, nil // no input can satisfy NOT IN containing NULL
		}
		if !value.T.Kind.isInteger() {
			return nil, false, nil
		}
		if !blocked[value.I] {
			if len(blocked) == 32 {
				return nil, false, nil
			}
			blocked[value.I] = true
		}
	}

	where := andAll(terms)
	projection := e.projectedDistinctAntiPlan(ctx, plan, key, columns)
	if compact := bindCompactDistinctAnti(ctx, projection, columns, key, blocked, count); compact != nil {
		if finish, _ := ctx.Value(compactDistinctAntiFinishKey{}).(*compactDistinctAntiFinish); finish != nil && finish.plan == plan {
			compact.finish = finish
		}
		groups, used, err := e.readProjectedDistinctAntiGroups(ctx, projection, where, params, compact)
		if used || err != nil {
			return groups, used, err
		}
		// Both native consumers use the same join program. Do not send it
		// again after a native refusal.
		projection = nil
	}
	type distinctGroup struct {
		rep  map[string]Value
		keys map[int64]struct{}
	}
	groups := map[string]*distinctGroup{}
	var order []*distinctGroup
	totalKeys := 0
	consume := func(row map[string]Value) error {
		value, err := rowValue(row, types, key.Name)
		if err != nil {
			return err
		}
		if len(blocked) != 0 && (value.Null || blocked[value.I]) {
			return nil
		}
		var groupKey strings.Builder
		for _, col := range columns {
			v, found := row[col.Name]
			if !found {
				v = nullValue(col.Type)
			}
			writeKey(&groupKey, v)
		}
		g := groups[groupKey.String()]
		if g == nil {
			if len(groups) == streamedDistinctKeyLimit {
				return errStreamedDistinctKeyLimit
			}
			g = &distinctGroup{rep: aggregateRepresentativeCopy(row, need), keys: map[int64]struct{}{}}
			groups[groupKey.String()] = g
			order = append(order, g)
		}
		if !value.Null {
			if _, found := g.keys[value.I]; !found {
				if totalKeys == streamedDistinctKeyLimit {
					return errStreamedDistinctKeyLimit
				}
				totalKeys++
				g.keys[value.I] = struct{}{}
			}
		}
		return nil
	}
	partials, used, err := e.readProjectedDistinctAntiGroups(ctx, projection, where, params, nil)
	if used && err == nil {
		for _, partial := range partials {
			if err = consume(partial.rep); err != nil {
				break
			}
		}
	}
	if !used && err == nil {
		// Remove the original subquery from filters captured during planning.
		// Checking it in the sink preserves fact membership filtering.
		joined := *jp
		joined.items = make([]*joinItem, len(jp.items))
		for i, item := range jp.items {
			clone := *item
			joined.items[i] = &clone
		}
		joined.planPushdown(ctx, where)
		ctx = context.WithValue(ctx, streamedDistinctAntiKey{}, true)
		used, err = e.streamJoin(ctx, &joined, need, where, params, true, nil, consume)
	}
	if !used || errors.Is(err, errStreamedDistinctKeyLimit) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	out := make([]aggGroup, 0, len(order))
	for _, g := range order {
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		out = append(out, aggGroup{rep: g.rep, results: map[*Func]Value{count: intValue(typeInt64, int64(len(g.keys)))}})
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.streamedDistinctKeys.Add(int64(totalKeys))
	}
	return out, true, nil
}

// The grouped native join can return a single tuple per distinct supplier
// and group. The driver keeps the ordinary NULL-aware NOT IN and COUNT rules.
func (e *executor) projectedDistinctAntiPlan(ctx context.Context, plan *selectPlan, key columnMeta, columns []columnMeta) *selectPlan {
	if !arrowProfileOptimization(ctx, "REDIS_ARROW_PROJECTED_DISTINCT_ANTI") || len(columns) > 3 ||
		len(plan.meta.join.items) != 2 || !e.managedSegmentStarAvailable(ctx) ||
		!e.store.client.(*directRedisClient).segmentJoinIntegerSets ||
		slices.ContainsFunc(columns, func(col columnMeta) bool { return col.Name == key.Name }) {
		return nil
	}
	groupBy := append(slices.Clone(plan.sel.GroupBy), &ColumnRef{Name: key.Name})
	return &selectPlan{meta: plan.meta, sel: &SelectStmt{GroupBy: groupBy}}
}

func (e *executor) readProjectedDistinctAntiGroups(ctx context.Context, projection *selectPlan, where Expr,
	params []Value, compact *compactDistinctAntiCapture,
) ([]aggGroup, bool, error) {
	if projection == nil {
		return nil, false, nil
	}
	ctx = context.WithValue(ctx, projectedDistinctAntiKey{}, true)
	if compact != nil {
		ctx = context.WithValue(ctx, compactDistinctAntiContextKey{}, compact)
	}
	grouped, used, err := e.arrowSegmentTableJoin(ctx, projection, wherePlan{residual: where},
		[]*Func{{Name: "COUNT", Star: true}}, params)
	if compact == nil && used && err == nil {
		if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
			m.projectedDistinctAntiGroups.Add(int64(len(grouped)))
		}
	}
	return grouped, used, err
}
