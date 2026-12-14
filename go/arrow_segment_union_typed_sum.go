// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

const segmentUnionTypedSumOption = "REDIS_ARROW_SEGMENT_UNION_TYPED_SUM"

type segmentUnionTypedSumKey struct{}

type segmentUnionTypedSumGroup struct {
	key  int64
	null bool
	sum  compactFixedCoefficient
}

// A capture belongs to one already bound fact branch. It contains no data
// until the native reader has consumed and validated the complete branch.
type segmentUnionTypedSum struct {
	fact     *tableMeta
	agg      *Func
	key      string
	result   ColType
	groups   []segmentUnionTypedSumGroup
	complete bool
}

func newSegmentUnionTypedSum(leaf segmentUnionGroupLeaf) *segmentUnionTypedSum {
	result, err := inferType(leaf.sum, leaf.plan.meta.types(), nil)
	if err != nil || result.Kind != KindDecimal {
		return nil
	}
	return &segmentUnionTypedSum{fact: leaf.plan.meta, agg: leaf.sum, key: leaf.key.Name, result: result}
}

func (c *segmentUnionTypedSum) matches(fact *tableMeta, bound arrowFixedBinding, aggs []*Func) bool {
	return c != nil && c.fact == fact && !c.complete && len(aggs) == 1 && aggs[0] == c.agg &&
		len(bound.groups) == 1 && bound.groups[0].Name == c.key && bound.groups[0].Type.Kind.isInteger() &&
		len(bound.types) == 1 && bound.types[0].kind == KindDecimal && bound.types[0].scale == c.result.Scale &&
		len(bound.spec.Reductions) == 1 && bound.spec.Reductions[0].Op == "sum" && bound.spec.Reductions[0].When == nil
}

func (c *segmentUnionTypedSum) read(ctx context.Context, bound arrowFixedBinding,
	read func(func(arrow.RecordBatch, int) error) (bool, error),
) (bool, error) {
	column := bound.groups[0].Type
	index := make(map[int64]int)
	nullGroup := -1
	var groups []segmentUnionTypedSumGroup
	limit := max(arrowFixedGroupLimit, bound.groupLimit)
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow fixed-point partial aggregates")
	used, err := read(func(batch arrow.RecordBatch, rows int) error {
		columns, err := bound.partialColumns(batch, rows)
		if err != nil {
			return err
		}
		keys, counts, values := columns.keys[0], columns.counts[0], columns.values[0]
		for i := range int(batch.NumRows()) {
			var id int
			if keys.IsNull(i) {
				if nullGroup < 0 {
					nullGroup = len(groups)
					groups = append(groups, segmentUnionTypedSumGroup{null: true})
				}
				id = nullGroup
			} else {
				v, err := decodeStored(string(keys.Value(i)), column)
				if err != nil {
					return invalid
				}
				var found bool
				id, found = index[v.I]
				if !found {
					id = len(groups)
					index[v.I] = id
					groups = append(groups, segmentUnionTypedSumGroup{key: v.I})
				}
			}
			count := counts.Value(i)
			if counts.IsNull(i) || count < 0 || count > int64(rows) || values.IsNull(i) != (count == 0) {
				return invalid
			}
			if count > 0 {
				groups[id].sum.add(values.Value(i))
			}
		}
		// Preserve malformed-reply precedence within a batch, just like
		// mergeArrowFixedGroupStates before it tests the group budget.
		if len(groups) > limit {
			return errArrowFixedBudget
		}
		return nil
	})
	// The shared native reader owns command and transport error
	// classification. As in the ordinary merger, only the local group
	// budget changes a used path to a decline.
	if errors.Is(err, errArrowFixedBudget) {
		return false, nil
	}
	if err != nil || !used {
		return used, err
	}
	if len(groups) != 0 {
		if err := cancelled(ctx); err != nil {
			return true, err
		}
	}
	c.groups, c.complete = groups, true
	return true, nil
}
