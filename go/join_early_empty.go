// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"cmp"
	"context"
	"maps"
	"math"
	"os"
	"slices"
	"sync"
)

const earlyEmptyJoinProbeLimit = 4
const earlyEmptyScalarComparisonOption = "REDIS_ARROW_EARLY_EMPTY_SCALAR_COMPARISON"

type emptyCountProofsKey struct{}

type emptyCountProbe struct {
	pin           *snapshotPin
	prefix, query string
}

func scalarCountJoin(sel *SelectStmt) bool {
	if sel == nil || sel.Where == nil || len(sel.Items) != 1 || len(sel.Joins) < 2 ||
		len(sel.GroupBy) != 0 || sel.GroupingSets != nil || sel.Having != nil || sel.Qualify != nil || sel.SetOp != nil {
		return false
	}
	fn, ok := sel.Items[0].Expr.(*Func)
	return ok && fn.Name == "COUNT" && fn.Star && !fn.Distinct && fn.Filter == nil
}

// Independent sibling count subqueries can reuse an empty index proof on
// the same pinned dimension. Planning visits these FROM items serially.
func shareEmptyCountJoinProofs(ctx context.Context, items []JoinClause) context.Context {
	if len(items) < 2 || len(items) > 32 || snapshotOf(ctx) == nil ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SHARED_EMPTY_JOIN") {
		return ctx
	}
	for _, item := range items {
		if item.Lateral || !scalarCountJoin(item.Select) {
			return ctx
		}
	}
	return context.WithValue(ctx, emptyCountProofsKey{}, &sync.Map{})
}

// earlyEmptyJoin proves an inner FROM list empty before evaluating a
// referenced CTE or semijoin. It plans only the input schemas and asks selective
// physical indexes for an upper bound. Zero candidates in a pinned generation
// imply zero authoritative matches; positive counts prove nothing.
func (e *executor) earlyEmptyJoin(ctx context.Context, sel *SelectStmt) (bool, error) {
	scope := snapshotOf(ctx)
	if e.planOnly || e.gpu != nil || e.retained != nil || e.outer != nil || e.dmlSnapshots != nil ||
		e.store == nil || e.store.flexEnabled() || scope == nil || scope.pin == nil || scope.write || scope.operation || scope.maintenance ||
		sel.Where == nil || len(sel.Joins) < 2 || !arrowReadOptimizationEnabled("REDIS_ARROW_EARLY_EMPTY_JOIN") {
		return false, nil
	}
	shared, _ := ctx.Value(emptyCountProofsKey{}).(*sync.Map)
	reuse := shared != nil && scalarCountJoin(sel)
	if !e.earlyEmptyJoinInputs(sel, reuse || containsSubquery(sel.Where)) {
		return false, nil
	}
	scalarComparison := !e.store.restrictedReader && os.Getenv(earlyEmptyScalarComparisonOption) == "1"
	where, deferred := earlyEmptyJoinPredicate(sel.Where, scalarComparison)
	if where == nil {
		return false, nil
	}
	// The proof must not materialize the CTE or cache its schema-only stand-in.
	// An unresolvable proof leaves normal binding to report the statement error.
	probe := *e
	probe.cache = newExecCache()
	maps.Copy(probe.cache.materializing, e.cache.materializing)
	probe.planOnly, probe.ctePush = true, nil
	probe.scopes = slices.Clone(e.scopes)
	for i, s := range probe.scopes {
		if s != nil {
			copy := *s
			copy.needs = maps.Clone(s.needs)
			probe.scopes[i] = &copy
		}
	}
	probe.pendingSq = nil
	joined, rels, jp, err := probe.planJoin(ctx, sel)
	if err != nil {
		return false, cancelled(ctx)
	}
	for i, it := range jp.items {
		t := sel.From
		if i > 0 {
			t = sel.Joins[i-1].Table
		}
		if t.Schema == "" && t.Catalog == "" {
			if def, _ := e.lookupCTE(t.Name); def != nil {
				if it.base.lazy != nil || it.base.view != nil {
					return false, nil
				}
				continue
			}
		}
		if !e.publishedJoinSource(ctx, it.base) {
			return false, nil
		}
	}
	probe.pushScope(rels, "WHERE")
	if err := probe.bind(ctx, where); err != nil || probe.conditionTypeError(where, "WHERE") != nil {
		return false, cancelled(ctx)
	}
	types := joined.types()
	where, ok := earlyEmptyFoldPredicate(probe.newEnv(ctx, types, e.params), where)
	if !ok || !snowflakePurePredicate(where, types) {
		return false, nil
	}
	jp.planPushdown(where)
	items, limit := jp.items, earlyEmptyJoinProbeLimit
	if deferred || reuse {
		// A semijoin may already be cheap. Try the smallest filtered
		// relation first and bound the optional index reads.
		items, limit = slices.Clone(items), 1
		rows := func(it *joinItem) int64 {
			if it.base.SnapshotRows != nil {
				return *it.base.SnapshotRows
			}
			return math.MaxInt64
		}
		slices.SortStableFunc(items, func(a, b *joinItem) int {
			return cmp.Compare(rows(a), rows(b))
		})
	}
	probes := 0
	for _, it := range items {
		if len(it.pushed) == 0 || it.base.isMem {
			continue
		}
		if reuse && (it.base.SnapshotRows == nil || *it.base.SnapshotRows > 4096) {
			continue
		}
		view := it.view()
		wp, err := e.planWhere(ctx, andAll(it.pushed), view, e.params)
		if err != nil {
			return false, cancelled(ctx)
		}
		if wp.none {
			return true, nil
		}
		if wp.query == "" || wp.query == "*" || wp.keys != nil || len(view.snapshotSegments()) > 4 {
			continue
		}
		key := emptyCountProbe{pin: scope.pin, prefix: view.prefix(), query: wp.query}
		if reuse {
			if _, found := shared.Load(key); found {
				return true, nil
			}
		}
		n, err := e.store.countSnapshotCandidates(ctx, view, wp.query)
		if err != nil {
			// The normal executor may not need this index. Do not turn an
			// optional count into an error for the query.
			return false, cancelled(ctx)
		}
		if n == 0 {
			if reuse {
				shared.Store(key, struct{}{})
			}
			return true, nil
		}
		probes++
		if probes == limit {
			break
		}
	}
	return false, nil
}

