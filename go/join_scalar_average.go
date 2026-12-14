// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strings"
	"time"
)

const reuseJoinedScalarAverageOption = "REDIS_ARROW_REUSE_JOINED_SCALAR_AVERAGE"
const reuseJoinedScalarAverageRows = 8192
const reuseJoinedScalarAverageKeys = 128

// This spans only optional planning and the existing completed join.
func joinedScalarAveragePhaseMetrics(ctx context.Context) *arrowHashScanMetrics {
	if os.Getenv("REDIS_ARROW_JOINED_SCALAR_AVERAGE_PHASES") != "1" {
		return nil
	}
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	return m
}

type joinedScalarAverageCollectionKey struct{}

// These clocks cover only the exact join being collected for scalar average
// reuse. A nested streamed branch or eager fallback for another join cannot
// alter the parent join's milestones.
type joinedScalarAverageCollection struct {
	plan *joinPlan

	streamStart, streamShapeDone, streamDimensionsDone, streamDone time.Time
	eagerStart, eagerOrderStart, eagerOrderDone, eagerDone         time.Time
}

func scalarAverageCollection(ctx context.Context, jp *joinPlan) *joinedScalarAverageCollection {
	c, _ := ctx.Value(joinedScalarAverageCollectionKey{}).(*joinedScalarAverageCollection)
	if c != nil && c.plan == jp {
		return c
	}
	return nil
}

func (c *joinedScalarAverageCollection) record(m *arrowHashScanMetrics) {
	m.joinedScalarAverageStreamAttemptNanos.Add(c.streamDone.Sub(c.streamStart).Nanoseconds())
	if !c.eagerStart.IsZero() {
		m.joinedScalarAverageEagerScans.Add(1)
		if c.eagerOrderStart.IsZero() {
			// An empty join or the earlier compute path completed without joinOrder.
			m.joinedScalarAverageEagerPlanNanos.Add(c.eagerDone.Sub(c.eagerStart).Nanoseconds())
			return
		}
		m.joinedScalarAverageEagerPlanNanos.Add(c.eagerOrderStart.Sub(c.eagerStart).Nanoseconds())
		m.joinedScalarAverageEagerOrderNanos.Add(c.eagerOrderDone.Sub(c.eagerOrderStart).Nanoseconds())
		m.joinedScalarAverageEagerReadJoinNanos.Add(c.eagerDone.Sub(c.eagerOrderDone).Nanoseconds())
		return
	}
	m.joinedScalarAverageStreamedScans.Add(1)
	// An admitted shape can finish with an empty result before fact demand.
	if c.streamDimensionsDone.IsZero() {
		c.streamDimensionsDone = c.streamDone
	}
	m.joinedScalarAverageStreamShapeNanos.Add(c.streamShapeDone.Sub(c.streamStart).Nanoseconds())
	m.joinedScalarAverageStreamDimensionNanos.Add(c.streamDimensionsDone.Sub(c.streamShapeDone).Nanoseconds())
	m.joinedScalarAverageStreamFactNanos.Add(c.streamDone.Sub(c.streamDimensionsDone).Nanoseconds())
}

type joinedScalarAverage struct {
	sq       *Subquery
	avg      *Func
	avgType  ColType
	key      string
	keyType  ColType
	quantity string
	input    ColType
}

