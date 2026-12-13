// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
)

// Keep one fixed-width hash key per distinct right key and one link per
// right row. Building in reverse retains the original order of duplicates.
type fixedWidthFullIndex struct {
	left  []fixedJoinColumn
	first map[[2]int64]int
	next  []int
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

func buildFixedWidthFullIndex(env *evalEnv, left, right []map[string]Value, pairs []equiPair) (*fixedWidthFullIndex, error) {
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
	for i, row := range left {
		if err := fixedJoinCheckpoint(env.ctx, i); err != nil {
			return nil, err
		}
		if _, _, ok := fixedJoinTuple(row, leftKeys); !ok {
			return nil, nil
		}
	}
	index := &fixedWidthFullIndex{
		left:  leftKeys,
		first: make(map[[2]int64]int),
		next:  make([]int, len(right)),
	}
	for j := len(right) - 1; j >= 0; j-- {
		if err := fixedJoinCheckpoint(env.ctx, j); err != nil {
			return nil, err
		}
		key, matchable, supported := fixedJoinTuple(right[j], rightKeys)
		if !supported {
			return nil, nil
		}
		if matchable {
			index.next[j], index.first[key] = index.first[key], j+1
		}
	}
	return index, nil
}

func fixedJoinCheckpoint(ctx context.Context, i int) error {
	if i&1023 == 0 {
		return cancelled(ctx)
	}
	return nil
}
