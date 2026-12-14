// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "math"

const arrowLocalIntegerORGroups = 8
const arrowLocalIntegerORLeaves = 16
const arrowLocalIntegerConjunctiveArmsOption = "REDIS_ARROW_LOCAL_INTEGER_CONJUNCTIVE_ARMS"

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
		col, predicate, ok := bindArrowLocalIntegerLeaf(meta, term, env)
		if !ok {
			return nil, nil, false
		}
		columns = append(columns, col)
		predicates = append(predicates, predicate)
	}
	return columns, predicates, true
}

func bindArrowLocalIntegerLeaf(meta *tableMeta, expr Expr, env *evalEnv) (columnMeta, arrowLocalIntegerPredicate, bool) {
	var col columnMeta
	var predicate arrowLocalIntegerPredicate
	leaf, ok := expr.(*Binary)
	if !ok || leaf.nested {
		return col, predicate, false
	}
	ref, op, constant, ok := comparison(leaf)
	if !ok || !isConstantTree(constant) || !foldable(constant) {
		return col, predicate, false
	}
	col, found := arrowFixedColumn(meta, ref)
	op, comparable := arrowComputeOperator(op)
	if !found || !col.Type.Kind.isInteger() || col.Type.Scale != 0 || col.Encoding != "" || !comparable {
		return col, predicate, false
	}
	v, err := env.eval(constant)
	if err != nil || v.Null || !v.T.Kind.isInteger() ||
		col.Type.Kind == KindInt16 && (v.I < math.MinInt16 || v.I > math.MaxInt16) ||
		col.Type.Kind == KindInt32 && (v.I < math.MinInt32 || v.I > math.MaxInt32) {
		return col, predicate, false
	}
	return col, arrowLocalIntegerPredicate{Op: op, Value: v.I}, true
}

// A positive disjunction of conjunctions is equivalent to the conjunction
// of all OR groups that take one leaf from each arm. The equivalence also
// holds for SQL UNKNOWN, so the module can keep using its TRUE-only filters.
// Check the full product against both remaining wire limits before binding.
// The caller proves there is exactly one input relation for all leaves.
func bindArrowLocalIntegerConjunctiveArms(meta *tableMeta, expr Expr, env *evalEnv,
	groupLimit, leafLimit int) ([][]columnMeta, [][]arrowLocalIntegerPredicate, bool) {
	var armBuffer [4]Expr
	arms, ok := splitArrowIntegerConnective(expr, "OR", armBuffer[:0])
	if !ok || len(arms) < 2 {
		return nil, nil, false
	}
	groupLimit = min(groupLimit, leafLimit/len(arms))
	var leaves [4][]Expr
	var leafBuffer [4][arrowLocalIntegerORGroups]Expr
	groups := 1
	for i, arm := range arms {
		leaves[i], ok = splitArrowIntegerConnective(arm, "AND", leafBuffer[i][:0])
		if !ok || groups > groupLimit/len(leaves[i]) {
			return nil, nil, false
		}
		groups *= len(leaves[i])
	}
	if groups < 2 {
		return nil, nil, false // the legacy flat OR binder owns this shape
	}
	var boundColumns [4][arrowLocalIntegerORGroups]columnMeta
	var boundPredicates [4][arrowLocalIntegerORGroups]arrowLocalIntegerPredicate
	for i := range arms {
		for j, leaf := range leaves[i] {
			boundColumns[i][j], boundPredicates[i][j], ok = bindArrowLocalIntegerLeaf(meta, leaf, env)
			if !ok {
				return nil, nil, false
			}
		}
	}
	columns := make([][]columnMeta, groups)
	predicates := make([][]arrowLocalIntegerPredicate, groups)
	columnSlots := make([]columnMeta, groups*len(arms))
	predicateSlots := make([]arrowLocalIntegerPredicate, groups*len(arms))
	for group := range groups {
		at := group * len(arms)
		columns[group] = columnSlots[at : at+len(arms)]
		predicates[group] = predicateSlots[at : at+len(arms)]
		combination := group
		for i := range arms {
			leaf := combination % len(leaves[i])
			combination /= len(leaves[i])
			columns[group][i] = boundColumns[i][leaf]
			predicates[group][i] = boundPredicates[i][leaf]
		}
	}
	return columns, predicates, true
}

func splitArrowIntegerConnective(expr Expr, op string, out []Expr) ([]Expr, bool) {
	var pending [arrowLocalIntegerORGroups]Expr
	pending[0] = expr
	for count := 1; count > 0; {
		count--
		term := pending[count]
		branch, ok := term.(*Binary)
		if !ok || branch.Op != op || branch.nested {
			out = append(out, term)
			continue
		}
		if len(out)+count+2 > cap(out) {
			return nil, false
		}
		pending[count], pending[count+1] = branch.R, branch.L
		count += 2
	}
	return out, true
}