func (e *executor) bindJoinedScalarAverage(ctx context.Context, jp *joinPlan, residual Expr, types map[string]ColType) *joinedScalarAverage {
	scope := snapshotOf(ctx)
	if scope == nil || scope.partition || e.planOnly || e.outer != nil || e.gpu != nil || e.dmlSnapshots != nil ||
		e.store == nil || e.store.restrictedReader || e.store.flexEnabled() || len(jp.items) != 2 || len(jp.merged) != 0 {
		return nil
	}
	for _, it := range jp.items {
		if !e.publishedJoinSource(ctx, it.base) || it.base.SnapshotOverlay || len(it.base.SnapshotSegments) != 0 ||
			it.on != nil || it.nullable || it.isolated || it.lateral != nil || it.natural || len(it.using) != 0 || len(it.scopeRels) != 0 ||
			it.kind != "" && it.kind != "INNER" && it.kind != "CROSS" {
			return nil
		}
	}
	terms := conjuncts(residual, nil)
	if len(terms) < 2 || len(terms) > 8 {
		return nil
	}
	var comparison *Binary
	var sq *Subquery
	for _, term := range terms {
		b, ok := term.(*Binary)
		if !ok || b.Op != "<" {
			continue
		}
		if scalar, ok := b.R.(*Subquery); ok {
			if sq != nil {
				return nil
			}
			sq, comparison = scalar, b
		}
	}
	if sq == nil || sq.scalar == nil || len(sq.scalar.pairs) != 1 || len(sq.outerRefs) != 1 || sq.plan == nil {
		return nil
	}
	outerQuantity, direct := comparison.L.(*ColumnRef)
	if !direct || outerQuantity.Outer != 0 || outerQuantity.whole != nil || outerQuantity.outerAgg != nil {
		return nil
	}
	pair := sq.scalar.pairs[0]
	outerRef := sq.outerRefs[0]
	if sq.plan.sel == nil || sq.plan.meta == nil ||
		len(sq.plan.items) != 1 || outerRef.up != 0 || outerRef.name != pair.outer {
		return nil
	}
	// The inner equality must be its whole input predicate. Both source
	// permits and column identity still come from the ordinary SQL binder.
	actual, ok := scalarProbeEquality(sq.plan.sel.Where, sq.plan.meta)
	if !ok || actual.outer != pair.outer || actual.inner.Name != pair.inner.Name {
		return nil
	}
	fact, dimension := jp.items[0], jp.items[1]
	if strings.HasPrefix(outerQuantity.Name, dimension.prefix) {
		fact, dimension = dimension, fact
	}
	base, inner := fact.base, sq.plan.meta
	if len(fact.pushed) != 0 || !e.publishedJoinSource(ctx, inner) || inner.SnapshotOverlay || len(inner.SnapshotSegments) != 0 ||
		base.Schema != inner.Schema || base.Name != inner.Name || base.SnapshotAccessID != inner.SnapshotAccessID ||
		base.prefix() != inner.prefix() || base.index() != inner.index() || *base.SnapshotRows != *inner.SnapshotRows {
		return nil
	}
	dimName, dimRef := strings.CutPrefix(pair.outer, dimension.prefix)
	dimKey, dimCol := dimension.base.column(dimName)
	factKey, factCol := base.column(pair.inner.Name)
	if !dimRef || !dimCol || !factCol || !dimKey.Type.Kind.isInteger() || dimKey.Type.Alias != "" || factKey.Type != dimKey.Type ||
		factKey.field() != pair.col.field() || factKey.MissingThrough != 0 || dimKey.MissingThrough != 0 {
		return nil
	}
	equi := 0
	for _, term := range terms {
		if term == comparison {
			continue
		}
		if b, ok := term.(*Binary); ok && b.Op == "=" {
			l, lok := b.L.(*ColumnRef)
			r, rok := b.R.(*ColumnRef)
			want := fact.prefix + factKey.Name
			if lok && rok && l.Outer == 0 && r.Outer == 0 && l.whole == nil && r.whole == nil &&
				(l.Name == want && r.Name == pair.outer || r.Name == want && l.Name == pair.outer) {
				equi++
				continue
			}
		}
		owners, movable := jp.itemsOf(term)
		if !movable || len(owners) != 1 || jp.items[owners[0]] != dimension || !snowflakePurePredicate(term, types) {
			return nil
		}
	}
	if equi != 1 {
		return nil
	}

	product, ok := sq.plan.items[0].expr.(*Binary)
	if !ok || product.Op != "*" {
		return nil
	}
	avg, found := product.L.(*Func)
	literal, constant := product.R.(*Literal)
	if !found {
		avg, found = product.R.(*Func)
		literal, constant = product.L.(*Literal)
	}
	if !found || !constant || literal.Unknown || literal.V.Null || !literal.V.T.Kind.isInteger() && literal.V.T.Kind != KindDecimal ||
		avg.Name != "AVG" || avg.Star || avg.Distinct || avg.Filter != nil || len(avg.OrderBy) != 0 || len(avg.Args) != 1 {
		return nil
	}
	ref, ok := avg.Args[0].(*ColumnRef)
	if !ok || ref.Outer != 0 || ref.whole != nil || fact.prefix+ref.Name != outerQuantity.Name {
		return nil
	}
	c, outerColumn := base.column(ref.Name)
	in, innerColumn := inner.column(ref.Name)
	if !outerColumn || !innerColumn || c.field() != in.field() || c.Type != in.Type || c.Encoding != in.Encoding ||
		c.MissingThrough != 0 || in.MissingThrough != 0 || c.Type.Alias != "" ||
		!(c.Type.Kind == KindDecimal || c.Type.Kind.isInteger()) {
		return nil
	}
	t, err := inferType(avg, inner.types(), e.paramTypes)
	if err != nil {
		return nil
	}
	return &joinedScalarAverage{sq: sq, avg: avg, avgType: t, key: pair.outer, keyType: dimKey.Type, quantity: outerQuantity.Name, input: c.Type}
}

