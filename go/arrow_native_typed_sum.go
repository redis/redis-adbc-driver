// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"os"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

type nativeTypedSumKey struct {
	key  int64
	null bool
}

type nativeTypedSumGroup struct {
	key nativeTypedSumKey
	sum compactFixedCoefficient
}

func nativeTypedSumType(ctx context.Context, bound arrowFixedBinding, aggs []*Func, types map[string]ColType) (ColType, bool) {
	if len(bound.groups) != 1 || !bound.groups[0].Type.Kind.isInteger() ||
		len(aggs) == 0 || len(aggs) > 4 || len(bound.types) != len(aggs) || len(bound.spec.Reductions) != len(aggs) ||
		!arrowProfileOptimization(ctx, "REDIS_ARROW_NATIVE_TYPED_SUM_MERGE") {
		return ColType{}, false
	}
	for i, agg := range aggs {
		if _, plain := groupedHavingSum(agg); !plain || !exprEqual(agg.Args[0], aggs[0].Args[0]) ||
			bound.types[i].kind != KindDecimal || bound.types[i].scale != bound.types[0].scale ||
			bound.spec.Reductions[i].Op != "sum" || bound.spec.Reductions[i].When != nil {
			return ColType{}, false
		}
	}
	result, err := inferType(aggs[0], types, nil)
	return result, err == nil && result.Kind == KindDecimal && result.Scale == bound.types[0].scale
}

// The native reply contains exact coefficients at the result scale. Keep
// nullable integer keys and those coefficients until the ordinary executor
// takes over for subtotal reuse, HAVING, ordering and output.
func readNativeTypedSum(ctx context.Context, bound arrowFixedBinding,
	read func(func(arrow.RecordBatch, int) error) (bool, error)) ([]nativeTypedSumGroup, bool, error) {
	keyColumn := bound.groups[0]
	index := make(map[nativeTypedSumKey]int)
	var groups []nativeTypedSumGroup
	limit := max(arrowFixedGroupLimit, bound.groupLimit)
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow fixed-point partial aggregates")
	handled, err := read(func(batch arrow.RecordBatch, rows int) error {
		columns, err := bound.partialColumns(batch, rows)
		if err != nil {
			return err
		}
		keys, counts, values := columns.keys[0], columns.counts[0], columns.values[0]
		for row := range int(batch.NumRows()) {
			if err := fixedJoinCheckpoint(ctx, row); err != nil {
				return err
			}
			key := nativeTypedSumKey{null: keys.IsNull(row)}
			if !key.null {
				value, err := decodeStored(string(keys.Value(row)), keyColumn.Type)
				if err != nil {
					return invalid
				}
				key.key = value.I
			}
			count := counts.Value(row)
			if counts.IsNull(row) || count < 0 || count > int64(rows) || values.IsNull(row) != (count == 0) {
				return invalid
			}
			id, found := index[key]
			if !found {
				id = len(groups)
				if id == limit {
					return errArrowFixedBudget
				}
				index[key] = id
				groups = append(groups, nativeTypedSumGroup{key: key})
			}
			if count > 0 {
				groups[id].sum.add(values.Value(row))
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
	return groups, true, nil
}

func (group nativeTypedSumGroup) keyValue(typ ColType) Value {
	if group.key.null {
		return nullValue(typ)
	}
	return intValue(typ, group.key.key)
}

func finishNativeTypedSumGroups(ctx context.Context, keyColumn columnMeta, aggs []*Func,
	result ColType, groups []nativeTypedSumGroup) ([]aggGroup, error) {
	out := make([]aggGroup, len(groups))
	for i := range groups {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		group := &groups[i]
		key := group.keyValue(keyColumn.Type)
		value := group.sum.value(result)
		results := make(map[*Func]Value, len(aggs))
		for _, agg := range aggs {
			results[agg] = value
		}
		out[i] = aggGroup{rep: map[string]Value{keyColumn.Name: key}, results: results}
	}
	return out, nil
}

func nativeGroupPhaseMetrics(ctx context.Context) *arrowHashScanMetrics {
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if m != nil && os.Getenv("REDIS_ARROW_NATIVE_GROUP_PHASE_TIMING") == "1" {
		return m
	}
	return nil
}
