// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"maps"
	"slices"
	"strings"
)

type arrowRankMembershipContextKey struct{}

type arrowRankMembership struct {
	outer           *selectPlan
	member          *Subquery
	ranked          *SelectStmt
	terms           []Expr
	outerPredicates []Expr
	sources         map[string]*joinItem
	deferred        bool
}

func arrowRankPlainSelect(sel *SelectStmt) bool {
	return sel != nil && sel.SetOp == nil && len(sel.With) == 0 && len(sel.FromGroup) == 0 &&
		sel.FromFunc == nil && !sel.FromLateral && len(sel.FromColumns) == 0 && len(sel.GroupingSets) == 0 &&
		sel.Having == nil && len(sel.Windows) == 0 && sel.Qualify == nil && !sel.Distinct &&
		len(sel.DistinctOn) == 0 && len(sel.OrderBy) == 0 && sel.Limit == nil && sel.Offset == nil &&
		sel.LimitExpr == nil && sel.OffsetExpr == nil && len(sel.Values) == 0
}

func arrowRankOutputRef(expr Expr, alias, label string) bool {
	ref, ok := expr.(*ColumnRef)
	return ok && ref.Catalog == "" && ref.Schema == "" && ref.Outer == 0 &&
		ref.writtenName() == label && (ref.Qualifier == "" || ref.Qualifier == alias)
}

// Check just the wrapper's syntactic identity here. Ordinary binding will
// validate the original IN operand, wrapper, and ranked SELECT before use.
func arrowRankMemberShape(in *Subquery) (*SelectStmt, bool) {
	if in.Kind != SubqueryIn || in.Not || in.Width != 0 || in.rowCompare {
		return nil, false
	}
	if _, ok := in.X.(*ColumnRef); !ok {
		return nil, false
	}
	wrapper := in.Select
	if !arrowRankPlainSelect(wrapper) || wrapper.From != nil || wrapper.FromAlias == "" ||
		len(wrapper.Joins) != 0 || len(wrapper.GroupBy) != 0 || len(wrapper.Items) != 1 || wrapper.Items[0].Star {
		return nil, false
	}
	ranked := wrapper.FromSelect
	if !arrowRankPlainSelect(ranked) || ranked.From == nil || ranked.FromSelect != nil ||
		len(ranked.GroupBy) != 1 || len(ranked.Items) != 2 || ranked.Items[0].Star || ranked.Items[1].Star ||
		ranked.Items[0].Alias == "" || ranked.Items[1].Alias == "" || ranked.Items[0].Alias == ranked.Items[1].Alias ||
		!arrowRankOutputRef(wrapper.Items[0].Expr, wrapper.FromAlias, ranked.Items[0].Alias) {
		return nil, false
	}
	w, ok := ranked.Items[1].Expr.(*WindowFunc)
	if !ok || w.Func == nil || w.Func.Name != "RANK" || len(w.Func.Args) != 0 || w.Over == nil ||
		w.Over.Ref != "" || w.Over.Frame != nil || len(w.Over.PartitionBy) != 1 || len(w.Over.OrderBy) != 1 {
		return nil, false
	}
	cut, ok := wrapper.Where.(*Binary)
	if !ok || cut.nested || cut.Op != "<=" || !arrowRankOutputRef(cut.L, wrapper.FromAlias, ranked.Items[1].Alias) {
		return nil, false
	}
	threshold, ok := cut.R.(*Literal)
	return ranked, ok && !threshold.Unknown && !threshold.V.Null &&
		threshold.V.T.Kind.isInteger() && threshold.V.I >= 1
}

