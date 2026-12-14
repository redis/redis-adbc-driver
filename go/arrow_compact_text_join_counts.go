// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

const compactTextJoinCountsOption = "REDIS_ARROW_COMPACT_TEXT_JOIN_COUNTS"
const compactTextJoinGroupLimit = 2048
const compactTextJoinKeyBytes = 256

// The native plan already proved types, visibility, and complete GROUP BY
// inputs. Admit a separate compact budget only for plain grouped COUNT(*)
// with a nonnegative HAVING threshold on one binary-comparable text key.
func bindCompactTextJoinCount(plan *selectPlan, bound arrowFixedBinding, program arrowTableJoinProgram, aggs []*Func) bool {
	if len(bound.groups) != 1 || len(aggs) == 0 || len(aggs) > 2 || len(bound.types) != len(aggs) ||
		len(program.Dimensions) != 0 || len(program.Keys) != 1 || program.Left ||
		len(program.TextFilters) != 1 || program.TextFilters[0].Op != "eq" ||
		plan.grouping != nil || plan.windowed() || len(plan.outerAggs) != 0 || len(plan.items) > 2 {
		return false
	}
	typ := bound.groups[0].Type
	if typ.Kind != KindString || typ.Fixed || typ.Alias != "" || typ.Collation != "" {
		return false
	}
	for _, f := range aggs {
		if f.Name != "COUNT" || !f.Star || f.Distinct || f.Filter != nil || f.WithinGroup || len(f.OrderBy) != 0 {
			return false
		}
	}
	test, ok := plan.having.(*Binary)
	if !ok || test.nested || test.Op != ">" && test.Op != ">=" {
		return false
	}
	count, ok := test.L.(*Func)
	limit, literal := test.R.(*Literal)
	if !ok || !literal || limit.Unknown || limit.V.Null || !limit.V.T.Kind.isInteger() || limit.V.I < 0 {
		return false
	}
	for _, f := range aggs {
		if f == count {
			return true
		}
	}
	return false
}

type compactTextJoinCount struct {
	key   string
	count int64
	null  bool
}

func mergeCompactTextJoinCounts(ctx context.Context, bound arrowFixedBinding, aggs []*Func,
	read func(func(arrow.RecordBatch, int) error) (bool, error)) ([]aggGroup, bool, error) {
	index := make(map[string]int)
	var groups []compactTextJoinCount
	nullIndex := -1
	capped := false
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow fixed-point partial aggregates")
	used, err := read(func(batch arrow.RecordBatch, rows int) error {
		part, err := bound.partialColumns(batch, rows)
		if err != nil {
			return err
		}
		keys, counts, values := part.keys[0], part.counts[0], part.values[0]
		remaining := int64(rows)
		for row := range int(batch.NumRows()) {
			if err := fixedJoinCheckpoint(ctx, row); err != nil {
				return err
			}
			n := counts.Value(row)
			if counts.IsNull(row) || n <= 0 || n > remaining || !values.IsNull(row) {
				return invalid
			}
			remaining -= n
			if capped {
				continue // Validate the remaining replies and complete the handle.
			}
			at := nullIndex
			null := keys.IsNull(row)
			if !null {
				key := keys.Value(row)
				if len(key) > compactTextJoinKeyBytes {
					capped = true
					continue
				}
				if i, found := index[string(key)]; found {
					at = i
				} else if len(groups) < compactTextJoinGroupLimit {
					at = len(groups)
					text := string(key)
					index[text] = at
					groups = append(groups, compactTextJoinCount{key: text})
				}
			} else if at < 0 && len(groups) < compactTextJoinGroupLimit {
				at, nullIndex = len(groups), len(groups)
				groups = append(groups, compactTextJoinCount{null: true})
			}
			if at < 0 || n > math.MaxInt64-groups[at].count {
				capped = true
				continue
			}
			groups[at].count += n
		}
		return nil
	})
	if err != nil || !used {
		return nil, used, err
	}
	if capped {
		return nil, false, nil
	}
	column := bound.groups[0]
	result := make([]aggGroup, 0, len(groups))
	for i, group := range groups {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, true, err
		}
		key := nullValue(column.Type)
		if !group.null {
			key, err = decodeStored(group.key, column.Type)
			if err != nil {
				return nil, true, invalid
			}
		}
		counts := make(map[*Func]Value, len(aggs))
		for _, agg := range aggs {
			counts[agg] = intValue(typeInt64, group.count)
		}
		result = append(result, aggGroup{rep: map[string]Value{column.Name: key}, results: counts})
	}
	return result, true, nil
}
