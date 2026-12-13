// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"os"
	"slices"

	"github.com/apache/arrow-adbc/go/adbc"
)

type groupedSumPivot struct {
	plan   *selectPlan
	sum    *Func
	result ColType
	groups []columnMeta
	column columnMeta
	calls  map[string][]*Func
}

// SUM(CASE WHEN the same text field equals a literal THEN the same
// exact number ELSE NULL END) can pivot the sums of finer native groups.
// Every finer group is retained, including NULL and unrequested labels.
func bindGroupedSumPivot(plan *selectPlan, aggs []*Func) (groupedSumPivot, bool) {
	var pivot groupedSumPivot
	groups, ok := groupedSumPivotFields(plan, aggs, 3, 16)
	if !ok {
		return pivot, false
	}
	pivot.groups = groups

	types := plan.meta.types()
	pivot.calls = make(map[string][]*Func)
	var discriminator Expr
	for _, agg := range aggs {
		if agg.Name != "SUM" || len(agg.Args) != 1 || agg.Star || agg.Distinct ||
			agg.Filter != nil || len(agg.OrderBy) != 0 || agg.WithinGroup {
			return pivot, false
		}
		branch, ok := agg.Args[0].(*Case)
		if !ok || branch.Operand != nil || len(branch.Whens) != 1 {
			return pivot, false
		}
		if branch.Else != nil {
			otherwise, ok := branch.Else.(*Literal)
			if !ok || !otherwise.V.Null {
				return pivot, false
			}
		}
		when := branch.Whens[0]
		col, op, label, ok := arrowMultiJoinTextComparison(plan.meta, when.When)
		ref, _, _, _ := comparison(when.When)
		value, valueOK := arrowFixedColumn(plan.meta, when.Then)
		if !ok || op != "eq" || ref == nil || !valueOK || !arrowFixedComparable(value.Type) || value.Type.Kind == KindDate {
			return pivot, false
		}
		if pivot.sum == nil {
			pivot.sum = &Func{Name: "SUM", Args: []Expr{when.Then}}
			var err error
			pivot.result, err = inferType(pivot.sum, types, nil)
			if err != nil {
				return pivot, false
			}
			pivot.column, discriminator = col, ref
		}
		result, err := inferType(agg, types, nil)
		if err != nil || result != pivot.result || col != pivot.column || !exprEqual(when.Then, pivot.sum.Args[0]) {
			return pivot, false
		}
		pivot.calls[label] = append(pivot.calls[label], agg)
	}
	if slices.ContainsFunc(pivot.groups, func(c columnMeta) bool { return c.Name == pivot.column.Name }) {
		return pivot, false
	}
	pivot.plan = groupedSumPivotPlan(plan, discriminator)
	return pivot, true
}

func groupedSumPivotFields(plan *selectPlan, aggs []*Func, maxGroups, maxSums int) ([]columnMeta, bool) {
	if plan.meta == nil || plan.meta.join == nil || plan.grouping != nil || plan.windowed() ||
		plan.having != nil || len(plan.outerAggs) != 0 || len(plan.extraNeed) != 0 ||
		len(plan.sel.GroupBy) == 0 || len(plan.sel.GroupBy) > maxGroups || len(aggs) < 2 || len(aggs) > maxSums {
		return nil, false
	}
	groups := make([]columnMeta, 0, len(plan.sel.GroupBy))
	for _, expr := range plan.sel.GroupBy {
		col, ok := arrowFixedColumn(plan.meta, expr)
		if !ok {
			return nil, false
		}
		groups = append(groups, col)
	}
	for name := range aggregateRepresentativeNeed(plan, aggs) {
		if !slices.ContainsFunc(groups, func(c columnMeta) bool { return c.Name == name }) {
			return nil, false
		}
	}
	return groups, true
}

func groupedSumPivotPlan(plan *selectPlan, discriminator Expr) *selectPlan {
	lower, sel := *plan, *plan.sel
	sel.GroupBy = append(slices.Clone(sel.GroupBy), discriminator)
	lower.sel, lower.items, lower.order = &sel, nil, nil
	return &lower
}

func speculativePivotRangeError(err error) bool {
	var sqlErr adbc.Error
	return sqlState(err) == stateNumericRange || errors.As(err, &sqlErr) && sqlErr.Code == adbc.StatusInvalidArgument
}

func (e *executor) arrowGroupedSumPivot(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	if os.Getenv("REDIS_ARROW_GROUPED_SUM_PIVOT") != "1" || !e.managedSegmentStarAvailable(ctx) {
		return nil, false, nil
	}
	pivot, ok := bindGroupedSumPivot(plan, aggs)
	if !ok {
		return nil, false, nil
	}
	partials, used, err := e.arrowSegmentTableJoin(ctx, pivot.plan, wp, []*Func{pivot.sum}, params)
	if speculativePivotRangeError(err) {
		// An unrequested label can have a sum that the original CASE never evaluates.
		return nil, false, nil
	}
	if err != nil || !used {
		return nil, used, err
	}
	index := make(map[string]int)
	var groups []aggGroup
	keys := make([]Value, len(pivot.groups))
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow grouped SUM pivot")
	for i, partial := range partials {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, true, err
		}
		for j, col := range pivot.groups {
			value, present := partial.rep[col.Name]
			if !present {
				return nil, true, invalid
			}
			keys[j] = value
		}
		key := rowKey(keys)
		at, found := index[key]
		if !found {
			at = len(groups)
			index[key] = at
			rep := make(map[string]Value, len(keys))
			for j, col := range pivot.groups {
				rep[col.Name] = keys[j]
			}
			values := make(map[*Func]Value, len(aggs))
			for _, agg := range aggs {
				values[agg] = nullValue(pivot.result)
			}
			groups = append(groups, aggGroup{rep: rep, results: values})
		}
		label, labelOK := partial.rep[pivot.column.Name]
		sum, sumOK := partial.results[pivot.sum]
		if !labelOK || !sumOK {
			return nil, true, invalid
		}
		if !label.Null {
			for _, agg := range pivot.calls[label.S] {
				groups[at].results[agg] = sum
			}
		}
	}
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.groupedSumPivots.Add(1)
	}
	return groups, true, nil
}
