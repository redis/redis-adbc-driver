// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
)

const snowflakeRangeRows = 32768

// A necessary bound from x < y is x < max(y) or min(x) < y. The
// original comparison is still required for each joined pair.
type snowflakeRangeDemand struct {
	target, source *ColumnRef
	op             string
}

func snowflakeRangeDemands(expr Expr) ([2]snowflakeRangeDemand, bool) {
	b, ok := expr.(*Binary)
	if !ok || b.nested {
		return [2]snowflakeRangeDemand{}, false
	}
	switch b.Op {
	case "<", "<=", ">", ">=":
	default:
		return [2]snowflakeRangeDemand{}, false
	}
	left, lok := arrowComputeColumn(b.L)
	right, rok := arrowComputeColumn(b.R)
	if !lok || !rok {
		return [2]snowflakeRangeDemand{}, false
	}
	return [2]snowflakeRangeDemand{{left, right, b.Op}, {right, left, flipOp[b.Op]}}, true
}

func (d snowflakeRangeDemand) wantsMaximum() bool { return d.op == "<" || d.op == "<=" }

func (d snowflakeRangeDemand) predicate(bound int64) Expr {
	// Choose a representable NUMERIC index bound. Keep the original signed
	// integer type (including comparisons across INTEGER and BIGINT).
	if bound <= -exactDoubleLimit || bound >= exactDoubleLimit {
		return nil
	}
	return &Binary{Op: d.op, L: d.target, R: &Literal{V: intValue(typeInt64, bound)}, starRangeDemand: true}
}

// projectedSnowflakeRange uses integer bounds only when the manifest covers
// the pinned generation and every page has bounds for the source field.
// A missing bound might come from old metadata rather than an all-NULL
// page, so any such page keeps the original plan.
func projectedSnowflakeRange(meta *tableMeta, col columnMeta, maximum bool) (int64, bool) {
	projection := meta.SnapshotArrow
	if projection == nil || meta.SnapshotRows == nil || meta.SnapshotOverlay ||
		len(meta.SnapshotSegments) != 0 || projection.Data == "" ||
		projection.Data != snapshotDataID(meta.prefix()) || col.MissingThrough != 0 || !col.Type.Kind.isInteger() {
		return 0, false
	}
	if _, err := projection.allPages(*meta.SnapshotRows); err != nil {
		return 0, false
	}
	field := col.field()
	var bound int64
	for i, page := range projection.Pages {
		bounds, known := page.IntegerBounds[field]
		if field == projection.Filter {
			bounds, known = arrowSegmentIntegerBounds{Min: page.Min, Max: page.Max}, page.HasFilter
		}
		if !known {
			return 0, false
		}
		if maximum {
			if i == 0 || bounds.Max > bound {
				bound = bounds.Max
			}
		} else if i == 0 || bounds.Min < bound {
			bound = bounds.Min
		}
	}
	return bound, true
}

func (e *executor) projectedSnowflakeRanges(ctx context.Context, jp *joinPlan, s *starShape, expr Expr, outer map[int]bool) {
	if !managedSegmentReadsAllowed(ctx) || !arrowReadOptimizationEnabled("REDIS_ARROW_SNOWFLAKE_RANGE_FILTER") {
		return
	}
	idx, ok := jp.itemsOf(expr)
	if !ok || len(idx) != 2 || outer[idx[0]] || outer[idx[1]] {
		return
	}
	demands, ok := snowflakeRangeDemands(expr)
	if !ok {
		return
	}
	for _, demand := range demands {
		i, j := idx[0], idx[1]
		if _, ok := jp.items[i].view().column(demand.target.Name); !ok {
			i, j = j, i
		}
		src, dst := jp.items[j].view(), jp.items[i].view()
		from, fromOK := src.column(demand.source.Name)
		to, toOK := dst.column(demand.target.Name)
		if !fromOK || !toOK || !to.Type.Kind.isInteger() || !to.Indexed || to.MissingThrough != 0 ||
			!e.scalarCohortSource(ctx, src) || !e.scalarCohortSource(ctx, dst) {
			continue
		}
		if slices.ContainsFunc(s.filters[i], func(expr Expr) bool {
			return !snowflakePurePredicate(expr, dst.types())
		}) {
			continue
		}
		if bound, ok := projectedSnowflakeRange(src, from, demand.wantsMaximum()); ok {
			if extreme, known := projectedSnowflakeRange(dst, to, demand.wantsMaximum()); known &&
				snowflakeRangeCovers(demand.op, extreme, bound) {
				continue
			}
			if filter := demand.predicate(bound); filter != nil {
				s.filters[i] = append(s.filters[i], filter)
				columnRefs(filter, s.need)
				s.rangeDemands++
			}
		}
	}
}