// A local conjunct proves the whole AND false when its relation is empty.
// A deferred predicate stays in the original statement so normal binding
// still validates it. Only the proof copy omits it.
func earlyEmptyJoinPredicate(where Expr, scalarComparison bool) (Expr, bool) {
	var proof []Expr
	var deferred bool
	for _, term := range conjuncts(where, nil) {
		copied, ok := pushableCopy(term, func(c *ColumnRef) (Expr, bool) {
			copy := *c
			return &copy, c.Outer == 0
		})
		if ok {
			proof = append(proof, copied)
			continue
		}
		if scalarComparison && earlyEmptyDeferredScalarComparison(term) {
			deferred = true
			continue
		}
		if negated, ok := term.(*Unary); ok && negated.Op == "NOT" {
			term = negated.X
		}
		sub, ok := term.(*Subquery)
		if !ok || !earlyEmptyCTEBody(sub.Select) {
			return nil, false
		}
		_, column := sub.X.(*ColumnRef)
		if sub.Kind != SubqueryExists && !(sub.Kind == SubqueryIn && column) {
			return nil, false
		}
		deferred = true
	}
	return andAll(proof), deferred
}

func earlyEmptyDeferredScalarComparison(term Expr) bool {
	test, ok := term.(*Binary)
	if !ok || test.nested || flipOp[test.Op] == "" {
		return false
	}
	column, direct := test.L.(*ColumnRef)
	sub, scalar := test.R.(*Subquery)
	if !direct || column.Outer != 0 || column.whole != nil || !scalar ||
		sub.Kind != SubqueryScalar || sub.Width != 0 || sub.rowCompare || !earlyEmptyCTEBody(sub.Select) {
		return false
	}
	selectBody := sub.Select
	return len(selectBody.Items) == 1 && !selectBody.Items[0].Star &&
		len(selectBody.GroupBy) == 0 && len(selectBody.GroupingSets) == 0 &&
		selectBody.Having == nil && selectBody.Qualify == nil && len(selectBody.OrderBy) == 0 &&
		selectBody.Limit == nil && selectBody.LimitExpr == nil && selectBody.Offset == nil && selectBody.OffsetExpr == nil
}

