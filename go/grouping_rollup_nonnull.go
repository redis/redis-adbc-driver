// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
)

const projectedRepeatedRollupFactProbeOption = "REDIS_ARROW_PREFIX_ROLLUP_FACT_PROBE"

func canShareProjectedRollupSum(gp *groupingPlan, wp wherePlan) bool {
	if wp.none || wp.keys != nil || gp.base.meta.join == nil ||
		!gp.canReducePrefixRollup(gp.base.meta.types(), nil) {
		return false
	}
	for _, item := range gp.base.meta.join.items {
		if item.kind != "" && item.kind != "INNER" && item.kind != "CROSS" {
			return false
		}
	}
	sum := gp.aggs[0]
	for _, aggregate := range gp.aggs {
		fn := aggregate.fn
		if _, ok := exactJoinSum(fn); !ok || fn.WithinGroup || fn.Nulls != NullsUnspecified || fn.JSON != nil ||
			aggregate.typ != sum.typ || !exprEqual(fn.Args[0], sum.fn.Args[0]) {
			return false
		}
	}
	measure, ok := arrowFixedColumn(gp.base.meta, sum.fn.Args[0])
	if !ok || measure.Encoding != "" || !arrowFixedComparable(measure.Type) || measure.Type.Kind == KindDate {
		return false
	}
	return true
}

// The native join groups by every deepest rollup key. It may admit a
// text key's IS NOT NULL after the deepest reduction, since every row
// in that group has the same nullness. Keep the public predicate intact
// and move only this term for the private native scan.
func bindProjectedRollupNonNull(gp *groupingPlan, wp wherePlan) (wherePlan, int, bool) {
	if len(gp.aggs) > 1 && os.Getenv("REDIS_ARROW_PREFIX_ROLLUP_REUSE_SUM") != "1" ||
		!canShareProjectedRollupSum(gp, wp) {
		return wherePlan{}, 0, false
	}
	exclusion := -1
	var remaining []Expr
	if predicate := arrowWherePredicate(wp); predicate != nil {
		for _, term := range conjuncts(predicate, nil) {
			if x, ok := term.(*IsNull); ok && x.Not && !x.field && exclusion < 0 {
				for i, slot := range gp.slots {
					if slot.typ.Kind != KindString || slot.typ.Fixed || slot.typ.Collation != "" ||
						!exprEqual(slot.expr, x.X) {
						continue
					}
					exclusion = i
					break
				}
				if exclusion >= 0 {
					continue
				}
			}
			remaining = append(remaining, term)
		}
	}
	if exclusion < 0 {
		return wherePlan{}, 0, false
	}
	return wherePlan{residual: andAll(remaining)}, exclusion, true
}

func (e *executor) reduceProjectedPrefixRollupNonNull(ctx context.Context, gp *groupingPlan, wp wherePlan,
	params []Value,
) ([]map[string]Value, bool, error) {
	private, exclusion, ok := bindProjectedRollupNonNull(gp, wp)
	if !ok {
		return nil, false, nil
	}
	return e.reduceProjectedPrefixRollupSharedSum(ctx, gp, private, exclusion, params)
}

func (e *executor) reduceProjectedPrefixRollupSharedSum(ctx context.Context, gp *groupingPlan, wp wherePlan, exclusion int,
	params []Value,
) ([]map[string]Value, bool, error) {
	// The SELECT output and its window can use separate parsed instances of
	// the same exact direct SUM. The private grouped read needs one state.
	shared := *gp
	shared.aggs = shared.aggs[:1]
	plan := shared.setPlan(shared.sets[0], nil)
	if exclusion >= 0 {
		plan.sel.Where = wp.residual
	}
	factProbe := exclusion < 0 && len(gp.aggs) > 1 && os.Getenv(projectedRepeatedRollupFactProbeOption) == "1"
	partials, used, err := e.readProjectedRollupStates(ctx, plan, wp, gp.aggs[0].fn, params, factProbe)
	if !used || err != nil {
		return nil, used, err
	}
	trace, _ := ctx.Value(repeatedPrefixAdmissionKey{}).(*arrowHashScanMetrics)
	recordRepeatedPrefixAdmission(trace, repeatedPrefixNativeCapture)
	groups, excluded, ok, err := projectedSharedRollupGroups(ctx, &shared, partials, exclusion)
	if err != nil || !ok {
		return nil, ok, err
	}
	recordRepeatedPrefixAdmission(trace, repeatedPrefixTypedGroups)
	rows, err := finishPrefixRollup(ctx, &shared, e.newEnv(ctx, gp.base.meta.types(), params), groups)
	if sqlState(err) == stateNumericRange {
		recordRepeatedPrefixAdmission(trace, repeatedPrefixNumericRefusal)
		// The ordinary path owns a surviving checked overflow.
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	recordRepeatedPrefixAdmission(trace, repeatedPrefixFinalRows)
	if len(gp.aggs) > 1 {
		for _, row := range rows {
			value := row[shared.aggs[0].name]
			for _, aggregate := range gp.aggs[1:] {
				row[aggregate.name] = value
			}
		}
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		if exclusion >= 0 {
			metrics.managedNonNullPrefixRollups.Add(1)
			metrics.managedNonNullPrefixRollupExcludedGroups.Add(excluded)
		} else {
			metrics.managedRepeatedPrefixRollups.Add(1)
			metrics.managedRepeatedPrefixRollupGroups.Add(int64(len(groups)))
		}
	}
	return rows, true, nil
}

func projectedSharedRollupGroups(ctx context.Context, gp *groupingPlan, partials []*arrowFixedGroupState,
	exclusion int,
) ([]*rollupGroup, int64, bool, error) {
	groups := make([]*rollupGroup, 0, len(partials))
	var excluded int64
	for _, partial := range partials {
		if err := cancelled(ctx); err != nil {
			return nil, 0, true, err
		}
		if exclusion >= 0 {
			key, exists := partial.rep[gp.slots[exclusion].name]
			if !exists || key.T != gp.slots[exclusion].typ {
				return nil, 0, false, nil
			}
			if key.Null {
				excluded++
				continue
			}
		}
		if len(partial.accs) != 1 || partial.accs[0] == nil || partial.accs[0].sum == nil {
			return nil, 0, false, nil
		}
		keys := make([]Value, len(gp.slots))
		for i, slot := range gp.slots {
			v, exists := partial.rep[slot.name]
			if !exists || v.T != slot.typ {
				return nil, 0, false, nil
			}
			keys[i] = v
		}
		groups = append(groups, &rollupGroup{keys: keys, accs: []accumulator{*partial.accs[0]}})
	}
	return groups, excluded, true, nil
}
