// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "math"

const arrowLocalIntegerORGroups = 8
const arrowLocalIntegerORLeaves = 16

type arrowLocalIntegerPredicate struct {
	Field int    `json:"field"`
	Op    string `json:"op"`
	Value int64  `json:"value"`
}

// Only a positive WHERE disjunction over direct integer columns can enter
// the relation-local filter. Fold independent constants and retain their
// signed value without any range endpoint adjustment.
func bindArrowLocalIntegerOR(meta *tableMeta, expr Expr, env *evalEnv) ([]columnMeta, []arrowLocalIntegerPredicate, bool) {
	root, ok := expr.(*Binary)
	if !ok || root.Op != "OR" || root.nested {
		return nil, nil, false
	}
	pending := []Expr{root}
	var columns []columnMeta
	var predicates []arrowLocalIntegerPredicate
	for len(pending) > 0 {
		last := len(pending) - 1
		term := pending[last]
		pending = pending[:last]
		if branch, ok := term.(*Binary); ok && branch.Op == "OR" && !branch.nested {
			if len(pending)+len(predicates)+2 > arrowLocalIntegerORLeaves {
				return nil, nil, false
			}
			pending = append(pending, branch.R, branch.L)
			continue
		}
		comparisonLeaf, ok := term.(*Binary)
		if !ok || comparisonLeaf.nested {
			return nil, nil, false
		}
		ref, op, constant, ok := comparison(comparisonLeaf)
		if !ok || !isConstantTree(constant) || !foldable(constant) {
			return nil, nil, false
		}
		col, found := arrowFixedColumn(meta, ref)
		op, comparable := arrowComputeOperator(op)
		if !found || !col.Type.Kind.isInteger() || col.Type.Scale != 0 || col.Encoding != "" || !comparable {
			return nil, nil, false
		}
		v, err := env.eval(constant)
		if err != nil || v.Null || !v.T.Kind.isInteger() ||
			col.Type.Kind == KindInt16 && (v.I < math.MinInt16 || v.I > math.MaxInt16) ||
			col.Type.Kind == KindInt32 && (v.I < math.MinInt32 || v.I > math.MaxInt32) {
			return nil, nil, false
		}
		columns = append(columns, col)
		predicates = append(predicates, arrowLocalIntegerPredicate{Op: op, Value: v.I})
	}
	return columns, predicates, true
}