func (e *executor) arrowRankMembershipProof(ctx context.Context, outer *selectPlan) *arrowRankMembership {
	if e.planOnly || e.retained != nil || e.gpuRequested || e.outer != nil || len(e.paramTypes) != 0 ||
		len(e.params) != 0 || len(e.scopes) != 1 || outer.meta == nil || outer.meta.join == nil || len(outer.sel.With) != 0 ||
		ctx.Value(arrowRankMembershipContextKey{}) != nil ||
		!arrowProfileOptimization(ctx, "REDIS_ARROW_IDENTICAL_RANK_MEMBERSHIP") || !e.managedSegmentStarAvailable(ctx) {
		return nil
	}
	terms := conjuncts(outer.sel.Where, nil)
	if len(terms) < 2 || len(terms) > 16 {
		return nil
	}
	proof := &arrowRankMembership{outer: outer, terms: terms}
	var predicates []Expr
	for _, term := range terms {
		if in, ok := term.(*Subquery); ok {
			ranked, ok := arrowRankMemberShape(in)
			if !ok || proof.member != nil {
				return nil
			}
			proof.member, proof.ranked = in, ranked
		} else {
			predicates = append(predicates, term)
		}
	}
	if proof.member == nil {
		return nil
	}
	sources, ok := e.arrowRankSources(ctx, outer.meta.join)
	if !ok {
		return nil
	}
	proof.sources = sources

	// Bind copies of the sibling predicates against the real outer scope.
	// An unresolved term or any other proof refusal leaves normal binding
	// and its error order in charge of the original statement.
	probe := *e
	probe.cache = newExecCache()
	probe.pendingSq = nil
	probe.planOnly = true
	outerScope := *e.scopes[0]
	outerScope.needs = maps.Clone(outerScope.needs)
	outerScope.sq = nil
	probe.scopes = []*scope{&outerScope}
	proof.outerPredicates, ok = rankMembershipPredicates(ctx, &probe, outer, predicates, true)
	if !ok {
		return nil
	}
	return proof
}

// Admit only distinct physical relations with exact immutable pin metadata.
// Restrict the raw Cartesian-product bound before multiplying it. Together
// with the input precision bound this keeps even the discarded rank SUM
// within both its SQL decimal type and the native fixed-width budget.
func (e *executor) arrowRankSources(ctx context.Context, join *joinPlan) (map[string]*joinItem, bool) {
	if len(join.items) < 2 || len(join.items) > 4 || len(join.merged) != 0 || len(join.unseen) != 0 {
		return nil, false
	}
	const maxRows = 1_000_000_000_000
	rows := int64(1)
	sources := make(map[string]*joinItem, len(join.items))
	for _, it := range join.items {
		if it.kind != "" && it.kind != "INNER" && it.kind != "CROSS" ||
			it.lateral != nil || it.nullable || it.isolated || it.natural ||
			len(it.using) != 0 || len(it.scopeRels) != 0 ||
			it.base == nil || !e.scalarCohortSource(ctx, it.base) ||
			*it.base.SnapshotRows < 1 || *it.base.SnapshotRows > maxRows/rows {
			return nil, false
		}
		id := it.base.prefix()
		if sources[id] != nil {
			return nil, false
		}
		sources[id] = it
		rows *= *it.base.SnapshotRows
	}
	return sources, true
}

func rankMembershipPhysicalColumn(join *joinPlan, expr Expr) (string, ColType, bool) {
	ref, ok := arrowComputeColumn(expr)
	if !ok {
		return "", ColType{}, false
	}
	for _, it := range join.items {
		if raw, present := strings.CutPrefix(ref.Name, it.prefix); present {
			if col, found := it.base.column(raw); found && col.MissingThrough == 0 &&
				col.Type.Alias == "" && col.Encoding == "" {
				return it.base.prefix() + "\x00" + col.field(), col.Type, true
			}
		}
	}
	return "", ColType{}, false
}

func rankMembershipPredicates(ctx context.Context, e *executor, plan *selectPlan, where []Expr, bind bool) ([]Expr, bool) {
	terms := slices.Clone(where)
	for _, item := range plan.meta.join.items {
		if item.on != nil {
			terms = conjuncts(item.on, terms)
		}
	}
	if len(terms) == 0 || len(terms) > 16 {
		return nil, false
	}
	types := plan.meta.types()
	predicates := make([]Expr, 0, len(terms))
	for _, term := range terms {
		expr, ok := pushableCopy(term, func(col *ColumnRef) (Expr, bool) {
			copy := *col
			return &copy, col.Outer == 0 && col.whole == nil
		})
		if !ok {
			return nil, false
		}
		if bind && e.bind(ctx, expr) != nil {
			return nil, false
		}
		expr, ok = earlyEmptyFoldPredicate(e.newEnv(ctx, types, nil), expr)
		if !ok || !snowflakePurePredicate(expr, types) {
			return nil, false
		}
		expr, ok = pushableCopy(expr, func(col *ColumnRef) (Expr, bool) {
			name, _, found := rankMembershipPhysicalColumn(plan.meta.join, col)
			return &ColumnRef{Name: name}, found
		})
		if !ok {
			return nil, false
		}
		predicates = append(predicates, expr)
	}
	return predicates, true
}

