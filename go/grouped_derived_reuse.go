// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
)

const groupedDerivedReuseLimit = 4

const compactSharedDecimalGroupsOption = "REDIS_ARROW_COMPACT_SHARED_DECIMAL_GROUPS"

type compactSharedDecimalGroupsKey struct{}

func compactSharedDecimalGroupsContext(ctx context.Context, plan *selectPlan) context.Context {
	if !arrowProfileOptimization(ctx, compactSharedDecimalGroupsOption) {
		return ctx
	}
	return context.WithValue(ctx, compactSharedDecimalGroupsKey{}, plan)
}

type groupedDerivedMaterialization struct {
	pin  *snapshotPin
	plan *selectPlan
	meta *tableMeta
}

// Reuse only plain grouped sums in independent derived inputs. Both
// plans still bind normally against the current statement snapshot.
func (e *executor) canReuseGroupedDerived(ctx context.Context, key any, plan *selectPlan, rename []string) bool {
	_, derived := key.(*SelectStmt)
	scope := snapshotOf(ctx)
	if !derived || len(rename) != 0 || len(e.params) != 0 || e.outer != nil ||
		e.retained != nil || e.gpuRequested || !arrowProfileOptimization(ctx, "REDIS_ARROW_REUSE_GROUPED_DERIVED") ||
		scope == nil || scope.pin == nil || scope.write || scope.operation || scope.maintenance ||
		!managedSegmentReadsAllowed(ctx) || ctx.Value(arrowHashScanKey{}) == nil ||
		!plan.aggregate || plan.meta == nil || plan.meta.join == nil || plan.noRows || plan.grouping != nil ||
		plan.setop != nil || plan.distinct || plan.windowed() || plan.having != nil ||
		len(plan.outerAggs) != 0 || len(plan.extraNeed) != 0 || len(plan.order) != 0 {
		return false
	}
	sel := plan.sel
	if len(sel.GroupBy) == 0 || len(sel.GroupBy) > 3 || len(sel.With) != 0 || sel.Where == nil || sel.Limit != nil ||
		sel.Offset != nil || sel.LimitExpr != nil || sel.OffsetExpr != nil {
		return false
	}
	for _, key := range sel.GroupBy {
		if !groupedHavingColumn(key) {
			return false
		}
	}
	types := plan.meta.types()
	sums := 0
	for _, item := range plan.items {
		if groupedHavingColumn(item.expr) {
			continue
		}
		sum, ok := groupedHavingSum(item.expr)
		if !ok {
			return false
		}
		input, err := inferType(sum.Args[0], types, nil)
		if err != nil || !arrowFixedComparable(input) || input.Kind == KindDate {
			return false
		}
		sums++
	}
	where, ok := pushableCopy(sel.Where, func(col *ColumnRef) (Expr, bool) {
		copy := *col
		return &copy, col.Outer == 0 && col.whole == nil
	})
	if !ok {
		return false
	}
	folded, ok := earlyEmptyFoldPredicate(e.newEnv(ctx, types, nil), where)
	return sums == 1 && ok && snowflakePurePredicate(folded, types) && e.sameGroupedJoinInput(ctx, plan, plan)
}

func (e *executor) reusedGroupedDerived(ctx context.Context, name string, plan *selectPlan) *tableMeta {
	pin := snapshotOf(ctx).pin
	for _, entry := range e.cache.groupedDerived {
		if entry.pin != pin || !slices.Equal(plan.columns(), entry.plan.columns()) ||
			!slices.EqualFunc(plan.sel.GroupBy, entry.plan.sel.GroupBy, exprEqual) ||
			!slices.EqualFunc(plan.items, entry.plan.items, func(a, b planItem) bool { return exprEqual(a.expr, b.expr) }) ||
			!e.sameGroupedJoinInput(ctx, plan, entry.plan) {
			continue
		}
		meta := *entry.meta
		meta.Name = name
		meta.Columns = slices.Clone(entry.meta.Columns)
		if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
			metrics.reusedGroupedDerived.Add(1)
		}
		return &meta
	}
	return nil
}