// Every fact row under a selected key occurs in the completed inner join
// with the same positive multiplicity, the number of matching dimension
// rows. This multiplier cancels in the exact AVG. The caller still checks
// its original residual and aggregates the original joined rows.
func (e *executor) reuseJoinedScalarAverage(ctx context.Context, jp *joinPlan, residual Expr, rows []map[string]Value, env *evalEnv) *Subquery {
	if jp == nil || len(rows) == 0 || len(rows) > reuseJoinedScalarAverageRows ||
		os.Getenv(reuseJoinedScalarAverageOption) != "1" {
		return nil
	}
	b := e.bindJoinedScalarAverage(ctx, jp, residual, env.types)
	if b == nil || len(e.cache.memo[b.sq]) != 0 {
		return nil
	}
	type group struct {
		key string
		avg *accumulator
	}
	groups := make(map[int64]group)
	for _, row := range rows {
		if cancelled(ctx) != nil {
			return nil
		}
		key, keyOK := row[b.key]
		qty, qtyOK := row[b.quantity]
		if !keyOK || key.Null || key.T != b.keyType || !qtyOK || qty.T != b.input ||
			!qty.Null && qty.T.Kind == KindDecimal && qty.D == nil {
			return nil
		}
		g, ok := groups[key.I]
		if !ok {
			if len(groups) == reuseJoinedScalarAverageKeys {
				return nil
			}
			memoKey, err := subqueryMemoKey(b.sq, func(ref outerRef) (Value, error) { return rowValue(row, env.types, ref.name) })
			if err != nil {
				return nil
			}
			g = group{key: memoKey, avg: newAccumulator(b.avg)}
			groups[key.I] = g
		}
		g.avg.add(qty)
	}
	memo := make(map[string][][]Value, len(groups))
	inner := e.newEnv(ctx, b.sq.plan.meta.types(), e.params)
	inner.aggs = make(map[*Func]Value, 1)
	for _, g := range groups {
		if cancelled(ctx) != nil {
			return nil
		}
		v, err := g.avg.result(inner, b.avgType)
		if err != nil {
			return nil
		}
		inner.aggs[b.avg] = v
		value, err := inner.eval(b.sq.plan.items[0].expr)
		if err != nil {
			return nil
		}
		memo[g.key] = [][]Value{{value}}
	}
	e.cache.memo[b.sq] = memo
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.joinedScalarAverageRows.Add(int64(len(rows)))
		m.joinedScalarAverageKeys.Add(int64(len(groups)))
	}
	return b.sq
}
