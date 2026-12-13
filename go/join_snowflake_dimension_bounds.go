// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"maps"
	"slices"
)

// A child row can satisfy a tree equality only inside the parent key's
// range. Install a necessary child filter while constructing the branches.
// The pinned projection bounds are exact even if it has not read either
// input. Keep every original join comparison and row multiplicity.
func (e *executor) projectedSnowflakeDimensionBounds(
	ctx context.Context, jp *joinPlan, shape *starShape, parent []int, edges []snowflakeEdge, outer map[int]bool,
) map[int][]Expr {
	if !arrowReadOptimizationEnabled("REDIS_ARROW_SNOWFLAKE_DIMENSION_BOUNDS") ||
		!e.arrowIndexCandidatesAvailable(ctx) || !managedSegmentReadsAllowed(ctx) {
		return nil
	}
	// Narrowing a child can steer join order or prove a branch empty before
	// another input is read. Keep the existing plan if any pushed input
	// expression can fail in that input's original evaluation order.
	for item, filters := range shape.filters {
		types := jp.items[item].view().types()
		if slices.ContainsFunc(filters, func(expr Expr) bool {
			return !snowflakePurePredicate(expr, types)
		}) {
			return nil
		}
	}
	var prior map[int][]Expr
	for _, edge := range edges {
		src, dst, source, target := edge.a, edge.b, edge.aCol, edge.bCol
		if parent[src] == dst {
			src, dst, source, target = dst, src, target, source
		}
		if parent[dst] != src || outer[src] || outer[dst] {
			continue
		}
		from, to := jp.items[src].view(), jp.items[dst].view()
		f, sourceOK := from.column(source)
		t, targetOK := to.column(target)
		if !sourceOK || !targetOK || !t.Indexed || !t.Type.Kind.isInteger() ||
			!e.scalarCohortSource(ctx, from) || *from.SnapshotRows <= 0 || !e.scalarCohortSource(ctx, to) {
			continue
		}
		low, lowOK := projectedSnowflakeRange(from, f, false)
		high, highOK := projectedSnowflakeRange(from, f, true)
		if !lowOK || !highOK || low > high || low <= -exactDoubleLimit || high >= exactDoubleLimit ||
			!projectedDimensionBoundsSelective(to, t, low, high) {
			continue
		}
		targetRef := &ColumnRef{Name: target}
		lower := snowflakeRangeDemand{target: targetRef, op: ">="}
		upper := snowflakeRangeDemand{target: targetRef, op: "<="}
		for _, bound := range []struct {
			demand snowflakeRangeDemand
			value  int64
		}{{lower, low}, {upper, high}} {
			if existingSnowflakeDimensionBound(shape.filters[dst], target, bound.demand.op, bound.value) {
				continue
			}
			if prior == nil {
				prior = maps.Clone(shape.filters)
			}
			filter := bound.demand.predicate(bound.value)
			shape.filters[dst] = append(shape.filters[dst], filter)
			columnRefs(filter, shape.need)
			shape.dimensionBounds++
		}
	}
	return prior
}

func existingSnowflakeDimensionBound(filters []Expr, target, wantOp string, want int64) bool {
	for _, expr := range filters {
		ref, op, rhs, ok := comparison(expr)
		literal, literalOK := rhs.(*Literal)
		if ok && literalOK && ref.Name == target && op == wantOp && !literal.Unknown &&
			!literal.V.Null && literal.V.T.Kind.isInteger() && snowflakeRangeCovers(op, literal.V.I, want) {
			return true
		}
	}
	return false
}

// Count full overlapping pages as retained, even though Search can discard
// more rows within those pages. An incompatible manifest keeps the prior
// scan. Require at least a quarter of the dimension's rows outside the range.
func projectedDimensionBoundsSelective(meta *tableMeta, col columnMeta, low, high int64) bool {
	if meta.SnapshotRows == nil || *meta.SnapshotRows <= 0 {
		return false
	}
	if _, ok := projectedSnowflakeRange(meta, col, false); !ok {
		return false
	}
	p := meta.SnapshotArrow
	field := col.field()
	var retained int64
	for _, page := range p.Pages {
		bounds := page.IntegerBounds[field]
		if field == p.Filter {
			bounds = arrowSegmentIntegerBounds{Min: page.Min, Max: page.Max}
		}
		if bounds.Max >= low && bounds.Min <= high {
			retained += int64(page.Rows)
		}
	}
	rows := *meta.SnapshotRows
	return retained <= rows-(1+(rows-1)/4)
}
