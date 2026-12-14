// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"slices"
)

const arrowMixedWhereGroups = 2
const arrowMixedWhereArms = 4
const arrowMixedWhereLeaves = 32
const arrowMixedWherePrefixTerms = 12
const arrowMixedWherePrefixOption = "REDIS_ARROW_MIXED_WHERE_PREFIX_ARMS"

func (c *directRedisClient) mixedWherePrefixEnabled() bool {
	return c.segmentJoinMixedWherePrefix && os.Getenv(arrowMixedWherePrefixOption) == "1"
}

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

// Coalesce complete, homogeneous OR subtrees before counting V14 arms.
// Leave conjunctive arm factoring and the legacy cap with the V13 binder.
func bindArrowMixedWherePrefixGroup(meta *tableMeta, expr Expr, env *evalEnv) ([][]arrowMixedWhereLeaf, bool, bool) {
	root, ok := expr.(*Binary)
	if !ok || root.nested || root.Op != "OR" {
		return nil, false, false
	}
	var group [][]arrowMixedWhereLeaf
	var owners uint32
	var hasPrefix bool
	var membership *arrowMixedWhereMembership
	membershipAt := -1
	allowMembership := os.Getenv(arrowMixedWhereMembershipOption) == "1"
	types := meta.types()
	pending := []Expr{expr}
	for len(pending) != 0 {
		last := len(pending) - 1
		term := pending[last]
		pending = pending[:last]
		leaf, bound := bindArrowMixedWherePrefixAtom(meta, types, term)
		if !bound {
			leaf, bound = bindArrowMixedWhereAtom(meta, term, env)
		}
		if !bound && allowMembership && membership == nil {
			if candidate := bindArrowMixedWhereMembership(meta, term, env); candidate != nil {
				membership = candidate
				membershipAt = len(group)
				leaf.column, bound = candidate.column, true
			}
		}
		if !bound {
			or, ok := term.(*Binary)
			if !ok || or.nested || or.Op != "OR" || len(pending)+len(group)+2 > arrowMixedWhereArms {
				return nil, false, false
			}
			pending = append(pending, or.R, or.L)
			continue
		}
		relations, movable := meta.join.itemsOf(term)
		if !movable || len(relations) != 1 {
			return nil, false, false
		}
		owners |= 1 << relations[0]
		if leaf.atom.Kind == "text_prefix_in" {
			if hasPrefix {
				return nil, false, false
			}
			hasPrefix = true
		}
		group = append(group, []arrowMixedWhereLeaf{leaf})
	}
	if !hasPrefix || len(group) < 2 || owners&(owners-1) == 0 {
		return nil, false, false
	}
	if membership != nil {
		arms, ok := membership.read(env)
		if !ok || len(group)-1+len(arms) > arrowMixedWhereArms {
			return nil, false, false
		}
		group = slices.Replace(group, membershipAt, membershipAt+1, arms...)
	}
	return group, membership != nil, true
}

func bindArrowMixedWherePrefixAtom(meta *tableMeta, types map[string]ColType, term Expr) (arrowMixedWhereLeaf, bool) {
	var terms [arrowMixedWherePrefixTerms]Expr
	spec, ok := scanPrefixListWithBuffer(term, types, terms[:])
	if !ok || spec.hasNull || spec.length < 1 || spec.length > 16 || len(spec.values) == 0 {
		return arrowMixedWhereLeaf{}, false
	}
	column, ok := arrowFixedColumn(meta, spec.column)
	if !ok || column.Encoding != "" {
		return arrowMixedWhereLeaf{}, false
	}
	for _, term := range terms {
		if term == nil {
			break
		}
		if !exprEqual(term.(*Binary).L, spec.expression) {
			return arrowMixedWhereLeaf{}, false
		}
	}
	values := make([]string, 0, len(spec.values))
	for value := range spec.values {
		if len(value) != spec.length {
			return arrowMixedWhereLeaf{}, false
		}
		for i := range len(value) {
			if value[i] > 127 {
				return arrowMixedWhereLeaf{}, false
			}
		}
		values = append(values, value)
	}
	slices.Sort(values)
	return arrowMixedWhereLeaf{column: column, atom: arrowMixedWhereAtom{Kind: "text_prefix_in", Values: values}}, true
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
