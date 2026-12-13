// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
)

// Count the four possible NULL patterns for the first FULL JOIN key.
// An outer row that is absent and a real NULL both satisfy IS NULL.
func (e *executor) positionalFullJoinNullSums(ctx context.Context, plan *selectPlan, aggs []*Func) ([]aggGroup, bool, error) {
	if os.Getenv("REDIS_POSITIONAL_FULL_JOIN_NULL_SUMS") != "1" || e.gpuRequested || e.retained != nil ||
		ctx.Value(retainedAllocationKey{}) != nil || plan.meta.join == nil || plan.sel.Where != nil ||
		len(plan.sel.GroupBy) != 0 || plan.grouping != nil || plan.windowed() || plan.having != nil ||
		len(plan.outerAggs) != 0 || len(aggs) == 0 || len(aggs) > 8 || len(aggregateRepresentativeNeed(plan, aggs)) != 0 {
		return nil, false, nil
	}
	source := bindPositionalFullJoin(plan.meta.join, false)
	if source == nil {
		return nil, false, nil
	}
	l, r := source.keys[0][0].slot, source.keys[1][0].slot
	fields := [2]string{source.sides[0].names[l], source.sides[1].names[r]}
	types := plan.meta.types()
	masks := make([]uint8, len(aggs))
	for i, agg := range aggs {
		mask, ok := bindFullJoinNullSum(agg, types, fields)
		if !ok {
			return nil, false, nil
		}
		masks[i] = mask
	}
	pairs, err := source.pairs(ctx)
	if err != nil || pairs == nil {
		return nil, err != nil, err
	}
	var counts [4]int64
	left, right := source.sides[0].rows, source.sides[1].rows
	for i, pair := range pairs {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, true, err
		}
		var mask uint8
		if pair.left < 0 || l >= len(left[pair.left]) || left[pair.left][l].Null {
			mask |= 1
		}
		if pair.right < 0 || r >= len(right[pair.right]) || right[pair.right][r].Null {
			mask |= 2
		}
		counts[mask]++
	}
	values := make(map[*Func]Value, len(aggs))
	for i, call := range aggs {
		value := nullValue(typeInt64)
		if len(pairs) != 0 {
			value = intValue(typeInt64, counts[masks[i]])
		}
		values[call] = value
	}
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.positionalFullJoinNullSumRows.Add(int64(len(pairs)))
	}
	return []aggGroup{{results: values}}, true, nil
}

func bindFullJoinNullSum(agg *Func, types map[string]ColType, fields [2]string) (uint8, bool) {
	if agg.Name != "SUM" || agg.Star || agg.Distinct || agg.Filter != nil ||
		len(agg.OrderBy) != 0 || agg.WithinGroup || len(agg.Args) != 1 {
		return 0, false
	}
	branch, ok := agg.Args[0].(*Case)
	if !ok || branch.Operand != nil || len(branch.Whens) != 1 {
		return 0, false
	}
	when := branch.Whens[0]
	for value, expr := range []Expr{branch.Else, when.Then} {
		v, ok := expr.(*Literal)
		if !ok || v.Unknown || v.V.Null || !v.V.T.Kind.isInteger() || v.V.I != int64(value) {
			return 0, false
		}
	}
	result, err := inferType(agg, types, nil)
	and, ok := when.When.(*Binary)
	if err != nil || result != typeInt64 || !ok || and.Op != "AND" || and.nested {
		return 0, false
	}
	var seen, mask uint8
	for _, term := range []Expr{and.L, and.R} {
		test, ok := term.(*IsNull)
		if !ok || test.field {
			return 0, false
		}
		col, ok := arrowComputeColumn(test.X)
		if !ok {
			return 0, false
		}
		for side, field := range fields {
			if col.Name == field {
				seen |= 1 << side
				if !test.Not {
					mask |= 1 << side
				}
			}
		}
	}
	return mask, seen == 3
}
