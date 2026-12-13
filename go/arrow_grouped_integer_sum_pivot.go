// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"slices"

	"github.com/apache/arrow-adbc/go/adbc"
)

type integerSumPivot struct {
	plan     *selectPlan
	groups   []columnMeta
	column   columnMeta
	measures []integerSumPivotMeasure
	calls    []integerSumPivotCall
	byLabel  map[int64][]integerSumPivotCall
}

type integerSumPivotMeasure struct {
	sum  *Func
	zero Value
}

type integerSumPivotCall struct {
	agg     *Func
	measure int
}

// Lower SUM(CASE WHEN integer_key = literal THEN exact_decimal * integer
// ELSE 0 END) to at most two native SUMs grouped by the original keys plus
// the discriminator. The existing planner binds all columns and predicates.
func bindGroupedIntegerSumPivot(plan *selectPlan, aggs []*Func) (integerSumPivot, bool) {
	var pivot integerSumPivot
	groups, ok := groupedSumPivotFields(plan, aggs, 7, 24)
	if !ok {
		return pivot, false
	}
	pivot.groups = groups
	pivot.byLabel = make(map[int64][]integerSumPivotCall)
	types := plan.meta.types()
	var discriminator *ColumnRef
	for _, agg := range aggs {
		if agg.Name != "SUM" || len(agg.Args) != 1 || agg.Star || agg.Distinct ||
			agg.Filter != nil || len(agg.OrderBy) != 0 || agg.WithinGroup {
			return pivot, false
		}
		branch, ok := agg.Args[0].(*Case)
		if !ok || branch.Operand != nil || len(branch.Whens) != 1 {
			return pivot, false
		}
		otherwise, ok := branch.Else.(*Literal)
		if !ok || otherwise.Unknown || otherwise.V.Null || !otherwise.V.T.Kind.isInteger() || otherwise.V.I != 0 {
			return pivot, false
		}
		when := branch.Whens[0]
		ref, op, value, compare := comparison(when.When)
		if !compare || op != "=" {
			return pivot, false
		}
		label, literal := value.(*Literal)
		col, found := arrowFixedColumn(plan.meta, ref)
		if !found || !col.Type.Kind.isInteger() ||
			!literal || label.Unknown || label.V.Null || !label.V.T.Kind.isInteger() ||
			!integerPivotDecimalProduct(plan.meta, when.Then) {
			return pivot, false
		}
		if _, err := Coerce(label.V, col.Type); err != nil {
			return pivot, false
		}
		if discriminator == nil {
			discriminator, pivot.column = ref, col
		} else if col != pivot.column {
			return pivot, false
		}
		at := slices.IndexFunc(pivot.measures, func(measure integerSumPivotMeasure) bool {
			return exprEqual(measure.sum.Args[0], when.Then)
		})
		if at < 0 {
			if len(pivot.measures) == 2 {
				return pivot, false
			}
			sum := &Func{Name: "SUM", Args: []Expr{when.Then}}
			typ, err := inferType(sum, types, nil)
			if err != nil || typ.Kind != KindDecimal || typ.Precision == 0 {
				return pivot, false
			}
			zero, err := Coerce(otherwise.V, typ)
			if err != nil {
				return pivot, false
			}
			at = len(pivot.measures)
			pivot.measures = append(pivot.measures, integerSumPivotMeasure{sum: sum, zero: zero})
		}
		typ, err := inferType(agg, types, nil)
		if err != nil || typ != pivot.measures[at].zero.T {
			return pivot, false
		}
		call := integerSumPivotCall{agg: agg, measure: at}
		pivot.calls = append(pivot.calls, call)
		pivot.byLabel[label.V.I] = append(pivot.byLabel[label.V.I], call)
	}
	if slices.ContainsFunc(pivot.groups, func(c columnMeta) bool { return c.Name == pivot.column.Name }) {
		return pivot, false
	}
	pivot.plan = groupedSumPivotPlan(plan, discriminator)
	return pivot, true
}

func integerPivotDecimalProduct(meta *tableMeta, expr Expr) bool {
	product, ok := expr.(*Binary)
	if !ok || product.nested || product.Op != "*" {
		return false
	}
	left, lok := arrowFixedColumn(meta, product.L)
	right, rok := arrowFixedColumn(meta, product.R)
	if !lok || !rok {
		return false
	}
	if left.Type.Kind.isInteger() {
		left, right = right, left
	}
	return right.Type.Kind.isInteger() && left.Type.Kind == KindDecimal &&
		left.Type.Precision > 0 && left.Type.Precision <= 34 && left.Type.Scale >= 0 && left.Type.Scale <= 18
}

func (e *executor) arrowGroupedIntegerSumPivot(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	if os.Getenv("REDIS_ARROW_GROUPED_INTEGER_SUM_PIVOT") != "1" || !e.managedSegmentStarAvailable(ctx) {
		return nil, false, nil
	}
	pivot, ok := bindGroupedIntegerSumPivot(plan, aggs)
	if !ok {
		return nil, false, nil
	}
	sums := make([]*Func, len(pivot.measures))
	for i, measure := range pivot.measures {
		sums[i] = measure.sum
	}
	partials, used, err := e.arrowSegmentTableJoin(ctx, pivot.plan, wp, sums, params)
	if speculativePivotRangeError(err) {
		// For an unrequested discriminator the original CASE only reads zero.
		return nil, false, nil
	}
	if err != nil || !used {
		return nil, used, err
	}
	groups, ok, err := pivot.merge(ctx, partials)
	if ok && err == nil {
		if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
			m.groupedIntegerSumPivots.Add(1)
		}
	}
	return groups, ok, err
}

func (p integerSumPivot) merge(ctx context.Context, partials []aggGroup) ([]aggGroup, bool, error) {
	index := make(map[string]int)
	var groups []aggGroup
	var fineGroups []int
	keys := make([]Value, len(p.groups))
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow integer grouped SUM pivot")
	for i, partial := range partials {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, true, err
		}
		for j, col := range p.groups {
			value, present := partial.rep[col.Name]
			if !present {
				return nil, true, invalid
			}
			keys[j] = value
		}
		key := rowKey(keys)
		at, found := index[key]
		if !found {
			if len(groups) == arrowExtendedJoinGroupLimit {
				return nil, false, nil
			}
			at = len(groups)
			index[key] = at
			rep := make(map[string]Value, len(keys))
			for j, col := range p.groups {
				rep[col.Name] = keys[j]
			}
			groups = append(groups, aggGroup{rep: rep, results: make(map[*Func]Value, len(p.calls))})
			fineGroups = append(fineGroups, 0)
		}
		fineGroups[at]++
		label, present := partial.rep[p.column.Name]
		if !present {
			return nil, true, invalid
		}
		if label.Null {
			continue
		}
		for _, call := range p.byLabel[label.I] {
			value, present := partial.results[p.measures[call.measure].sum]
			if !present {
				return nil, true, invalid
			}
			groups[at].results[call.agg] = value
		}
	}
	for at, group := range groups {
		if err := fixedJoinCheckpoint(ctx, at); err != nil {
			return nil, true, err
		}
		for _, call := range p.calls {
			// A missing match owes zero to every row in the coarse group.
			// A matching, entirely NULL SUM is still NULL unless another
			// discriminator supplies at least one ELSE zero.
			if value, present := group.results[call.agg]; !present || value.Null && fineGroups[at] > 1 {
				group.results[call.agg] = p.measures[call.measure].zero
			}
		}
	}
	return groups, true, nil
}
