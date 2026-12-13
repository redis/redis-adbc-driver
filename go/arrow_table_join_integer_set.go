// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "slices"

const arrowTableJoinIntegerSetLimit = 16

type arrowTableJoinIntegerSet struct {
	Field  int     `json:"field"`
	Values []int64 `json:"values"`
}

// SQL literal IN is an OR tree. Admit only exact equality against one
// integer column. NULL or noninteger inputs retain the ordinary evaluator.
func bindArrowTableJoinIntegerSet(meta *tableMeta, expr Expr) (columnMeta, []int64, bool) {
	root, ok := expr.(*Binary)
	if !ok || root.Op != "OR" || root.nested {
		return columnMeta{}, nil, false
	}
	stack := []Expr{expr}
	var values []int64
	var column columnMeta
	for len(stack) != 0 {
		term := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if b, ok := term.(*Binary); ok && b.Op == "OR" && !b.nested {
			if len(stack)+len(values)+2 > arrowTableJoinIntegerSetLimit {
				return columnMeta{}, nil, false
			}
			stack = append(stack, b.R, b.L)
			continue
		}
		ref, op, raw, ok := comparison(term)
		if !ok || op != "=" || term.(*Binary).nested {
			return columnMeta{}, nil, false
		}
		value, literal := raw.(*Literal)
		col, named := arrowFixedColumn(meta, ref)
		if !named || !col.Type.Kind.isInteger() || !literal ||
			value.Unknown || value.V.Null || !value.V.T.Kind.isInteger() || len(values) != 0 && col != column {
			return columnMeta{}, nil, false
		}
		column = col
		values = append(values, value.V.I)
	}
	slices.Sort(values)
	return column, slices.Compact(values), true
}
