// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"time"
)

const maxSharedUnionDistinctLeaves = 8

// Repeated UNION DISTINCT can use one set when every boundary has the same
// exact numeric types and therefore applies the same coercion and equality.
// Keep leaf order and decline branches with local ordering or row limits.
func sharedUnionDistinctLeaves(root *selectPlan) []*selectPlan {
	for _, item := range root.items {
		if item.typ.Alias != "" || !item.typ.Kind.isInteger() && item.typ.Kind != KindDecimal {
			return nil
		}
	}
	var leaves []*selectPlan
	var collect func(*selectPlan, int) bool
	collect = func(plan *selectPlan, depth int) bool {
		sel := plan.sel
		if depth >= maxSharedUnionDistinctLeaves || len(leaves) >= maxSharedUnionDistinctLeaves ||
			len(plan.items) != len(root.items) || len(plan.order) != 0 || len(sel.OrderBy) != 0 ||
			sel.Limit != nil || sel.Offset != nil || sel.LimitExpr != nil || sel.OffsetExpr != nil {
			return false
		}
		for i, item := range plan.items {
			if item.typ != root.items[i].typ {
				return false
			}
		}
		if sp := plan.setop; sp != nil {
			return sp.op == "UNION" && !sp.all && !plan.noRows &&
				collect(sp.left, depth+1) && collect(sp.right, depth+1)
		}
		leaves = append(leaves, plan)
		return true
	}
	if !collect(root, 0) {
		return nil
	}
	return leaves
}

func (e *executor) runSharedUnionDistinct(ctx context.Context, root *selectPlan, leaves []*selectPlan, params []Value) ([][]Value, error) {
	var out [][]Value
	seen := make(map[string]struct{})
	keyFor := setKeyEncoder()
	visit := func(row []Value) error {
		if err := e.coerceSetRow(ctx, row, root.items); err != nil {
			return err
		}
		key := keyFor(row)
		if _, ok := seen[key]; ok {
			setCTEStats.duplicates.Add(1)
			return nil
		}
		if err := retainedAllocate(ctx, 1, int64(len(key))+64); err != nil {
			return err
		}
		seen[key] = struct{}{}
		out = append(out, row)
		return nil
	}
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	var observer *projectedUnionObserver
	if m != nil && len(leaves) <= maxSharedUnionDistinctLeaves && os.Getenv(projectedUnionPhaseObserverOption) == "1" {
		observer = &projectedUnionObserver{}
		ordinaryVisit := visit
		visit = func(row []Value) error {
			start := time.Now()
			err := ordinaryVisit(row)
			observer.visit += time.Since(start)
			return err
		}
	}
	var proof projectedUnionConstant
	projected := os.Getenv("REDIS_ARROW_PROJECTED_UNION_OPERANDS") == "1"
	for i, leaf := range leaves {
		if projected {
			var phase *projectedUnionOperandPhase
			if observer != nil {
				phase = &observer.arms[i]
			}
			rows, used, err := e.projectedUnionOperandRows(ctx, leaf, params, &proof, phase)
			if err != nil {
				return nil, err
			}
			if used {
				for _, row := range rows {
					if err := visit(row); err != nil {
						return nil, err
					}
				}
				continue
			}
		}
		if err := e.visitUnionDistinctLeaf(ctx, leaf, params, visit); err != nil {
			return nil, err
		}
	}
	if m != nil {
		m.sharedUnionDistincts.Add(1)
		if observer != nil {
			observer.outputRows = int64(len(out))
			m.recordProjectedUnionPhases(observer)
		}
	}
	return out, nil
}

func (e *executor) visitUnionDistinctLeaf(ctx context.Context, plan *selectPlan, params []Value, visit func([]Value) error) error {
	var rows [][]Value
	var handled bool
	var err error
	if streamableSetRows(plan) {
		rows, handled, err = e.segmentDistinctSetRows(ctx, plan, params)
		if err != nil {
			return err
		}
		if !handled {
			if streamed, err := e.streamSetRows(ctx, plan, params, visit); streamed || err != nil {
				return err
			}
		}
	}
	if !handled {
		rows, err = e.runSelect(ctx, plan, params)
		if err != nil {
			return err
		}
	}
	for _, row := range rows {
		if err := visit(row); err != nil {
			return err
		}
	}
	return nil
}
