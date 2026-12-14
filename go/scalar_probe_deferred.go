// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
)

const scalarProbeDeferredOption = "REDIS_ARROW_DEFER_JOINED_AVERAGE_PROBE"

type scalarProbeDeferred struct {
	scope    *snapshotScope
	pin      *snapshotPin
	source   *tableMeta
	quantity string
	factor   Literal
	avgFirst bool
}

func (e *executor) deferScalarAverageProbe(ctx context.Context, sq *Subquery,
	pairs []scalarProbePair, rest []Expr,
) *scalarProbeDeferred {
	if os.Getenv(scalarProbeDeferredOption) != "1" || os.Getenv(reuseJoinedScalarAverageOption) != "1" ||
		e.planOnly || e.outer != nil || e.script || e.rbac != nil || e.dmlSnapshots != nil ||
		e.liveSources != nil || e.arrowSearchTable != nil || len(e.params) != 0 ||
		len(e.paramTypes) != 0 || len(pairs) != 1 || len(rest) != 0 {
		return nil
	}
	scope := snapshotOf(ctx)
	if scope == nil || scope.partition || scope.pin == nil || scope.pin.reader || scope.pin.root != scope.id ||
		e.store == nil || e.store.restrictedReader ||
		e.store.flexEnabled() || snapshotJoinValidationOf(ctx, e.store) != nil || e.currentCatalog() != catalogName {
		return nil
	}
	sel, source := sq.Select, sq.plan.meta
	if len(sel.With) != 0 || sel.FromAlias != "" || sel.FromColumns != nil || sel.FromLateral ||
		sel.From.Catalog != "" || (sel.From.Schema != "" && sel.From.Schema != defaultSchema) ||
		source.Schema != defaultSchema || source.Name != sel.From.Name || source.SnapshotOverlay ||
		len(source.SnapshotSegments) != 0 || source.Adopted || source.Foreign || source.AppIndex ||
		!pairs[0].typ.Kind.isInteger() || !e.publishedJoinSource(ctx, source) {
		return nil
	}
	prod, ok := sq.plan.items[0].expr.(*Binary)
	if !ok || prod.Op != "*" || prod.nested {
		return nil
	}
	avg, avgFirst := prod.L.(*Func)
	factor, constant := prod.R.(*Literal)
	if !avgFirst {
		avg, ok = prod.R.(*Func)
		factor, constant = prod.L.(*Literal)
		if !ok {
			return nil
		}
	}
	if avg.Name != "AVG" || avg.Star || avg.Distinct || avg.Filter != nil || len(avg.OrderBy) != 0 ||
		avg.WithinGroup || avg.Nulls != NullsUnspecified || avg.JSON != nil || len(avg.Args) != 1 ||
		!constant || factor.Unknown || factor.V.Null || !(factor.V.T.Kind == KindDecimal || factor.V.T.Kind.isInteger()) {
		return nil
	}
	quantity, ok := avg.Args[0].(*ColumnRef)
	if !ok || quantity.Outer != 0 || quantity.whole != nil || quantity.outerAgg != nil {
		return nil
	}
	column, ok := source.column(quantity.Name)
	if !ok || !(column.Type.Kind == KindDecimal || column.Type.Kind.isInteger()) {
		return nil
	}
	return &scalarProbeDeferred{scope: scope, pin: scope.pin, source: source,
		quantity: quantity.Name, factor: *factor, avgFirst: avgFirst}
}

func (e *executor) bindDeferredScalarProbe(ctx context.Context, sq *Subquery, state *scalarProbeState) bool {
	sp := sq.scalar
	d := sp.deferred
	if d == nil || snapshotOf(ctx) != d.scope || d.scope.pin != d.pin ||
		e.store != d.scope.store || e.currentCatalog() != catalogName || cancelled(ctx) != nil {
		return false
	}
	gsel := d.selectStmt()
	key := &ColumnRef{Name: sp.pairs[0].inner.Name}
	gsel.Items = append([]SelectItem{{Expr: key}}, gsel.Items...)
	gsel.GroupBy = []Expr{key}
	esel := d.selectStmt()
	esel.Where = &Literal{V: boolValue(false)}

	// Keep each native catalog read. The empty derivative runs through the
	// binder only after grouped planning succeeds.
	child := e.isolatedChild()
	grouped, empty := child.bindScalarProbeDerivatives(ctx, gsel, esel, sp.pairs, sq.plan.items[0].typ)
	if grouped == nil || !d.sameSource(grouped.meta) || !d.sameSource(empty.meta) || cancelled(ctx) != nil {
		return false
	}
	state.groupedPlan, state.emptyPlan = grouped, empty
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.scalarProbeDerivativesBoundOnUse.Add(1)
	}
	return true
}

func (d *scalarProbeDeferred) sameSource(other *tableMeta) bool {
	return other != nil && other.Schema == d.source.Schema && other.Name == d.source.Name &&
		other.SnapshotAccessID == d.source.SnapshotAccessID && other.prefix() == d.source.prefix() &&
		other.index() == d.source.index() && other.SnapshotRows != nil && *other.SnapshotRows == *d.source.SnapshotRows
}

func (d *scalarProbeDeferred) selectStmt() *SelectStmt {
	avg := &Func{Name: "AVG", Args: []Expr{&ColumnRef{Name: d.quantity}}}
	factor := d.factor
	product := &Binary{Op: "*", L: avg, R: &factor}
	if !d.avgFirst {
		product.L, product.R = product.R, product.L
	}
	return &SelectStmt{From: &TableName{Schema: d.source.Schema, Name: d.source.Name},
		Items: []SelectItem{{Expr: product}}}
}
