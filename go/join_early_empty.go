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

const (
	earlyEmptyJoinProbeLimit      = 4
	earlyEmptyReuseFromOption     = "REDIS_ARROW_EARLY_EMPTY_REUSE_FROM"
	earlyEmptyPlainGroupedOption  = "REDIS_ARROW_EARLY_EMPTY_PLAIN_GROUPED"
	earlyEmptyPlainGroupedLimit   = 100
	earlyEmptyPlainGroupedColumns = 8
)

type earlyEmptyBoundFrom struct {
	meta      *tableMeta
	relations []relation
	join      *joinPlan
	loaded    []*tableMeta
}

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
// referenced CTE or semijoin, or before running a plain grouped join.
// It plans only the input schemas and asks selective
// physical indexes for an upper bound. Zero candidates in a pinned generation
// imply zero authoritative matches; positive counts prove nothing.
func (e *executor) earlyEmptyJoin(ctx context.Context, sel *SelectStmt, plainCandidate bool, retainedFrom *earlyEmptyBoundFrom) (bool, error) {
	scope := snapshotOf(ctx)
	if e.planOnly || e.gpu != nil || e.retained != nil || e.outer != nil || e.dmlSnapshots != nil ||
		e.store == nil || e.store.flexEnabled() || scope == nil || scope.pin == nil || scope.write || scope.operation || scope.maintenance ||
		sel.Where == nil || len(sel.Joins) < 2 || !arrowReadOptimizationEnabled("REDIS_ARROW_EARLY_EMPTY_JOIN") {
		return false, nil
	}
	shared, _ := ctx.Value(emptyCountProofsKey{}).(*sync.Map)
	reuse := shared != nil && scalarCountJoin(sel)
	allowPlain := plainCandidate && !e.store.restrictedReader && e.rbac == nil && len(e.params) == 0
	eligible, plainGrouped := e.earlyEmptyJoinInputs(sel, reuse || containsSubquery(sel.Where), allowPlain)
	if !eligible {
		return false, nil
	}
	where, deferred := earlyEmptyJoinPredicate(sel.Where)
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
	keepFrom := os.Getenv(earlyEmptyReuseFromOption) == "1" &&
		!e.store.restrictedReader && e.rbac == nil && e.arrowSearchTable == nil &&
		len(e.params) == 0 && !scope.partition && !scope.pin.reader && scope.pin.root == scope.id &&
		len(jp.items) <= 5 && len(jp.items) == 1+len(sel.Joins)
	for i, it := range jp.items {
		t := sel.From
		if i > 0 {
			t = sel.Joins[i-1].Table
		}
		keepFrom = keepFrom && t.Catalog == ""
		if t.Schema == "" && t.Catalog == "" {
			if def, _ := e.lookupCTE(t.Name); def != nil {
				keepFrom = false
				if it.base.lazy != nil || it.base.view != nil {
					return false, nil
				}
				continue
			}
		}
		if !e.publishedJoinSource(ctx, it.base) {
			return false, nil
		}
		keepFrom = keepFrom && !it.base.SnapshotOverlay && !it.base.Foreign && !it.base.AppIndex && !it.base.Adopted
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
	proofJoin := jp
	if keepFrom {
		// Predicate pushdown mutates each join item. Keep the original FROM
		// ready for the normal SQL binder, including its unmodified conditions.
		clone := *jp
		items := make([]joinItem, len(jp.items))
		clone.items = make([]*joinItem, len(items))
		for i, item := range jp.items {
			items[i] = *item
			clone.items[i] = &items[i]
		}
		proofJoin = &clone
	}
	proveEmpty := func() (bool, error) {
		if err := cancelled(ctx); err != nil {
			return false, err
		}
		if keepFrom {
			*retainedFrom = earlyEmptyBoundFrom{joined, rels, jp, probe.cache.loaded}
		}
		return true, nil
	}
	proofJoin.planPushdown(where)
	items, limit := proofJoin.items, earlyEmptyJoinProbeLimit
	if deferred || reuse || plainGrouped {
		// Try the smallest filtered relation first and bound optional index
		// reads when the ordinary plan may already be cheap.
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
			return proveEmpty()
		}
		if wp.query == "" || wp.query == "*" || wp.keys != nil || len(view.snapshotSegments()) > 4 {
			continue
		}
		key := emptyCountProbe{pin: scope.pin, prefix: view.prefix(), query: wp.query}
		if reuse {
			if _, found := shared.Load(key); found {
				return proveEmpty()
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
			return proveEmpty()
		}
		probes++
		if probes == limit {
			break
		}
	}
	return false, nil
}

// A local conjunct proves the whole AND false when its relation is empty.
// A pure top-level EXISTS or IN can wait until after the probe. Keep it in
// the original statement so normal binding still validates it.
func earlyEmptyJoinPredicate(where Expr) (Expr, bool) {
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

// A flat inner join with a physical source qualifies with a SELECT CTE,
// a predicate subquery or the bounded plain grouped shape.
func (e *executor) earlyEmptyJoinInputs(sel *SelectStmt, predicateSubquery, allowPlain bool) (eligible, plainGrouped bool) {
	for _, defs := range e.ctes {
		for _, c := range defs {
			if c.Statement != nil || c.Recursive || !earlyEmptyCTEBody(c.Select) {
				return false, false
			}
		}
	}
	if sel.From == nil || sel.FromSelect != nil || sel.FromLateral || sel.FromGroup != nil || sel.FromFunc != nil || sel.FromColumns != nil {
		return false, false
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
			return false, false
		}
		input(j.Table)
	}
	if !hasTable {
		return false, false
	}
	if hasCTE || predicateSubquery {
		return true, false
	}
	return allowPlain, allowPlain
}

// Inspect the original pagination before binding can turn a runtime LIMIT
// expression into the same count as a literal LIMIT.
func earlyEmptyPlainGroupedCandidate(sel *SelectStmt) bool {
	return len(sel.GroupBy) != 0 && os.Getenv(earlyEmptyPlainGroupedOption) == "1" && earlyEmptyPlainGroupedShape(sel)
}

func earlyEmptyPlainGroupedShape(sel *SelectStmt) bool {
	if len(sel.With) != 0 || sel.SetOp != nil || len(sel.Values) != 0 ||
		sel.From == nil || sel.FromSelect != nil || sel.FromGroup != nil || sel.FromFunc != nil ||
		sel.FromLateral || sel.FromColumns != nil || len(sel.Joins) < 2 || len(sel.Joins) > 4 ||
		sel.Where == nil || len(sel.GroupBy) == 0 || len(sel.GroupBy) > earlyEmptyPlainGroupedColumns ||
		sel.GroupingSets != nil || sel.Having != nil || sel.Qualify != nil || len(sel.Windows) != 0 ||
		sel.Distinct || len(sel.DistinctOn) != 0 || len(sel.Items) == 0 || len(sel.Items) > earlyEmptyPlainGroupedColumns ||
		len(sel.OrderBy) > earlyEmptyPlainGroupedColumns || sel.Offset != nil || sel.OffsetExpr != nil ||
		sel.Limit == nil || *sel.Limit < 1 || *sel.Limit > earlyEmptyPlainGroupedLimit {
		return false
	}
	if sel.LimitExpr != nil {
		count, ok := sel.LimitExpr.(*Literal)
		if !ok || count.V.Null || !count.V.T.Kind.isInteger() || count.V.I != *sel.Limit {
			return false
		}
	}
	plainColumn := func(x Expr) bool {
		c, ok := x.(*ColumnRef)
		return ok && c.Outer == 0 && c.whole == nil
	}
	for _, item := range sel.Items {
		if item.Star || !plainColumn(item.Expr) {
			return false
		}
	}
	for _, group := range sel.GroupBy {
		if !plainColumn(group) {
			return false
		}
	}
	for _, order := range sel.OrderBy {
		if !plainColumn(order.Expr) {
			return false
		}
	}
	return true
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