func rankMembershipEqualPredicate(a, b Expr) bool {
	if exprEqual(a, b) {
		return true
	}
	x, xOK := a.(*Binary)
	y, yOK := b.(*Binary)
	return xOK && yOK && x.Op == "=" && y.Op == "=" && exprEqual(x.L, y.R) && exprEqual(x.R, y.L)
}

func (p *arrowRankMembership) proves(ctx context.Context, e *executor, inner *selectPlan) bool {
	if inner.meta == nil || inner.meta.join == nil || !inner.aggregate || !inner.windowed() ||
		inner.noRows || len(inner.sel.GroupBy) != 1 || len(inner.items) != 2 || len(inner.outerAggs) != 0 {
		return false
	}
	sources, ok := e.arrowRankSources(ctx, inner.meta.join)
	if !ok || len(sources) != len(p.sources) {
		return false
	}
	for id, item := range sources {
		outer := p.sources[id]
		if outer == nil || !sameSemiTable(outer.base, item.base) ||
			*outer.base.SnapshotRows != *item.base.SnapshotRows || !slices.Equal(outer.base.Columns, item.base.Columns) {
			return false
		}
	}

	state, typ, ok := rankMembershipPhysicalColumn(p.outer.meta.join, p.member.X)
	if !ok || typ.Kind != KindString || typ.Fixed || typ.Collation != "" {
		return false
	}
	if len(inner.windows) != 1 {
		return false
	}
	rank := inner.windows[0].fn
	for _, key := range []Expr{inner.items[0].expr, inner.sel.GroupBy[0], rank.Over.PartitionBy[0]} {
		id, colType, ok := rankMembershipPhysicalColumn(inner.meta.join, key)
		if !ok || id != state || colType != typ {
			return false
		}
	}
	total, ok := rank.Over.OrderBy[0].Expr.(*Func)
	if !ok || total.WithinGroup || total.Nulls != NullsUnspecified || total.JSON != nil {
		return false
	}
	if _, ok := exactJoinSum(total); !ok {
		return false
	}
	physical, decimal, ok := rankMembershipPhysicalColumn(inner.meta.join, total.Args[0])
	if !ok || decimal.Kind != KindDecimal || decimal.Precision < 1 || decimal.Precision > 18 ||
		decimal.Scale < 0 || decimal.Scale > decimal.Precision {
		return false
	}
	// This measure is independently required by the outer aggregate, so
	// eliding the private ordering SUM cannot drop the sole read of it.
	outerSum := false
	for _, item := range p.outer.items {
		total, ok := item.expr.(*Func)
		if !ok {
			continue
		}
		if _, ok := exactJoinSum(total); ok {
			id, typ, found := rankMembershipPhysicalColumn(p.outer.meta.join, total.Args[0])
			outerSum = outerSum || found && id == physical && typ == decimal
		}
	}
	if !outerSum {
		return false
	}

	predicates, ok := rankMembershipPredicates(ctx, e, inner, conjuncts(inner.sel.Where, nil), false)
	if !ok || len(predicates) != len(p.outerPredicates) {
		return false
	}
	unmatched := slices.Clone(p.outerPredicates)
	for _, predicate := range predicates {
		index := slices.IndexFunc(unmatched, func(other Expr) bool {
			return rankMembershipEqualPredicate(predicate, other)
		})
		if index < 0 {
			return false
		}
		unmatched = slices.Delete(unmatched, index, index+1)
	}
	return true
}

// The enclosing binder has validated the original IN. The private ranked
// relation has one row per state partition, so every rank is one. For rows
// from the identical filtered join, a positive IN accepts exactly the
// non-NULL states. Keep this replacement confined to its WHERE conjunct.
func (p *arrowRankMembership) replacement() Expr {
	terms := slices.Clone(p.terms)
	for i, term := range terms {
		if term == p.member {
			terms[i] = &IsNull{X: p.member.X, Not: true}
			break
		}
	}
	return andAll(terms)
}