// An already proven, stronger bound saves the extra predicate and scan.
func snowflakeRangeCovers(op string, extreme, bound int64) bool {
	switch op {
	case "<":
		return extreme < bound
	case "<=":
		return extreme <= bound
	case ">":
		return extreme > bound
	case ">=":
		return extreme >= bound
	}
	return false
}

func preparedSnowflakeRange(ctx context.Context, rows *starDimRows, name string, maximum bool) (int64, bool, error) {
	if rows == nil || rows.live == 0 || rows.live > snowflakeRangeRows {
		return 0, false, nil
	}
	col := rows.column(name)
	if col == nil || !col.t.Kind.isInteger() {
		return 0, false, nil
	}
	var bound int64
	var err error
	found := false
	rows.each(func(r int) bool {
		if err = cancelled(ctx); err != nil {
			return false
		}
		value, ok := col.value(r)
		if ok && !value.Null {
			if !found || maximum && value.I > bound || !maximum && value.I < bound {
				bound = value.I
			}
			found = true
		}
		return true
	})
	return bound, found, err
}

// Once a branch has applied its own filters and joins, its tighter extrema
// can reduce the fact before any HASH read. Never derive a bound from a
// NULL-supplying branch or a partially materialized/spilled row set.
func (e *executor) preparedSnowflakeRanges(ctx context.Context, shape *starShape, fact *tableMeta) ([]Expr, error) {
	if !shape.snowflake || !e.ramFactDemand(fact) ||
		!arrowReadDefaultsAllowed(ctx) || !arrowReadOptimizationEnabled("REDIS_ARROW_SNOWFLAKE_RANGE_FILTER") {
		return nil, nil
	}
	types := fact.types()
	if slices.ContainsFunc(shape.filters[shape.fact], func(expr Expr) bool {
		return !snowflakePurePredicate(expr, types)
	}) {
		return nil, nil
	}
	var filters []Expr
	for _, term := range conjuncts(shape.residual, nil) {
		demands, ok := snowflakeRangeDemands(term)
		if !ok {
			continue
		}
		for _, demand := range demands {
			col, ok := fact.column(demand.target.Name)
			if !ok || !col.Type.Kind.isInteger() || !col.Indexed || col.MissingThrough != 0 {
				continue
			}
			for _, dim := range shape.dims {
				if dim.outer {
					continue
				}
				bound, ok, err := preparedSnowflakeRange(ctx, dim.rows, demand.source.Name, demand.wantsMaximum())
				if err != nil {
					return nil, err
				}
				if ok {
					// The manifest may already have supplied this exact bound.
					already := slices.ContainsFunc(shape.filters[shape.fact], func(expr Expr) bool {
						ref, op, other, ok := comparison(expr)
						literal, literalOK := other.(*Literal)
						return ok && ref.Name == col.Name && op == demand.op && literalOK &&
							!literal.Unknown && !literal.V.Null && literal.V.T.Kind.isInteger() &&
							(literal.V.I == bound || snowflakeRangeCovers(op, literal.V.I, bound))
					})
					if filter := demand.predicate(bound); !already && filter != nil {
						filters = append(filters, filter)
					}
					break
				}
			}
		}
	}
	return filters, nil
}
