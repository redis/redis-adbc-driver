// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"slices"
	"strings"
)

const localJoinDisjunctionOption = "REDIS_ARROW_LOCAL_JOIN_DISJUNCTION"
const localJoinDisjunctionBound = 8
const localJoinDisjunctionTerms = 16

// pushdownConjuncts exposes conditions implied by every branch of a safe OR,
// without rewriting the predicate. In particular, TPC-H Q19 repeats its join
// equality and ship filters in three branches. Keeping the OR as a residual
// preserves its complete SQL semantics; planPushdown still checks null-supplying
// and isolated join boundaries for each additional condition.
func (jp *joinPlan) pushdownConjuncts(ctx context.Context, where Expr) []Expr {
	out := conjuncts(where, nil)
	for _, c := range out {
		b, ok := c.(*Binary)
		if !ok || b.Op != "OR" || !jp.safeCommonPredicate(c) {
			continue
		}
		implied := impliedJoinConjuncts(c)
		if arrowProfileOptimization(ctx, localJoinDisjunctionOption) {
			implied = append(implied, jp.localJoinDisjunctions(c)...)
		}
		for _, common := range implied {
			found := false
			for _, existing := range out {
				found = found || exprEqual(existing, common)
			}
			if !found {
				out = append(out, common)
			}
		}
	}
	return out
}

// Each arm of an OR must pass all its predicates on a given relation.
// Removing only other relations' terms from every arm gives a necessary
// local predicate. An arm with no local term prevents this restriction.
// Keep the original OR in the joined-row residual.
func (jp *joinPlan) localJoinDisjunctions(expr Expr) []Expr {
	if ref, local := jp.itemsOf(expr); !local || len(ref) < 2 {
		return nil
	}
	arms := orDisjuncts(expr, nil)
	if len(arms) < 2 || len(arms) > localJoinDisjunctionBound {
		return nil
	}
	byItem := make([][]Expr, len(jp.items))
	compound := make([]bool, len(jp.items))
	for _, arm := range arms {
		terms := conjuncts(arm, nil)
		if len(terms) > localJoinDisjunctionTerms {
			return nil
		}
		byArm := make([][]Expr, len(jp.items))
		for _, term := range terms {
			if ref, local := jp.itemsOf(term); local && len(ref) == 1 {
				byArm[ref[0]] = append(byArm[ref[0]], term)
			}
		}
		for i, parts := range byArm {
			byItem[i] = append(byItem[i], andAll(parts))
			compound[i] = compound[i] || len(parts) > 1
		}
	}
	var result []Expr
	for i, parts := range byItem {
		// The existing common-conjunct path handles literal unions.
		if compound[i] && !slices.Contains(parts, nil) {
			predicate := parts[0]
			for _, arm := range parts[1:] {
				predicate = &Binary{Op: "OR", L: predicate, R: arm, localJoinDisjunction: true}
			}
			result = append(result, predicate)
		}
	}
	return result
}

// impliedJoinConjuncts intersects OR branches and unions AND branches. It does
// not expand to DNF (which could grow exponentially), or mutate shared AST nodes.
func impliedJoinConjuncts(expr Expr) []Expr {
	if b, ok := expr.(*Binary); ok && (b.Op == "AND" || b.Op == "OR") {
		// An IN list implies only itself: every OR its branches would build
		// below lists the same values. Each level of the list's OR chain
		// built one more copy and walked every earlier one, so the time was
		// cubic in its length: a 1,000-value o.id IN list in a join planned
		// for about 2 s.
		if _, list := literalDisjunctionColumn(expr); b.Op == "OR" && list {
			return []Expr{expr}
		}
		left, right := impliedJoinConjuncts(b.L), impliedJoinConjuncts(b.R)
		if b.Op == "AND" {
			return append(left, right...)
		}
		// The complete OR can itself be a repeated conjunct (e.g. IN's
		// equality expansion), even when its branches share no atomic term.
		common := []Expr{expr}
		for _, l := range left {
			for _, r := range right {
				if exprEqual(l, r) {
					common = append(common, l)
					break
				}
			}
		}
		// Both branches restricting one column to literals imply it is one of
		// their values: TPC-H Q7's (n1 = 'FRANCE' AND n2 = 'GERMANY') OR
		// (n1 = 'GERMANY' AND n2 = 'FRANCE') implies each nation is one of
		// the two. The new OR only references the original operands.
		for _, l := range left {
			lc, ok := literalDisjunctionColumn(l)
			if !ok {
				continue
			}
			for _, r := range right {
				if rc, ok := literalDisjunctionColumn(r); ok && rc == lc && !exprEqual(l, r) {
					common = append(common, &Binary{Op: "OR", L: l, R: r})
					break
				}
			}
		}
		return common
	}
	return []Expr{expr}
}

// literalDisjunctionColumn is the column of `col = literal`, or of an OR of
// such equalities on that one column (an IN list).
func literalDisjunctionColumn(expr Expr) (string, bool) {
	b, ok := expr.(*Binary)
	if !ok {
		return "", false
	}
	switch b.Op {
	case "OR":
		l, lok := literalDisjunctionColumn(b.L)
		if !lok {
			return "", false
		}
		r, rok := literalDisjunctionColumn(b.R)
		return l, rok && l == r
	case "=":
		if b.nested {
			return "", false
		}
		c, lit := b.L, b.R
		if _, ok := c.(*ColumnRef); !ok {
			c, lit = b.R, b.L
		}
		col, ok := c.(*ColumnRef)
		l, isLit := lit.(*Literal)
		if !ok || !isLit || col.Outer != 0 || col.whole != nil || l.V.Null {
			return "", false
		}
		return col.Name, true
	}
	return "", false
}

// Restrict the entire OR, not just extracted atoms: filtering rows early must
// not suppress errors or volatile/subquery evaluation in a different branch.
// Numeric/text comparisons over direct columns and checked literal arithmetic
// cover Q19, including the parser's AND/OR expansion of BETWEEN and IN lists.
func (jp *joinPlan) safeCommonPredicate(expr Expr) bool {
	b, ok := expr.(*Binary)
	if !ok {
		return false
	}
	switch b.Op {
	case "AND", "OR":
		return jp.safeCommonPredicate(b.L) && jp.safeCommonPredicate(b.R)
	case "=", "<>", "<", "<=", ">", ">=":
		if b.nested {
			return false
		}
		l, lok := jp.commonOperandType(b.L)
		r, rok := jp.commonOperandType(b.R)
		return lok && rok && l.Collation == "" && r.Collation == "" &&
			((l.Kind.isNumeric() && r.Kind.isNumeric()) || (l.Kind == KindString && r.Kind == KindString))
	}
	return false
}

func (jp *joinPlan) commonOperandType(expr Expr) (ColType, bool) {
	if c, ok := expr.(*ColumnRef); ok {
		if c.Outer != 0 || c.whole != nil {
			return ColType{}, false
		}
		for _, it := range jp.items {
			if name, ok := strings.CutPrefix(c.Name, it.prefix); ok {
				col, found := it.base.column(name)
				return col.Type, found
			}
		}
		return ColType{}, false
	}
	var literalArithmetic func(Expr) bool
	literalArithmetic = func(e Expr) bool {
		switch x := e.(type) {
		case *Literal:
			return true
		case *Binary:
			return (x.Op == "+" || x.Op == "-") && literalArithmetic(x.L) && literalArithmetic(x.R)
		}
		return false
	}
	if literalArithmetic(expr) {
		v, err := (&evalEnv{}).eval(expr)
		return v.T, err == nil
	}
	return ColType{}, false
}
