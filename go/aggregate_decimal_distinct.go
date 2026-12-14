// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/big"
	"os"
	"strings"
)

const decimalDistinctCoefficientLimit = 4096

type decimalDistinct struct {
	typ          ColType
	coefficients map[int64]struct{}
	keys         map[string]struct{}
}

func (d *decimalDistinct) add(v Value) {
	if v.Null {
		return
	}
	if d.keys == nil && v.T.Kind == KindDecimal && v.T.Scale == d.typ.Scale &&
		v.D != nil && v.D.IsInt64() {
		coefficient := v.D.Int64()
		if _, exists := d.coefficients[coefficient]; exists {
			return
		}
		if len(d.coefficients) < decimalDistinctCoefficientLimit {
			d.coefficients[coefficient] = struct{}{}
			return
		}
	}
	if d.keys == nil {
		// Keep SQL equality when the compact table fills or a coefficient
		// requires the general numeric key encoding.
		d.keys = make(map[string]struct{}, len(d.coefficients)+1)
		for coefficient := range d.coefficients {
			d.addKey(decimalValue(big.NewInt(coefficient), d.typ.Precision, d.typ.Scale))
		}
		d.coefficients = nil
	}
	d.addKey(v)
}

func (d *decimalDistinct) addKey(v Value) {
	var key strings.Builder
	writeKey(&key, v)
	d.keys[key.String()] = struct{}{}
}

func bindDecimalDistinctAggregate(meta *tableMeta, aggs []*Func) (columnMeta, [3]int, bool) {
	var column columnMeta
	positions := [3]int{-1, -1, -1}
	if len(aggs) != len(positions) {
		return column, positions, false
	}
	for i, f := range aggs {
		if f.Star || len(f.Args) != 1 || f.Filter != nil || f.WithinGroup || len(f.OrderBy) != 0 ||
			f.Nulls != NullsUnspecified || f.JSON != nil {
			return column, positions, false
		}
		ref, ok := f.Args[0].(*ColumnRef)
		if !ok || ref.Outer != 0 || ref.item != "" || ref.outerAgg != nil || ref.whole != nil {
			return column, positions, false
		}
		if i == 0 {
			column, ok = meta.column(ref.Name)
			if !ok || column.Type.Kind != KindDecimal || column.Type.Precision < 1 || column.Type.Precision > 18 ||
				column.Encoding != "" || column.MissingThrough != 0 {
				return column, positions, false
			}
		} else if ref.Name != column.Name {
			return column, positions, false
		}
		var slot int
		switch {
		case f.Name == "AVG" && !f.Distinct:
			slot = 0
		case f.Name == "COUNT" && !f.Distinct:
			slot = 1
		case f.Name == "COUNT" && f.Distinct:
			slot = 2
		default:
			return column, positions, false
		}
		if positions[slot] != -1 {
			return column, positions, false
		}
		positions[slot] = i
	}
	return column, positions, true
}

func (e *executor) scanDecimalDistinctAggregate(ctx context.Context, req scanRequest, params []Value, aggs []*Func, accs []*accumulator) (bool, error) {
	if os.Getenv("REDIS_ARROW_TYPED_DECIMAL_DISTINCT") != "1" || !e.scalarCohortSource(ctx, req.meta) {
		return false, nil
	}
	column, positions, ok := bindDecimalDistinctAggregate(req.meta, aggs)
	if !ok {
		return false, nil
	}
	req.aggregateInputs = true
	position := positions[0]
	distinct := decimalDistinct{typ: column.Type, coefficients: make(map[int64]struct{})}
	avg := newAccumulator(aggs[position])
	items := aggregateInputItems(req.meta, aggs[position:position+1])
	handled, err := e.scanAggregateProjection(ctx, req, params, items, func(values []Value) error {
		if err := cancelled(ctx); err != nil {
			return err
		}
		value := values[0]
		avg.add(value)
		distinct.add(value)
		return nil
	})
	if !handled || err != nil {
		return handled, err
	}
	accs[position] = avg
	accs[positions[1]].count = avg.count
	accs[positions[2]].count = int64(len(distinct.coefficients) + len(distinct.keys))
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.typedDecimalDistinctScans.Add(1)
	}
	return true, nil
}
