// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
)

var errProjectedExistsRows = errors.New("projected EXISTS candidate limit exceeded")

type groupedProjectedExistsBinding struct {
	witness semiWitnessPlan
	bounds  []Expr
	key     string
	group   columnMeta
	compact bool
}

func (e *executor) bindGroupedProjectedExists(ctx context.Context, plan *selectPlan, aggs []*Func) *groupedProjectedExistsBinding {
	meta := plan.meta
	if !managedSegmentReadsAllowed(ctx) || !arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_KEY_WITNESS") ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_GROUPED_PROJECTED_EXISTS") ||
		meta == nil || !e.scalarCohortSource(ctx, meta) || meta.SnapshotOverlay || len(meta.SnapshotSegments) != 0 ||
		len(plan.sel.GroupBy) != 1 || plan.grouping != nil || len(plan.outerAggs) != 0 || len(aggs) != 1 {
		return nil
	}
	direct, ok := e.store.client.(*directRedisClient)
	if !ok || !e.store.arrowFeatureAvailable(arrowFeatureSegments) {
		return nil
	}
	compact := direct.segmentCompactKeyWitness && arrowReadOptimizationEnabled("REDIS_ARROW_COMPACT_KEY_WITNESS")
	if !compact && !direct.segmentKeyWitness {
		return nil
	}
	count := aggs[0]
	group, grouped := arrowFixedColumn(meta, plan.sel.GroupBy[0])
	if !grouped || count.Name != "COUNT" || !count.Star || count.Distinct ||
		count.Filter != nil || len(count.OrderBy) != 0 || count.WithinGroup {
		return nil
	}

	var exists *Subquery
	var rangeTerms []Expr
	for _, term := range conjuncts(plan.sel.Where, nil) {
		if sq, subquery := term.(*Subquery); subquery && exists == nil && !sq.Not && sq.semi != nil {
			exists = sq
		} else {
			rangeTerms = append(rangeTerms, term)
		}
	}
	if exists == nil || !projectedExistsRange(meta, rangeTerms) {
		return nil
	}
	witness, ok := e.bindProjectedSemiWitness(ctx, exists, true)
	if !ok {
		return nil
	}
	key := exists.semi.outer[0]
	if key.up != 0 {
		return nil
	}
	for name := range aggregateRepresentativeNeed(plan, aggs) {
		if name != key.name && name != group.Name {
			return nil
		}
	}
	return &groupedProjectedExistsBinding{witness: witness, bounds: rangeTerms, key: key.name, group: group, compact: compact}
}

// A selective outer range can collect all requested keys in one bounded
// pass. The module checks the inner column comparison on its projection,
// so grouping reads qualifying outer rows without fetching their inner HASHes.
func (e *executor) arrowGroupedProjectedExists(ctx context.Context, plan *selectPlan, aggs []*Func,
	params []Value, nativeAttempted bool,
) ([]aggGroup, bool, error) {
	bound := e.bindGroupedProjectedExists(ctx, plan, aggs)
	if bound == nil {
		return nil, false, nil
	}
	meta := plan.meta
	witness, key, group, count := bound.witness, bound.key, bound.group, aggs[0]
	exists := witness.sq
	rangeWhere := andAll(bound.bounds)
	if !nativeAttempted {
		if groups, used, err := e.arrowNativePositiveExists(ctx, plan, witness, rangeWhere, key, aggs, params); used || err != nil {
			return groups, used, err
		}
	}
	direct := e.store.client.(*directRedisClient)

	where, err := e.planWhere(ctx, rangeWhere, meta, params)
	if err != nil {
		return nil, false, nil
	}
	if where.none {
		return nil, true, nil
	}
	if where.query == "*" {
		return nil, false, nil
	}
	need := map[string]bool{key: true, group.Name: true}
	var rows []map[string]Value
	err = e.scanPages(ctx, scanRequest{meta: meta, where: where, need: need}, params,
		func(page []map[string]Value) error {
			if len(page) > arrowSemiWitnessMaxKeys-len(rows) {
				return errProjectedExistsRows
			}
			rows = append(rows, page...)
			return nil
		})
	if err == errProjectedExistsRows {
		return nil, false, nil
	}
	if err != nil || len(rows) == 0 {
		return nil, true, err
	}
	value := func(i int, name string) Value { return rows[i][name] }
	if !e.readProjectedSemiWitnesses(ctx, []semiWitnessPlan{witness}, len(rows), value, bound.compact, direct.segmentKeyWitness) {
		return nil, false, nil
	}

	state := e.semiJoinState(ctx, exists)
	witnesses := state.projectedWitness
	// This reader consumes the fetched witness set directly. It does not
	// replace ordinary semi-join residual evaluation on later scans.
	state.projectedWitness = nil
	e.diagnostics.setPhase("arrow_grouped_projected_exists")
	positions := make(map[string]int)
	var out []aggGroup
	for _, row := range rows {
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		id := row[key]
		if id.Null {
			continue
		}
		if _, matched := witnesses.ranges[id.I]; !matched {
			continue
		}
		k := rowKey([]Value{row[group.Name]})
		pos, found := positions[k]
		if !found {
			pos = len(out)
			positions[k] = pos
			out = append(out, aggGroup{rep: row, results: map[*Func]Value{count: intValue(typeInt64, 1)}})
		} else {
			out[pos].results[count] = intValue(typeInt64, out[pos].results[count].I+1)
		}
	}
	return out, true, nil
}

// Only use opposing constant bounds on one indexed date column. This keeps
// the pre-scan selective and avoids evaluating correlated or volatile terms
// before the ordinary residual would evaluate them.
func projectedExistsRange(meta *tableMeta, terms []Expr) bool {
	if len(terms) != 2 {
		return false
	}
	var field string
	var lower, upper bool
	for _, term := range terms {
		ref, op, rhs, ok := comparison(term)
		if !ok {
			return false
		}
		col, ok := arrowFixedColumn(meta, ref)
		if !ok || !col.Indexed || col.Type.Kind != KindDate || field != "" && col.Name != field {
			return false
		}
		field = col.Name
		switch x := rhs.(type) {
		case *Literal, *Param:
		case *Cast:
			if _, literal := x.X.(*Literal); !literal {
				return false
			}
		default:
			return false
		}
		switch op {
		case "<", "<=":
			upper = true
		case ">", ">=":
			lower = true
		default:
			return false
		}
	}
	return lower && upper
}
