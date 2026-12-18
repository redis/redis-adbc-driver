// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"

	"github.com/apache/arrow-adbc/go/adbc"
)

// Count duplicate inner-join rows by their final group and witness operands.
// Every row within a partial group then has identical EXISTS answers.
// Evaluate these predicates before adding the group's exact multiplicity.
func (e *executor) arrowWitnessGroupedOuterJoin(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, params []Value) ([]aggGroup, bool, error) {
	jp := plan.meta.join
	if jp == nil || len(jp.items) < 2 || plan.grouping != nil || len(plan.sel.GroupBy) != 1 ||
		len(plan.outerAggs) != 0 || plan.windowed() || wp.none || wp.keys != nil ||
		len(aggs) != 1 || !aggs[0].Star || aggs[0].Name != "COUNT" || !directScalarAggregateInputs(aggs) ||
		e.store == nil || !e.store.arrowFeatureAvailable(arrowFeatureSegments) || !managedSegmentReadsAllowed(ctx) ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_GROUP_WITNESS_OUTER") ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_KEY_WITNESS") {
		return nil, false, nil
	}
	direct, ok := e.store.client.(*directRedisClient)
	if !ok || !direct.segmentKeyWitness || !direct.segmentTableJoin {
		return nil, false, nil
	}
	types := plan.meta.types()
	for _, item := range jp.items {
		if item.kind != "" && item.kind != "INNER" && item.kind != "CROSS" ||
			!snowflakePurePredicate(item.on, types) {
			return nil, false, nil
		}
	}
	group, ok := arrowFixedColumn(plan.meta, plan.sel.GroupBy[0])
	if !ok || group.Type.Fixed || group.Type.Collation != "" {
		return nil, false, nil
	}
	var where, predicates []Expr
	var witnesses []*Subquery
	groups := []Expr{plan.sel.GroupBy[0]}
	seen := map[string]bool{group.Name: true}
	for _, term := range conjuncts(arrowWherePredicate(wp), nil) {
		probe := term
		if not, ok := term.(*Unary); ok && not.Op == "NOT" {
			probe = not.X
		}
		sq, ok := probe.(*Subquery)
		if !ok {
			if !snowflakePurePredicate(term, types) {
				return nil, false, nil
			}
			where = append(where, term)
			continue
		}
		if sq.semi == nil || len(witnesses) == arrowSemiWitnessMaxMembers {
			return nil, false, nil
		}
		if _, ok := e.bindProjectedSemiWitness(ctx, sq, false); !ok {
			return nil, false, nil
		}
		for _, ref := range [...]outerRef{sq.semi.outer[0], sq.semi.resid[0].outer} {
			if ref.up != 0 || !types[ref.name].Kind.isInteger() {
				return nil, false, nil
			}
			if !seen[ref.name] {
				groups = append(groups, &ColumnRef{Name: ref.name})
				seen[ref.name] = true
			}
		}
		predicates = append(predicates, term)
		witnesses = append(witnesses, sq)
	}
	if len(witnesses) == 0 || len(groups) > 4 {
		return nil, false, nil
	}
	// The plan's extra columns also include correlations in WHERE. They
	// remain available in partial groups. Final expressions can only read
	// the original group key or the exact merged count.
	correlated := func(expr Expr) bool {
		return exprContains(expr, func(node Expr) bool {
			sq, ok := node.(*Subquery)
			return ok && sq.correlated
		})
	}
	if correlated(plan.having) {
		return nil, false, nil
	}
	for _, item := range plan.items {
		if correlated(item.expr) {
			return nil, false, nil
		}
	}
	for _, item := range plan.order {
		if correlated(item.expr) {
			return nil, false, nil
		}
	}
	output := *plan
	output.extraNeed = nil
	for col := range aggregateRepresentativeNeed(&output, aggs) {
		if col != group.Name {
			return nil, false, nil
		}
	}
	if direct.segmentJoinWitness {
		if native, ok := e.bindNativeWitnessPair(ctx, predicates); ok {
			selectCopy := *plan.sel
			selectCopy.Where = andAll(where)
			output.sel = &selectCopy
			groups, used, err := e.arrowSegmentTableJoinGroups(ctx, &output,
				wherePlan{residual: selectCopy.Where}, aggs, params, nil, nil, nil, native)
			if used || err != nil {
				return groups, used, err
			}
		}
	}
	partial := *plan
	selectCopy := *plan.sel
	selectCopy.GroupBy = groups
	selectCopy.Where = andAll(where)
	partial.sel = &selectCopy
	partialWhere := wherePlan{residual: selectCopy.Where}
	var states []aggGroup
	var projected map[*Subquery]bool
	if arrowReadOptimizationEnabled("REDIS_ARROW_COMPACT_WITNESS_COUNTS") {
		var compact arrowWitnessCountGroups
		_, used, err := e.arrowSegmentTableJoinGroups(ctx, &partial, partialWhere, aggs, params, nil, nil, &compact, nil)
		if err != nil {
			return nil, used, err
		}
		if used {
			if len(compact.rows) == 0 {
				return nil, true, nil
			}
			projected = e.projectedSemiWitnessValues(ctx, witnesses, len(compact.rows), compact.value)
			if err := cancelled(ctx); err != nil {
				return nil, true, err
			}
			all := true
			for _, sq := range witnesses {
				all = all && projected[sq]
			}
			if all {
				final, represented, err := compact.finish(ctx, env, andAll(predicates), aggs[0])
				if err == nil {
					recordWitnessOuterCounts(ctx, len(compact.rows), represented, true)
				}
				return final, true, err
			}
			// Preserve the original per-predicate fallback without sending
			// the already consumed outer join to Redis a second time.
			states = compact.materialize(aggs[0])
		} else if compact.positions != nil {
			// Once an eligible module read declines, let the enclosing
			// executor choose its normal fallback instead of repeating it.
			return nil, false, nil
		}
	}
	if states == nil {
		var used bool
		var err error
		states, used, err = e.arrowSegmentTableJoin(ctx, &partial, partialWhere, aggs, params)
		if err != nil || !used || len(states) == 0 {
			return states, used, err
		}
	}

	rows := make([]map[string]Value, len(states))
	for i := range states {
		rows[i] = states[i].rep
	}
	if projected == nil {
		projected = e.projectedSemiWitnesses(ctx, witnesses, rows)
	}
	for _, sq := range witnesses {
		if !projected[sq] {
			e.wholeBuildByCost(ctx, sq, rows, types)
		}
	}
	residual := andAll(predicates)
	positions := make(map[string]int)
	final := make([]aggGroup, 0)
	var represented int64
	for i, state := range states {
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		if i%semiProbePage == 0 {
			for _, sq := range witnesses {
				if !projected[sq] {
					e.probeSemiJoin(ctx, sq, rows[i:min(i+semiProbePage, len(rows))], types)
				}
			}
		}
		multiplicity := state.results[aggs[0]].I
		if multiplicity < 1 || represented > math.MaxInt64-multiplicity {
			return nil, true, errorf(adbc.StatusInvalidData, "invalid Arrow witness outer multiplicity")
		}
		represented += multiplicity
		env.row = state.rep
		selected, err := env.eval(residual)
		if err != nil {
			return nil, true, invalidArg(err)
		}
		if matches, valid := truthy(selected); !valid || !matches {
			continue
		}
		key := rowKey([]Value{state.rep[group.Name]})
		j, found := positions[key]
		if !found {
			positions[key] = len(final)
			final = append(final, state)
			continue
		}
		results := final[j].results
		results[aggs[0]] = intValue(typeInt64, results[aggs[0]].I+multiplicity)
	}
	recordWitnessOuterCounts(ctx, len(states), represented, false)
	return final, true, nil
}

func recordWitnessOuterCounts(ctx context.Context, groups int, represented int64, compact bool) {
	if metrics, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		metrics.segmentWitnessOuterGroups.Add(int64(groups))
		metrics.segmentWitnessOuterRows.Add(represented)
		if compact {
			metrics.compactWitnessCountRows.Add(int64(groups))
		}
	}
}
