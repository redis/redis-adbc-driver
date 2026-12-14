// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
	"unicode/utf8"
)

const arrowMixedWhereMembershipOption = "REDIS_ARROW_MIXED_WHERE_PREFIX_MEMBERSHIP"
const arrowMixedWhereMembershipKeys = 10
const arrowMixedWhereMembershipRows = 4096
const arrowMixedWhereTextValues = 8

type arrowMixedWhereMembership struct {
	scope  *snapshotScope
	query  *Subquery
	column columnMeta
}

func mixedWhereMembershipScope(ctx context.Context, store *store) *snapshotScope {
	if ctx == nil || store == nil || store.restrictedReader || store.flexEnabled() {
		return nil
	}
	scope := snapshotOf(ctx)
	if scope == nil || scope.store != store || scope.partition || scope.operation || scope.write ||
		scope.maintenance || scope.pin == nil || scope.pin.reader || scope.pin.shared != nil ||
		scope.id == "" || scope.pin.root != scope.id {
		return nil
	}
	return scope
}

func bindArrowMixedWhereMembership(meta *tableMeta, term Expr, env *evalEnv) *arrowMixedWhereMembership {
	sq, ok := term.(*Subquery)
	if !ok || sq.Kind != SubqueryIn || sq.Not || sq.correlated || len(sq.outerRefs) != 0 ||
		sq.Width != 0 || sq.rowCompare || sq.semi != nil || sq.plan == nil || env.exec == nil {
		return nil
	}
	scope := mixedWhereMembershipScope(env.ctx, env.exec.store)
	if scope == nil {
		return nil
	}
	outer, ok := arrowFixedColumn(meta, sq.X)
	owners, movable := meta.join.itemsOf(sq.X)
	if !ok || !plainScanText(outer.Type) || outer.Encoding != "" || !movable || len(owners) != 1 {
		return nil
	}
	rhs := sq.plan
	if rhs.sel == nil || rhs.sel.From == nil || rhs.sel.FromSelect != nil || rhs.sel.FromColumns != nil ||
		rhs.sel.FromLateral || rhs.sel.FromFunc != nil || rhs.sel.FromGroup != nil ||
		len(rhs.sel.With) != 0 || rhs.sel.LimitExpr != nil || rhs.sel.OffsetExpr != nil ||
		!isSimpleView(rhs) || rhs.noRows || rhs.setop != nil || rhs.recursive != nil || rhs.grouping != nil ||
		rhs.having != nil || len(rhs.items) != 1 || len(rhs.order) != 0 || len(rhs.extraNeed) != 0 ||
		len(rhs.outerAggs) != 0 || len(rhs.distinctOn) != 0 {
		return nil
	}
	owner := meta.join.items[owners[0]]
	base := owner.base
	source := rhs.meta
	if !env.exec.publishedJoinSource(env.ctx, base) || !env.exec.publishedJoinSource(env.ctx, source) ||
		base.SnapshotOverlay || source.SnapshotOverlay || len(base.SnapshotSegments)+len(source.SnapshotSegments) != 0 ||
		base.Schema != source.Schema || base.Name != source.Name || base.SnapshotAccessID != source.SnapshotAccessID ||
		base.DeclarationEpoch != source.DeclarationEpoch || base.prefix() != source.prefix() || base.index() != source.index() ||
		*base.SnapshotRows != *source.SnapshotRows || *source.SnapshotRows > arrowMixedWhereMembershipRows {
		return nil
	}
	inner, ok := arrowFixedColumn(source, rhs.items[0].expr)
	if !ok || inner.Type != outer.Type || rhs.items[0].typ != outer.Type || inner.Encoding != "" ||
		!sameMixedWhereMembershipField(owner, outer, inner) || !boundedMixedWhereMembershipKeys(source, rhs.sel.Where) {
		return nil
	}
	return &arrowMixedWhereMembership{scope: scope, query: sq, column: outer}
}

