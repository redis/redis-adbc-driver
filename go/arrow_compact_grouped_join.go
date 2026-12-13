// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"slices"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

const compactGroupedJoinWidth = 4

type compactGroupedJoinKey struct {
	values [compactGroupedJoinWidth]int64
	nulls  uint8
}

type compactGroupedJoinState struct {
	key  compactGroupedJoinKey
	sums [compactGroupedJoinWidth]compactFixedCoefficient
}

type compactGroupedJoinLayout struct {
	outputs []int
	results []ColType
}

// This path finishes a plain projection of integer group columns and
// SUM results directly. Plans that need representative rows or later
// evaluation continue through the regular aggregate executor.
func bindCompactGroupedJoin(plan *selectPlan, bound arrowFixedBinding, aggs []*Func) (compactGroupedJoinLayout, bool) {
	var layout compactGroupedJoinLayout
	if len(bound.groups) == 0 || len(bound.groups) > compactGroupedJoinWidth ||
		len(aggs) == 0 || len(aggs) > compactGroupedJoinWidth || len(plan.items) > 2*compactGroupedJoinWidth ||
		len(bound.types) != len(aggs) || plan.grouping != nil || plan.distinct || plan.windowed() ||
		plan.having != nil || plan.qualify != nil || len(plan.order) != 0 || len(plan.outerAggs) != 0 ||
		len(plan.extraNeed) != 0 || plan.hasSetReturning() || plan.sel.Limit != nil || plan.sel.Offset != nil ||
		plan.sel.LimitExpr != nil || plan.sel.OffsetExpr != nil {
		return layout, false
	}
	for _, key := range bound.groups {
		if !key.Type.Kind.isInteger() {
			return layout, false
		}
	}
	types := plan.meta.types()
	for i, agg := range aggs {
		if agg.Name != "SUM" || agg.Distinct || agg.Filter != nil || agg.WithinGroup || len(agg.OrderBy) != 0 {
			return layout, false
		}
		result, err := inferType(agg, types, nil)
		scale := bound.types[i].scale
		if err != nil || !(result.Kind == KindDecimal && result.Scale == scale ||
			result.Kind == KindInt64 && scale == 0) {
			return layout, false
		}
		layout.results = append(layout.results, result)
	}
	for _, item := range plan.items {
		switch value := item.expr.(type) {
		case *ColumnRef:
			_, ok := arrowComputeColumn(value)
			i := slices.IndexFunc(bound.groups, func(key columnMeta) bool { return key.Name == value.Name })
			if !ok || i < 0 || item.typ != bound.groups[i].Type {
				return layout, false
			}
			layout.outputs = append(layout.outputs, i)
		case *Func:
			i := slices.Index(aggs, value)
			if i < 0 || item.typ != layout.results[i] {
				return layout, false
			}
			layout.outputs = append(layout.outputs, len(bound.groups)+i)
		default:
			return layout, false
		}
	}
	return layout, true
}

func (layout compactGroupedJoinLayout) run(ctx context.Context, bound arrowFixedBinding,
	read func(func(arrow.RecordBatch, int) error) (bool, error)) ([][]Value, bool, error) {
	index := make(map[compactGroupedJoinKey]int)
	var groups []compactGroupedJoinState
	limit := max(arrowFixedGroupLimit, bound.groupLimit)
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow fixed-point partial aggregates")
	handled, err := read(func(batch arrow.RecordBatch, rows int) error {
		columns, err := bound.partialColumns(batch, rows)
		if err != nil {
			return err
		}
		for row := range int(batch.NumRows()) {
			if err := fixedJoinCheckpoint(ctx, row); err != nil {
				return err
			}
			var key compactGroupedJoinKey
			for i, column := range columns.keys {
				if column.IsNull(row) {
					key.nulls |= 1 << i
					continue
				}
				value, err := decodeStored(string(column.Value(row)), bound.groups[i].Type)
				if err != nil {
					return invalid
				}
				key.values[i] = value.I
			}
			id, found := index[key]
			if !found {
				id = len(groups)
				if id == limit {
					return errArrowFixedBudget
				}
				index[key] = id
				groups = append(groups, compactGroupedJoinState{key: key})
			}
			group := &groups[id]
			for i, count := range columns.counts {
				n, values := count.Value(row), columns.values[i]
				if count.IsNull(row) || n < 0 || n > int64(rows) || values.IsNull(row) != (n == 0) {
					return invalid
				}
				if n > 0 {
					group.sums[i].add(values.Value(row))
				}
			}
		}
		return nil
	})
	if errors.Is(err, errArrowFixedBudget) {
		return nil, false, nil
	}
	if err != nil || !handled {
		return nil, handled, err
	}

	rows := make([][]Value, len(groups))
	width := len(layout.outputs)
	values := make([]Value, len(groups)*width)
	for i := range groups {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, true, err
		}
		group := &groups[i]
		var projected [2 * compactGroupedJoinWidth]Value
		for j, column := range bound.groups {
			projected[j] = nullValue(column.Type)
			if group.key.nulls&(1<<j) == 0 {
				projected[j] = intValue(column.Type, group.key.values[j])
			}
		}
		for j, result := range layout.results {
			value, err := compactGroupedJoinSum(&group.sums[j], result)
			if err != nil {
				return nil, true, invalidArg(err)
			}
			projected[len(bound.groups)+j] = value
		}
		row := values[i*width : (i+1)*width : (i+1)*width]
		for j, slot := range layout.outputs {
			row[j] = projected[slot]
		}
		rows[i] = row
	}
	return rows, true, nil
}

func compactGroupedJoinSum(sum *compactFixedCoefficient, result ColType) (Value, error) {
	if !sum.present {
		return nullValue(result), nil
	}
	if result.Kind == KindDecimal {
		return sum.value(result), nil
	}
	if sum.wide != nil && sum.wide.IsInt64() {
		return intValue(result, sum.wide.Int64()), nil
	}
	if sum.wide == nil {
		low := int64(sum.small.LowBits())
		if sum.small.HighBits() == low>>63 {
			return intValue(result, low), nil
		}
	}
	return Value{}, stateErr(stateNumericRange, "integer overflow in SUM")
}
