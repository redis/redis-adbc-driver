// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

const nativeGroupedDecimalSumOption = "REDIS_ARROW_NATIVE_GROUPED_DECIMAL_SUM"

func nativeGroupedDecimalSumType(bound arrowFixedBinding, aggs []*Func, types map[string]ColType) (ColType, bool) {
	if len(bound.groups) < 4 || len(bound.groups) > arrowPartialGroupMemoColumns ||
		len(aggs) != 1 || len(bound.types) != 1 || len(bound.spec.Reductions) != 1 {
		return ColType{}, false
	}
	agg, part, reduction := aggs[0], bound.types[0], bound.spec.Reductions[0]
	if agg.Name != "SUM" || agg.Star || agg.Distinct || agg.Filter != nil ||
		agg.WithinGroup || len(agg.OrderBy) != 0 || len(agg.Args) != 1 ||
		part.kind != KindDecimal || part.scale < 0 || reduction.Op != "sum" || reduction.When != nil {
		return ColType{}, false
	}
	result, err := inferType(agg, types, nil)
	return result, err == nil && result.Kind == KindDecimal && result.Precision > 0 && result.Scale == part.scale
}

type nativeGroupedDecimalSumGroup struct {
	rep map[string]Value
	sum compactFixedCoefficient
}

// Keep a single exact coefficient per group. The merge retains the ordinary
// typed SQL key and first representative; the memo only indexes complete,
// previously validated partial tuples. Result rows follow the existing route.
func mergeNativeGroupedDecimalSum(ctx context.Context, bound arrowFixedBinding, agg *Func, result ColType,
	read func(func(arrow.RecordBatch, int) error) (bool, error), finish *nativeGroupedDecimalTopK) ([]aggGroup, bool, error) {
	index := newNativeGroupedDecimalGroupIndex(ctx, bound)
	var groups []nativeGroupedDecimalSumGroup
	memo := newArrowFixedPartialGroupMemo[int](bound)
	groupValues := make([]Value, len(bound.groups))
	limit := max(arrowFixedGroupLimit, bound.groupLimit)
	var partialRows int64
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow fixed-point partial aggregates")
	handled, err := read(func(batch arrow.RecordBatch, rows int) error {
		columns, err := bound.partialColumns(batch, rows)
		if err != nil {
			return err
		}
		counts, values := columns.counts[0], columns.values[0]
		overBudget := false
		for row := range int(batch.NumRows()) {
			var id int
			var found bool
			if memo != nil {
				id, found = memo.lookup(columns.keys, row)
			}
			if !found {
				if !bound.decodePartialGroup(columns.keys, row, groupValues) {
					return invalid
				}
				var key nativeGroupedDecimalGroupKey
				key, id, found = index.find(groupValues, groups)
				if !found && len(groups) < limit {
					id, found = len(groups), true
					rep := make(map[string]Value, len(groupValues))
					for i, col := range bound.groups {
						rep[col.Name] = groupValues[i]
					}
					index.add(key, id)
					groups = append(groups, nativeGroupedDecimalSumGroup{rep: rep})
				}
				if found && memo != nil {
					memo.remember(columns.keys, row, id)
				}
			}
			count := counts.Value(row)
			if counts.IsNull(row) || count < 0 || count > int64(rows) || values.IsNull(row) != (count == 0) {
				return invalid
			}
			// Check the rest of this batch even on budget refusal. The
			// ordinary reader reports malformed partials before the cap.
			if !found {
				overBudget = true
			} else if count != 0 {
				groups[id].sum.add(values.Value(row))
			}
		}
		if overBudget {
			return errArrowFixedBudget
		}
		partialRows += batch.NumRows()
		return nil
	})
	if errors.Is(err, errArrowFixedBudget) {
		return nil, false, nil
	}
	if err != nil || !handled {
		return nil, handled, err
	}
	var out []aggGroup
	if finish != nil {
		if err := finish.finish(ctx, groups, result, len(bound.groups)+1); err != nil {
			return nil, true, err
		}
	} else {
		out = make([]aggGroup, len(groups))
		for i := range groups {
			if err := cancelled(ctx); err != nil {
				return nil, true, err
			}
			group := &groups[i]
			out[i] = aggGroup{rep: group.rep, results: map[*Func]Value{agg: group.sum.value(result)}}
		}
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.nativeGroupedDecimalSumPlans.Add(1)
		metrics.nativeGroupedDecimalSumPartials.Add(partialRows)
		metrics.nativeGroupedDecimalSumGroups.Add(int64(len(groups)))
		if finish != nil {
			metrics.nativeGroupedDecimalTopKPlans.Add(1)
			metrics.nativeGroupedDecimalTopKInputs.Add(int64(len(groups)))
			metrics.nativeGroupedDecimalTopKRows.Add(int64(len(finish.rows)))
		}
		metrics.nativeGroupedDecimalAnchorLookups.Add(index.anchorLookups)
		metrics.nativeGroupedDecimalAnchorSpillBuckets.Add(index.spillBuckets)
		if index.rowKeyFallback {
			metrics.nativeGroupedDecimalAnchorFallbacks.Add(1)
		}
		if memo != nil {
			metrics.managedFixedPartialGroupMemoHits.Add(memo.hits)
		}
	}
	return out, true, nil
}
