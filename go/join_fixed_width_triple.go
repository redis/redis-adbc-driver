// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

const fixedWidthTripleJoinOption = "REDIS_FIXED_WIDTH_TRIPLE_MATERIALIZED_JOIN"
const fixedWidthTripleJoinRows = 128 * 1024

type fixedWidthTripleJoinIndex struct {
	left  [3]string
	first map[[3]int64]int
	next  []int
}

func fixedJoinTriple(row map[string]Value, columns [3]string) (key [3]int64, matchable, supported bool) {
	for i, name := range columns {
		value, ok := row[name]
		if !ok || value.Null {
			return key, false, true
		}
		if !value.T.Kind.isInteger() || value.T.Alias != "" {
			return key, false, false
		}
		key[i] = value.I
	}
	return key, true, true
}

func buildFixedWidthTripleJoinIndex(env *evalEnv, left, right []map[string]Value,
	pairs []equiPair) (*fixedWidthTripleJoinIndex, error) {
	if len(pairs) != 3 || len(left) < 1024 || len(right) < 1024 ||
		len(left) > fixedWidthTripleJoinRows-len(right) ||
		(env.ctx != nil && env.ctx.Value(retainedAllocationKey{}) != nil) {
		return nil, nil
	}
	var leftCols, rightCols [3]string
	for i, pair := range pairs {
		l, lok := arrowComputeColumn(pair.left)
		r, rok := arrowComputeColumn(pair.right)
		if !lok || !rok {
			return nil, nil
		}
		lt, rt := env.types[l.Name], env.types[r.Name]
		if !lt.Kind.isInteger() || !rt.Kind.isInteger() || lt.Alias != "" || rt.Alias != "" {
			return nil, nil
		}
		leftCols[i], rightCols[i] = l.Name, r.Name
	}
	// Preflight values before the join produces any output. A reply with
	// a different decoded kind retains the established SQL key path.
	for i, row := range left {
		if err := fixedJoinCheckpoint(env.ctx, i); err != nil {
			return nil, err
		}
		if _, _, supported := fixedJoinTriple(row, leftCols); !supported {
			return nil, nil
		}
	}
	index := &fixedWidthTripleJoinIndex{left: leftCols, first: make(map[[3]int64]int), next: make([]int, len(right))}
	for j := len(right) - 1; j >= 0; j-- {
		if err := fixedJoinCheckpoint(env.ctx, j); err != nil {
			return nil, err
		}
		key, matchable, supported := fixedJoinTriple(right[j], rightCols)
		if !supported {
			return nil, nil
		}
		if matchable {
			// Reverse insertion preserves the input order of duplicates.
			index.next[j], index.first[key] = index.first[key], j+1
		}
	}
	return index, nil
}
