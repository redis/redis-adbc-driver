// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
)

// Keep one fixed-width hash key per distinct right key and one link per
// right row. Building in reverse retains the original order of duplicates.
type fixedWidthJoinIndex struct {
	left     []fixedJoinColumn
	first    map[[2]int64]int
	next     []int
	dense    []int
	base     uint64
	disjoint bool
}

type fixedJoinColumn struct {
	name string
	kind Kind
}

func fixedJoinTuple(row map[string]Value, cols []fixedJoinColumn) (key [2]int64, matchable, supported bool) {
	for i, col := range cols {
		v, present := row[col.name]
		if !present || v.Null {
			return key, false, true
		}
		if v.T.Alias != "" {
			return key, false, false
		}
		switch col.kind {
		case KindInt64:
			if !v.T.Kind.isInteger() {
				return key, false, false
			}
		case KindDate:
			// Dates in the Date32 domain have unique legacy text keys.
			if v.T.Kind != KindDate || v.I < math.MinInt32 || v.I > math.MaxInt32 {
				return key, false, false
			}
		}
		key[i] = v.I
	}
	return key, true, true
}

func buildFixedWidthJoinIndex(env *evalEnv, left, right []map[string]Value, pairs []equiPair) (*fixedWidthJoinIndex, error) {
	if len(left) < 1024 || len(right) < 1024 || len(pairs) < 1 || len(pairs) > 2 ||
		(env.ctx != nil && env.ctx.Value(retainedAllocationKey{}) != nil) {
		return nil, nil
	}
	var leftCols, rightCols [2]fixedJoinColumn
	for i, pair := range pairs {
		l, lok := pair.left.(*ColumnRef)
		r, rok := pair.right.(*ColumnRef)
		if !lok || !rok || l.whole != nil || r.whole != nil || l.Outer != 0 || r.Outer != 0 {
			return nil, nil
		}
		lt, lok := env.types[l.Name]
		rt, rok := env.types[r.Name]
		if !lok || !rok || lt.Alias != "" || rt.Alias != "" {
			return nil, nil
		}
		switch {
		case lt.Kind.isInteger() && rt.Kind.isInteger():
			leftCols[i] = fixedJoinColumn{l.Name, KindInt64}
			rightCols[i] = fixedJoinColumn{r.Name, KindInt64}
		case lt.Kind == KindDate && rt.Kind == KindDate:
			leftCols[i] = fixedJoinColumn{l.Name, KindDate}
			rightCols[i] = fixedJoinColumn{r.Name, KindDate}
		default:
			return nil, nil
		}
	}
	leftKeys, rightKeys := leftCols[:len(pairs)], rightCols[:len(pairs)]
	singleInteger := len(leftKeys) == 1 && leftKeys[0].kind == KindInt64
	dense := singleInteger && arrowReadOptimizationEnabled("REDIS_DENSE_MATERIALIZED_JOIN")
	disjoint := singleInteger && arrowReadOptimizationEnabled("REDIS_DISJOINT_MATERIALIZED_JOIN")
	var leftRange, rightRange fixedJoinRange
	for i, row := range left {
		if err := fixedJoinCheckpoint(env.ctx, i); err != nil {
			return nil, err
		}
		key, matchable, supported := fixedJoinTuple(row, leftKeys)
		if !supported {
			return nil, nil
		}
		if disjoint && matchable {
			leftRange.add(key[0])
		}
	}
	index := &fixedWidthJoinIndex{left: leftKeys}
	if dense || disjoint {
		for i, row := range right {
			if err := fixedJoinCheckpoint(env.ctx, i); err != nil {
				return nil, err
			}
			key, matchable, supported := fixedJoinTuple(row, rightKeys)
			if !supported {
				return nil, nil
			}
			if matchable {
				rightRange.add(key[0])
			}
		}
		if disjoint && !leftRange.overlaps(rightRange) {
			index.disjoint = true
			return index, nil
		}
		if dense && rightRange.present {
			span := uint64(rightRange.max) - uint64(rightRange.min)
			if span < uint64(min(len(right), 1<<19)*2) {
				index.base = uint64(rightRange.min)
				index.dense = make([]int, int(span)+1)
			}
		}
	}
	if index.dense == nil {
		index.first = make(map[[2]int64]int)
	}
	index.next = make([]int, len(right))
	for j := len(right) - 1; j >= 0; j-- {
		if err := fixedJoinCheckpoint(env.ctx, j); err != nil {
			return nil, err
		}
		key, matchable, supported := fixedJoinTuple(right[j], rightKeys)
		if !supported {
			return nil, nil
		}
		if matchable {
			index.prepend(key, j)
		}
	}
	return index, nil
}

type fixedJoinRange struct {
	min, max int64
	present  bool
}

func (r *fixedJoinRange) add(key int64) {
	if !r.present {
		r.min, r.max, r.present = key, key, true
		return
	}
	r.min, r.max = min(r.min, key), max(r.max, key)
}

func (r fixedJoinRange) overlaps(s fixedJoinRange) bool {
	return r.present && s.present && r.min <= s.max && s.min <= r.max
}

func (index *fixedWidthJoinIndex) prepend(key [2]int64, row int) {
	if index.dense == nil {
		index.next[row], index.first[key] = index.first[key], row+1
		return
	}
	at := uint64(key[0]) - index.base
	index.next[row], index.dense[at] = index.dense[at], row+1
}

func (index *fixedWidthJoinIndex) head(key [2]int64) int {
	if index.dense == nil {
		return index.first[key]
	}
	at := uint64(key[0]) - index.base
	if at >= uint64(len(index.dense)) {
		return 0
	}
	return index.dense[at]
}

func fixedJoinCheckpoint(ctx context.Context, i int) error {
	if i&1023 == 0 {
		return cancelled(ctx)
	}
	return nil
}
