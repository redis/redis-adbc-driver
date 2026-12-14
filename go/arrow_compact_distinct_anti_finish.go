// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"time"
)

const compactDistinctAntiFinishOption = "REDIS_ARROW_COMPACT_DISTINCT_ANTI_FINISH"

type compactDistinctAntiFinishKey struct{}

type compactDistinctAntiFinish struct {
	plan               *selectPlan
	items, order       [compactDistinctAntiWidth + 1]int
	enabled            bool
	metrics            *arrowHashScanMetrics
	retained           *retainedExecution
	legacyMaterialized time.Duration
	legacyUsed         bool
	rows               [][]Value
}

func (e *executor) bindCompactDistinctAntiFinish(ctx context.Context, plan *selectPlan, aggs []*Func) *compactDistinctAntiFinish {
	if len(aggs) != 1 || plan.meta.join == nil {
		return nil
	}
	count := aggs[0]
	if count.Name != "COUNT" || !count.Distinct || count.Star || len(count.Args) != 1 ||
		count.Filter != nil || len(count.OrderBy) != 0 || count.WithinGroup {
		return nil
	}
	enabled := arrowProfileOptimization(ctx, compactDistinctAntiFinishOption)
	metrics := nativeGroupPhaseMetrics(ctx)
	if !enabled && metrics == nil {
		return nil
	}
	sel := plan.sel
	if plan.grouping != nil || plan.having != nil ||
		plan.windowed() || plan.hasSetReturning() || plan.distinct || len(plan.distinctOn) != 0 ||
		sel.Distinct || len(sel.DistinctOn) != 0 || len(plan.outerAggs) != 0 || len(plan.extraNeed) != 0 ||
		sel.Limit != nil || sel.Offset != nil || sel.LimitExpr != nil || sel.OffsetExpr != nil {
		return nil
	}
	width := len(sel.GroupBy)
	if width == 0 || width > compactDistinctAntiWidth || len(plan.items) != width+1 || len(plan.order) > width+1 {
		return nil
	}
	var groups [compactDistinctAntiWidth]columnMeta
	for i, expr := range sel.GroupBy {
		col, ok := arrowFixedColumn(plan.meta, expr)
		if !ok {
			return nil
		}
		groups[i] = col
	}
	source := func(expr Expr) (int, ColType, bool) {
		if expr == count {
			return width, typeInt64, true
		}
		col, ok := arrowFixedColumn(plan.meta, expr)
		if ok {
			for i, group := range groups[:width] {
				if group.Name == col.Name && group.Type == col.Type {
					return i, col.Type, true
				}
			}
		}
		return 0, ColType{}, false
	}
	finish := &compactDistinctAntiFinish{plan: plan, enabled: enabled, metrics: metrics, retained: e.retained}
	var output [compactDistinctAntiWidth + 1]int
	var seen uint8
	for i, item := range plan.items {
		slot, typ, ok := source(item.expr)
		if !ok || item.typ != typ || seen&(1<<slot) != 0 {
			return nil
		}
		seen |= 1 << slot
		finish.items[i], output[slot] = slot, i
	}
	for i, order := range plan.order {
		slot, _, ok := source(order.expr)
		if !ok {
			return nil
		}
		finish.order[i] = output[slot]
	}
	return finish
}

func (f *compactDistinctAntiFinish) buildRows(ctx context.Context, state *compactDistinctAntiState, columns []columnMeta) ([][]Value, error) {
	width := len(columns) + 1
	values := make([]Value, width*len(state.ordered))
	rows := make([][]Value, len(state.ordered))
	for i, id := range state.ordered {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		group := &state.groups[id]
		row := values[i*width : (i+1)*width : (i+1)*width]
		for j, slot := range f.items[:width] {
			if slot == len(columns) {
				row[j] = intValue(typeInt64, group.count)
			} else {
				row[j] = state.groupValue(group, slot, columns[slot])
			}
		}
		if f.retained != nil {
			for _, value := range row {
				if err := f.accountValue(ctx, value); err != nil {
					return nil, err
				}
			}
			for _, slot := range f.order[:len(f.plan.order)] {
				if err := f.accountValue(ctx, row[slot]); err != nil {
					return nil, err
				}
			}
		}
		rows[i] = row
	}
	if len(f.plan.order) != 0 {
		if err := sortSlice(ctx, rows, func(i, j int) bool {
			for k, slot := range f.order[:len(f.plan.order)] {
				cmp := compareKeys(rows[i][slot:slot+1], rows[j][slot:slot+1], f.plan.order[k:k+1])
				if cmp != 0 {
					return cmp < 0
				}
			}
			return false // Stable sort retains the compact sink's first-seen order.
		}); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// These identity expressions return the stored scalar directly. Keep the
// ordinary evaluator's retained budget and its SELECT-before-ORDER call order.
func (f *compactDistinctAntiFinish) accountValue(ctx context.Context, value Value) error {
	if err := cancelled(ctx); err != nil {
		return invalidArg(err)
	}
	if err := f.retained.working.reserve(512); err != nil {
		return invalidArg(err)
	}
	if err := f.retained.value(value); err != nil {
		return invalidArg(err)
	}
	return nil
}
