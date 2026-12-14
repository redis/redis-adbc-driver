// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "slices"

const arrowMixedWhereGroups = 2
const arrowMixedWhereArms = 4
const arrowMixedWhereLeaves = 32

type arrowMixedWhereAtom struct {
	Field  int      `json:"field"`
	Kind   string   `json:"kind"`
	Op     string   `json:"op,omitempty"`
	Value  *string  `json:"value,omitempty"`
	Values []string `json:"values,omitempty"`
}

type arrowMixedWhereLeaf struct {
	column columnMeta
	atom   arrowMixedWhereAtom
}

// Conserve the joined graph by hoisting only exact terms which occur in every
// OR arm. A cross-relation equality left in even one arm refuses the rewrite.
func bindArrowMixedWhereGroup(meta *tableMeta, expr Expr, env *evalEnv) ([][]arrowMixedWhereLeaf, []Expr, bool) {
	if root, ok := expr.(*Binary); !ok || root.Op != "OR" || root.nested {
		return nil, nil, false
	}
	jp := meta.join
	pending := []Expr{expr}
	var clauses [][]Expr
	var rawLeaves int
	for len(pending) != 0 {
		last := len(pending) - 1
		term := pending[last]
		pending = pending[:last]
		if arm, ok := term.(*Binary); ok && arm.Op == "OR" && !arm.nested {
			if len(pending)+len(clauses)+2 > arrowMixedWhereArms {
				return nil, nil, false
			}
			pending = append(pending, arm.R, arm.L)
			continue
		}
		leaves := conjuncts(term, nil)
		rawLeaves += len(leaves)
		if rawLeaves > 48 {
			return nil, nil, false
		}
		clauses = append(clauses, leaves)
	}
	var common []Expr
	for _, term := range clauses[0] {
		all := true
		for _, clause := range clauses[1:] {
			if !slices.ContainsFunc(clause, func(other Expr) bool { return exprEqual(term, other) }) {
				all = false
				break
			}
		}
		if !all {
			continue
		}
		if edge, ok := snowflakeEdgeOf(jp, term); ok {
			column, found := arrowFixedColumn(meta, &ColumnRef{Name: edge.aCol})
			if !found || !column.Type.Kind.isInteger() {
				return nil, nil, false
			}
		} else if _, ok := bindArrowMixedWhereAtom(meta, term, env); !ok {
			return nil, nil, false
		}
		if !slices.ContainsFunc(common, func(other Expr) bool { return exprEqual(term, other) }) {
			common = append(common, term)
		}
	}
	owners := uint32(0)
	group := make([][]arrowMixedWhereLeaf, 0, len(clauses))
	for _, clause := range clauses {
		var arm []arrowMixedWhereLeaf
		for _, term := range clause {
			if slices.ContainsFunc(common, func(other Expr) bool { return exprEqual(term, other) }) {
				continue
			}
			leaf, ok := bindArrowMixedWhereAtom(meta, term, env)
			relations, movable := jp.itemsOf(term)
			if !ok || !movable || len(relations) != 1 {
				return nil, nil, false
			}
			owners |= 1 << relations[0]
			arm = append(arm, leaf)
		}
		if len(arm) == 0 {
			return nil, nil, false
		}
		group = append(group, arm)
	}
	return group, common, owners != 0 && owners&(owners-1) != 0
}

func bindArrowMixedWhereAtom(meta *tableMeta, term Expr, env *evalEnv) (arrowMixedWhereLeaf, bool) {
	var leaf arrowMixedWhereLeaf
	if column, filter, ok := bindArrowMultiJoinText(meta, term, true); ok && column.Encoding == "" {
		switch {
		case filter.Op == "eq":
			return arrowMixedWhereLeaf{column: column, atom: arrowMixedWhereAtom{Kind: "text_eq", Value: filter.Value}}, true
		case filter.Op == "in" && len(filter.Values) <= 8:
			return arrowMixedWhereLeaf{column: column, atom: arrowMixedWhereAtom{Kind: "text_in", Values: filter.Values}}, true
		}
		return leaf, false
	}
	test, ok := term.(*Binary)
	if !ok || test.nested {
		return leaf, false
	}
	ref, op, expr, ok := comparison(test)
	if !ok || !isConstantTree(expr) || !foldable(expr) {
		return leaf, false
	}
	column, present := arrowFixedColumn(meta, ref)
	op, compare := arrowComputeOperator(op)
	if !present || column.Encoding != "" || !arrowFixedComparable(column.Type) || column.Type.Kind == KindDate || !compare {
		return leaf, false
	}
	value, err := env.eval(expr)
	if err != nil || value.Null || !value.T.Kind.isInteger() && value.T.Kind != KindDecimal {
		return leaf, false
	}
	coefficient, scale, _ := asDecimal(value)
	if coefficient == nil {
		return leaf, false
	}
	exact := rescaleDecimal(coefficient, scale, column.Type.Scale)
	if rescaleDecimal(exact, column.Type.Scale, scale).Cmp(coefficient) != 0 || decimalDigits(exact) > 38 {
		return leaf, false
	}
	raw := exact.String()
	return arrowMixedWhereLeaf{column: column,
		atom: arrowMixedWhereAtom{Kind: "numeric", Op: op, Value: &raw}}, true
}