// The join output names a logical slot (such as i.id). Resolve it through
// its proven owner to compare the physical field with the pinned RHS.
func sameMixedWhereMembershipField(owner *joinItem, outer, inner columnMeta) bool {
	col, ok := owner.view().column(outer.Name)
	if !ok || col.Type != outer.Type || col.Type != inner.Type || !plainScanText(col.Type) ||
		col.Encoding != "" || col.MissingThrough != 0 || col.field() != inner.field() {
		return false
	}
	projection := owner.base.SnapshotArrow
	if projection == nil || projection.Data == "" || projection.Data != snapshotDataID(owner.base.prefix()) ||
		!projection.Strings[col.field()] {
		return false
	}
	_, numeric := projection.columnScale(col.field())
	return !numeric
}

// Require a positive disjunction of at most ten exact integer literal
// comparisons on one stored column. No uniqueness is assumed for that column.
func boundedMixedWhereMembershipKeys(meta *tableMeta, expr Expr) bool {
	var field columnMeta
	count := 0
	pending := []Expr{expr}
	for len(pending) != 0 {
		last := len(pending) - 1
		term := pending[last]
		pending = pending[:last]
		b, ok := term.(*Binary)
		if !ok || b.nested {
			return false
		}
		if b.Op == "OR" {
			if count+len(pending)+2 > arrowMixedWhereMembershipKeys {
				return false
			}
			pending = append(pending, b.R, b.L)
			continue
		}
		ref, op, value, ok := comparison(term)
		lit, literal := value.(*Literal)
		if !ok || op != "=" || !literal || lit.Unknown || lit.V.Null || !lit.V.T.Kind.isInteger() {
			return false
		}
		col, found := arrowFixedColumn(meta, ref)
		if !found || !col.Type.Kind.isInteger() || col.Encoding != "" || count > 0 && col != field {
			return false
		}
		lo, hi := intRange(col.Type.Kind)
		if lit.V.I < lo || lit.V.I > hi {
			return false
		}
		field = col
		count++
	}
	return count > 0
}

func (m *arrowMixedWhereMembership) read(env *evalEnv) ([][]arrowMixedWhereLeaf, bool) {
	if mixedWhereMembershipScope(env.ctx, env.exec.store) != m.scope || cancelled(env.ctx) != nil {
		return nil, false
	}
	// The same statement-local subquery path enforces the native read
	// permissions. A refused speculative read leaves the original SQL in
	// charge of short-circuiting and reporting any error.
	rows, err := env.exec.subqueryRows(env.ctx, m.query, env)
	if err != nil {
		return nil, false
	}
	return mixedWhereMembershipArms(m.column, rows)
}

func mixedWhereMembershipArms(column columnMeta, rows [][]Value) ([][]arrowMixedWhereLeaf, bool) {
	if len(rows) == 0 || len(rows) > arrowMixedWhereMembershipRows {
		return nil, false
	}
	distinct := make(map[string]struct{}, min(len(rows), 2*arrowMixedWhereTextValues))
	values := make([]string, 0, min(len(rows), 2*arrowMixedWhereTextValues))
	for _, row := range rows {
		if len(row) != 1 || row[0].Null || row[0].T != column.Type || len(row[0].S) > 128 || !utf8.ValidString(row[0].S) {
			return nil, false
		}
		value := row[0].S
		if _, exists := distinct[value]; exists {
			continue
		}
		if len(values) == 2*arrowMixedWhereTextValues {
			return nil, false
		}
		distinct[value] = struct{}{}
		values = append(values, value)
	}
	slices.Sort(values)
	arms := make([][]arrowMixedWhereLeaf, 0, 2)
	for len(values) != 0 {
		n := min(len(values), arrowMixedWhereTextValues)
		atom := arrowMixedWhereAtom{Kind: "text_in", Values: values[:n:n]}
		if n == 1 {
			atom = arrowMixedWhereAtom{Kind: "text_eq", Value: &values[0]}
		}
		arms = append(arms, []arrowMixedWhereLeaf{{column: column, atom: atom}})
		values = values[n:]
	}
	return arms, true
}
