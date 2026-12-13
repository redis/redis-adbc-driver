// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

// Inspect the planned branch types under the CTE's scope without reading rows.
// A necessary predicate over identical integer types can move through UNION
// coercion and duplicate elimination while the original predicate still runs.
func (e *executor) pushIntoCTEUnion(ctx context.Context, sel *SelectStmt, columns []string, list, level int, preds []Expr, allowDistinct bool) (*SelectStmt, bool) {
	if !ctePushableUnion(sel, allowDistinct) {
		return nil, false
	}
	scopes, ctes, levels := e.scopes, e.ctes, e.cteLevel
	e.scopes, e.ctes, e.cteLevel = scopes[:level:level], ctes[:list+1:list+1], levels[:list+1:list+1]
	defer func() { e.scopes, e.ctes, e.cteLevel = scopes, ctes, levels }()
	restore := e.planningOnly(true)
	plan, err := e.planSelect(ctx, sel, e.paramTypes)
	restore()
	if err != nil || plan.setop == nil {
		return nil, false
	}
	names := make([]string, len(plan.items))
	for i, item := range plan.items {
		names[i] = item.name
		if i < len(columns) {
			names[i] = columns[i]
		}
	}
	return pushCTEUnionBranches(sel, plan, names, plan.columns(), preds, &evalEnv{ctx: ctx}, allowDistinct)
}

func ctePushableUnion(sel *SelectStmt, allowDistinct bool) bool {
	return sel != nil && sel.SetOp != nil && sel.SetOp.Op == "UNION" && (sel.SetOp.All || allowDistinct) &&
		len(sel.With) == 0 && len(sel.OrderBy) == 0 && sel.Limit == nil && sel.Offset == nil &&
		sel.LimitExpr == nil && sel.OffsetExpr == nil
}

func pushCTEUnionBranches(sel *SelectStmt, plan *selectPlan, names []string, result []resultColumn, preds []Expr, env *evalEnv, allowDistinct bool) (*SelectStmt, bool) {
	if ctePushableUnion(sel, allowDistinct) && plan.setop != nil {
		left, l := pushCTEUnionBranches(sel.SetOp.Left, plan.setop.left, names, result, preds, env, allowDistinct)
		right, r := pushCTEUnionBranches(sel.SetOp.Right, plan.setop.right, names, result, preds, env, allowDistinct)
		if !l && !r {
			return sel, false
		}
		out, op := *sel, *sel.SetOp
		op.Left, op.Right = left, right
		out.SetOp = &op
		return &out, true
	}
	if len(sel.Items) != len(names) || len(plan.items) != len(names) || sel.SetOp != nil {
		return sel, false
	}
	allowed := make(map[string]bool, len(names))
	for i, name := range names {
		if _, duplicate := allowed[name]; duplicate {
			allowed[name] = false
			continue
		}
		// Integer aggregate outputs (for example SUM of an integer
		// input) still cannot move below GROUP BY. Exclude them before
		// weakening the Boolean predicate.
		col, direct := sel.Items[i].Expr.(*ColumnRef)
		allowed[name] = direct && plan.items[i].typ == result[i].Type && result[i].Type.Kind.isInteger() &&
			(!plan.aggregate || ctePlainGroupingColumn(sel, col))
	}
	var safe []Expr
	for _, pred := range preds {
		if x := cteUnionIntegerPredicate(pred, allowed, env); x != nil {
			safe = append(safe, x)
		}
	}
	if pushed, ok := pushIntoSelect(sel, names, safe, nil); ok {
		return pushed, true
	}
	return sel, false
}

// The new predicate may be weaker. Every OR arm must still have a restriction,
// and the original predicates remain on the CTE's consumers.
func cteUnionIntegerPredicate(expr Expr, allowed map[string]bool, env *evalEnv) Expr {
	b, ok := expr.(*Binary)
	if !ok || b.nested || b.keyDemand {
		return nil
	}
	switch b.Op {
	case "AND", "OR":
		l := cteUnionIntegerPredicate(b.L, allowed, env)
		r := cteUnionIntegerPredicate(b.R, allowed, env)
		if b.Op == "AND" {
			// An omitted conjunct means true in the weakened predicate.
			// andAll retains a trailing nil operand, which pushableCopy
			// cannot bind as SQL and therefore drops the entire branch.
			if l == nil {
				return r
			}
			if r == nil {
				return l
			}
			return &Binary{Op: "AND", L: l, R: r}
		}
		if l != nil && r != nil {
			return &Binary{Op: "OR", L: l, R: r}
		}
	case "=", "<>", "!=", "<", "<=", ">", ">=":
		col, op, other, ok := comparison(b)
		if !ok || !allowed[col.writtenName()] || !isConstantTree(other) {
			return nil
		}
		value, err := env.eval(other)
		if err == nil && !value.Null && value.T.Kind.isInteger() {
			return &Binary{Op: op, L: col, R: &Literal{V: value}}
		}
	}
	return nil
}
