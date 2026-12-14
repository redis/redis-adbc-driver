// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"maps"
	"os"
	"slices"
)

type groupedHavingSubtotal struct {
	outer, sum *Func
	subquery   *Subquery
	types      map[string]ColType
	result     ColType
}

func (e *executor) bindGroupedHavingSubtotal(ctx context.Context, p *selectPlan) (groupedHavingSubtotal, bool) {
	if p.grouping != nil || len(p.sel.GroupBy) == 0 || os.Getenv("REDIS_ARROW_REUSE_GROUPED_HAVING_SUBTOTAL") == "0" {
		return groupedHavingSubtotal{}, false
	}
	for _, key := range p.sel.GroupBy {
		if !groupedHavingColumn(key) {
			return groupedHavingSubtotal{}, false
		}
	}
	cmp, ok := p.having.(*Binary)
	if !ok || !isComparison(cmp.Op) {
		return groupedHavingSubtotal{}, false
	}
	outer, ok := groupedHavingSum(cmp.L)
	if !ok {
		return groupedHavingSubtotal{}, false
	}
	sq, ok := cmp.R.(*Subquery)
	if !ok || sq.Kind != SubqueryScalar || sq.correlated || sq.rowCompare || sq.plan == nil {
		return groupedHavingSubtotal{}, false
	}
	inner := sq.plan
	s := inner.sel
	if s == nil || !inner.aggregate || inner.setop != nil || inner.distinct || inner.windowed() ||
		inner.grouping != nil || inner.having != nil || inner.noRows || len(inner.items) != 1 ||
		len(inner.outerAggs) != 0 || len(s.With) != 0 || len(s.GroupBy) != 0 || len(inner.order) != 0 ||
		s.Limit != nil || s.Offset != nil || s.LimitExpr != nil || s.OffsetExpr != nil {
		return groupedHavingSubtotal{}, false
	}
	mul, ok := inner.items[0].expr.(*Binary)
	if !ok || mul.Op != "*" {
		return groupedHavingSubtotal{}, false
	}
	sum, ok := groupedHavingSum(mul.L)
	if !ok || !exprEqual(outer.Args[0], sum.Args[0]) {
		return groupedHavingSubtotal{}, false
	}
	factor, ok := mul.R.(*Literal)
	if !ok || factor.V.Null || factor.Unknown || !(factor.V.T.Kind.isInteger() || factor.V.T.Kind == KindDecimal) {
		return groupedHavingSubtotal{}, false
	}
	if !e.sameGroupedHavingInput(ctx, p, inner) {
		return groupedHavingSubtotal{}, false
	}
	types := inner.meta.types()
	t, err := inferType(sum, types, nil)
	if err != nil || t.Kind != KindDecimal || t.Precision == 0 {
		return groupedHavingSubtotal{}, false
	}
	input, err := inferType(sum.Args[0], types, nil)
	if err != nil || input.Kind != KindDecimal || input.Precision == 0 || input.Scale != t.Scale {
		return groupedHavingSubtotal{}, false
	}

	return groupedHavingSubtotal{outer: outer, sum: sum, subquery: sq, types: types, result: t}, true
}

// reuseGroupedHavingSubtotal merges the exact pre-HAVING group sums when a
// scalar HAVING threshold repeats the same SUM and input relation. The
// ordinary HAVING evaluator still owns the comparison and NULL handling.
func (e *executor) reuseGroupedHavingSubtotal(ctx context.Context, p *selectPlan, groups []aggGroup, params []Value) {
	if len(groups) == 0 {
		return
	}
	bound, ok := e.bindGroupedHavingSubtotal(ctx, p)
	if !ok {
		return
	}
	sq, outer, sum, types, t := bound.subquery, bound.outer, bound.sum, bound.types, bound.result
	inner := sq.plan
	e.ensureCache()
	if _, cached := e.cache.sub[sq]; cached {
		return
	}
	acc := newAccumulator(sum)
	for _, g := range groups {
		if ctx.Err() != nil {
			return
		}
		v, ok := g.results[outer]
		if !ok || (!v.Null && (v.T.Kind != KindDecimal || v.T.Scale != t.Scale)) {
			return
		}
		acc.add(v)
	}
	env := e.newEnv(ctx, types, params)
	value, err := acc.result(env, t)
	if err != nil {
		return
	}
	env.aggs = map[*Func]Value{sum: value}
	row, err := evalItems(env, inner.items)
	if err != nil {
		return
	}
	e.cache.sub[sq] = [][]Value{row}
	if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		m.reusedGroupedHavingSubtotal.Add(1)
	}
}

func groupedHavingSum(x Expr) (*Func, bool) {
	f, ok := x.(*Func)
	if !ok || f.Name != "SUM" || f.Star || f.Distinct || f.Filter != nil || f.WithinGroup ||
		f.Nulls != NullsUnspecified || f.JSON != nil || len(f.OrderBy) != 0 || len(f.Args) != 1 {
		return nil, false
	}
	if x, ok := f.Args[0].(*Binary); ok {
		return f, x.Op == "*" && groupedHavingColumn(x.L) && groupedHavingColumn(x.R)
	}
	return f, groupedHavingColumn(f.Args[0])
}

func groupedHavingColumn(x Expr) bool {
	c, ok := x.(*ColumnRef)
	return ok && c.Outer == 0 && c.whole == nil
}

func groupedHavingPredicate(x Expr) bool {
	if x == nil {
		return true
	}
	b, ok := x.(*Binary)
	if !ok {
		return false
	}
	if b.Op == "AND" {
		return groupedHavingPredicate(b.L) && groupedHavingPredicate(b.R)
	}
	if !isComparison(b.Op) {
		return false
	}
	_, leftLiteral := b.L.(*Literal)
	_, rightLiteral := b.R.(*Literal)
	return (leftLiteral || groupedHavingColumn(b.L)) && (rightLiteral || groupedHavingColumn(b.R))
}

func (e *executor) sameGroupedHavingInput(ctx context.Context, a, b *selectPlan) bool {
	return groupedHavingPredicate(a.sel.Where) && e.sameGroupedJoinInput(ctx, a, b)
}

func (e *executor) sameGroupedJoinInput(ctx context.Context, a, b *selectPlan) bool {
	x, y := a.meta.join, b.meta.join
	if x == nil || y == nil || len(x.items) != len(y.items) || len(x.merged) != 0 || len(y.merged) != 0 ||
		!exprEqual(a.sel.Where, b.sel.Where) || !maps.Equal(a.meta.types(), b.meta.types()) {
		return false
	}
	for i, l := range x.items {
		r := y.items[i]
		if (l.kind != "" && l.kind != "INNER" && l.kind != "CROSS") || l.kind != r.kind || l.comma != r.comma ||
			l.alias != r.alias || l.prefix != r.prefix || l.lateral != nil || r.lateral != nil ||
			l.nullable || r.nullable || l.isolated || r.isolated ||
			l.natural || r.natural || len(l.using) != 0 || len(r.using) != 0 ||
			len(l.scopeRels) != 0 || len(r.scopeRels) != 0 ||
			!groupedHavingPredicate(l.on) || !exprEqual(l.on, r.on) ||
			l.base == nil || r.base == nil || !e.scalarCohortSource(ctx, l.base) || !e.scalarCohortSource(ctx, r.base) ||
			!sameSemiTable(l.base, r.base) || !slices.Equal(l.base.Columns, r.base.Columns) {
			return false
		}
	}
	return true
}