// A flat inner join with a physical source and a SELECT CTE or predicate
// subquery qualifies. Table functions and join ON expressions keep their
// normal planning and evaluation order.
func (e *executor) earlyEmptyJoinInputs(sel *SelectStmt, predicateSubquery bool) bool {
	for _, defs := range e.ctes {
		for _, c := range defs {
			if c.Statement != nil || c.Recursive || !earlyEmptyCTEBody(c.Select) {
				return false
			}
		}
	}
	if sel.From == nil || sel.FromSelect != nil || sel.FromLateral || sel.FromGroup != nil || sel.FromFunc != nil || sel.FromColumns != nil {
		return false
	}
	hasCTE, hasTable := false, false
	input := func(t *TableName) {
		if t.Schema == "" && t.Catalog == "" {
			if cte, _ := e.lookupCTE(t.Name); cte != nil {
				hasCTE = true
				return
			}
		}
		hasTable = true
	}
	input(sel.From)
	for _, j := range sel.Joins {
		if j.Table == nil || j.Select != nil || j.On != nil || j.Kind != "CROSS" && j.Kind != "INNER" && j.Kind != "" ||
			j.Natural || len(j.Using) != 0 || j.Lateral || j.Group != nil || j.Func != nil || j.Columns != nil {
			return false
		}
		input(j.Table)
	}
	return hasTable && (hasCTE || predicateSubquery)
}

// A CTE participating in the schema-only planning pass cannot execute
// a subquery or a volatile function that its ordinary materialization
// might have reached. Aggregates over its own columns remain eligible.
func earlyEmptyCTEBody(q *SelectStmt) bool {
	if q == nil || len(q.With) != 0 || q.SetOp != nil || q.FromSelect != nil ||
		q.FromFunc != nil || q.FromLateral || q.FromGroup != nil || len(q.Windows) != 0 {
		return false
	}
	terms := []Expr{q.Where, q.Having, q.Qualify, q.LimitExpr, q.OffsetExpr}
	terms = append(terms, q.GroupBy...)
	terms = append(terms, q.DistinctOn...)
	for _, item := range q.Items {
		terms = append(terms, item.Expr)
	}
	for _, item := range q.OrderBy {
		terms = append(terms, item.Expr)
	}
	for _, j := range q.Joins {
		if j.Table == nil || j.Select != nil || j.Lateral || j.Group != nil || j.Func != nil {
			return false
		}
		terms = append(terms, j.On)
	}
	for _, row := range q.Values {
		terms = append(terms, row...)
	}
	safe := true
	for _, term := range terms {
		walkExpr(term, func(expr Expr) {
			switch x := expr.(type) {
			case *Func:
				safe = safe && !volatileFuncs[x.Name]
			case *Subquery, *WindowFunc:
				safe = false
			}
		})
	}
	return safe
}

// Arithmetic on constants is common in BETWEEN predicates. Fold each
// constant subtree on the proof's AST copy and decline on any failure.
func earlyEmptyFoldPredicate(env *evalEnv, expr Expr) (Expr, bool) {
	if _, literal := expr.(*Literal); literal {
		return expr, true
	}
	if foldable(expr) {
		v, err := env.eval(expr)
		return &Literal{V: v}, err == nil
	}
	switch x := expr.(type) {
	case *Binary:
		var ok bool
		if x.L, ok = earlyEmptyFoldPredicate(env, x.L); !ok {
			return nil, false
		}
		x.R, ok = earlyEmptyFoldPredicate(env, x.R)
		if !ok {
			return nil, false
		}
		return earlyEmptyDateComparison(env, x)
	case *Unary:
		var ok bool
		x.X, ok = earlyEmptyFoldPredicate(env, x.X)
		return x, ok
	case *IsNull:
		var ok bool
		x.X, ok = earlyEmptyFoldPredicate(env, x.X)
		return x, ok
	case *ColumnRef:
		return x, true
	default:
		return nil, false
	}
}

// A bound DATE compared with an untyped string can be a pure predicate
// once the string has passed the same conversion the normal comparison uses.
// Change only the proof copy. Invalid constants stay on the normal path.
func earlyEmptyDateComparison(env *evalEnv, expr *Binary) (Expr, bool) {
	col, _, value, ok := comparison(expr)
	literal, isLiteral := value.(*Literal)
	if !ok || expr.nested || col.whole != nil || env.types[col.Name] != typeDate ||
		!isLiteral || !literal.Unknown || literal.V.Null || literal.V.T.Kind != KindString {
		return expr, true
	}
	date, err := textOperand(literal.V, typeDate, env.zone())
	if err != nil {
		return nil, false
	}
	typed := &Literal{V: date}
	if expr.L == col {
		expr.R = typed
	} else {
		expr.L = typed
	}
	return expr, true
}
