// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

// A guarded cross-date inequality can narrow an unfiltered date branch
// after a constrained date branch has supplied the necessary extremum.
// For ship > sold+5, only ship > min(sold)+5 can match. Each joined pair
// still has to satisfy its own inequality.
func (e *executor) snowflakeDateSideways(ctx context.Context, shape *starShape, jp *joinPlan) []snowflakeSideways {
	if !shape.snowflake || len(shape.dateGuards) == 0 ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SNOWFLAKE_DATE_SIDEWAYS") || !e.arrowIndexCandidatesAvailable(ctx) {
		return nil
	}
	type dateColumn struct {
		dim  int
		meta columnMeta
	}
	columns := map[string]dateColumn{}
	types := map[string]ColType{}
	for i, d := range shape.dims {
		if d.outer || d.branch != nil {
			continue
		}
		view := jp.items[d.item].view()
		if !e.scalarCohortSource(ctx, view) {
			continue
		}
		for _, col := range view.Columns {
			if col.Type.Kind == KindDate && col.MissingThrough == 0 {
				columns[col.Name] = dateColumn{i, col}
				types[col.Name] = col.Type
			}
		}
	}
	var ways []snowflakeSideways
	for _, term := range conjuncts(shape.residual, nil) {
		cmp, ok := term.(*Binary)
		if !ok || cmp.nested {
			continue
		}
		switch cmp.Op {
		case "<", "<=", ">", ">=":
		default:
			continue
		}
		shifted, plain, op := cmp.R, cmp.L, cmp.Op
		if _, ok := shifted.(*Binary); !ok {
			shifted, plain, op = cmp.L, cmp.R, flipOp[op]
		}
		arithmetic, aok := shifted.(*Binary)
		target, tok := arrowComputeColumn(plain)
		if !aok || !tok {
			continue
		}
		source, delta, ok := snowflakeDateOperand(arithmetic, types)
		if !ok || delta <= -1<<32 || delta >= 1<<32 {
			continue
		}
		from, fok := columns[source.Name]
		to, tok := columns[target.Name]
		if !fok || !tok || from.dim == to.dim {
			continue
		}
		if !shape.dims[from.dim].constrained && shape.dims[to.dim].constrained {
			from, to, op, delta = to, from, flipOp[op], -delta
		}
		if !shape.dims[from.dim].constrained || shape.dims[to.dim].constrained || !to.meta.Indexed {
			continue
		}
		ways = append(ways, snowflakeSideways{src: from.dim, dst: to.dim, dstItem: shape.dims[to.dim].item,
			srcCol: from.meta.Name, dstCol: to.meta.Name, dateOp: op, dateShift: delta})
	}
	return ways
}

func (w snowflakeSideways) filter(ctx context.Context, src *starDimension, limit int) (Expr, error) {
	if w.dateOp == "" {
		filter, _, err := snowflakeSidewaysFilter(ctx, src, w.srcCol, w.dstCol, limit)
		return filter, err
	}
	if src.rows == nil || src.rows.live == 0 || src.rows.live > snowflakeRangeRows {
		return nil, nil
	}
	col := src.rows.column(w.srcCol)
	if col == nil || col.kind != colInts || col.t.Kind != KindDate {
		return nil, nil
	}
	maximum := w.dateOp == "<" || w.dateOp == "<="
	var bound int64
	var found bool
	var err error
	src.rows.each(func(row int) bool {
		if err = cancelled(ctx); err != nil {
			return false
		}
		if !rowBit(col.absent, row) && !rowBit(col.null, row) {
			value := col.ints[row]
			if !found || maximum && value > bound || !maximum && value < bound {
				bound, found = value, true
			}
		}
		return true
	})
	if err != nil || !found || !snowflakeDateShiftFits(bound, w.dateShift) {
		return nil, err
	}
	return &Binary{Op: w.dateOp, L: &ColumnRef{Name: w.dstCol}, R: &Literal{V: intValue(typeDate, bound+w.dateShift)}}, nil
}

// The extra index count selects a plan only. Keep the target's previous
// access path if the date bound cannot avoid at least a quarter of its reads.
func (e *executor) snowflakeDateDemandSelective(ctx context.Context, meta *tableMeta, filter Expr) (bool, error) {
	if meta.SnapshotRows == nil || *meta.SnapshotRows <= 0 {
		return false, nil
	}
	wp, err := e.planWhere(ctx, filter, meta, nil)
	if err != nil || wp.query == "*" {
		return false, cancelled(ctx)
	}
	if wp.none {
		return true, nil
	}
	count, err := e.store.countSnapshotCandidates(ctx, meta, wp.query)
	if err != nil {
		return false, cancelled(ctx)
	}
	rows := *meta.SnapshotRows
	return count <= rows-(1+(rows-1)/4), nil
}
