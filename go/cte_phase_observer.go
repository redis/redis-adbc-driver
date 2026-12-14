// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

const ctePhaseObserverOption = "REDIS_ARROW_CTE_PHASE_OBSERVER"

type ctePhaseFrameKey struct{}

type ctePhaseCounters struct {
	depth, plans, runs, rows, materializeNanos, planNanos, runNanos atomic.Int64
}

type cteScalarPhaseCounters struct {
	runs, rows, nanos atomic.Int64
}

type ctePhaseObserver struct {
	defs    [3]*CTE
	ctes    [3]ctePhaseCounters
	scalars [2]cteScalarPhaseCounters
}

type ctePhaseFrame struct {
	observer *ctePhaseObserver
	parent   *ctePhaseFrame
	ordinal  int
	depth    int64
	start    time.Time
	nested   atomic.Int64
	pin      *snapshotPin
	scalars  [2]*Subquery
}

func observeCTEPhases(ctx context.Context, sel *SelectStmt) {
	if os.Getenv(ctePhaseObserverOption) != "1" || len(sel.With) != 3 ||
		sel.From == nil || len(sel.GroupBy) != 1 || len(sel.Items) != 3 {
		return
	}
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if m == nil {
		return
	}
	obs := &ctePhaseObserver{}
	for i := range sel.With {
		def := &sel.With[i]
		if def.Statement != nil || def.Recursive || def.Select == nil {
			return
		}
		obs.defs[i] = def
	}
	m.ctePhases = obs
}

func (e *executor) beginCTEPhase(ctx context.Context, key any) (context.Context, *ctePhaseFrame) {
	def, ok := key.(*CTE)
	if !ok || e.planOnly {
		return ctx, nil
	}
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if m == nil || m.ctePhases == nil {
		return ctx, nil
	}
	scope := snapshotOf(ctx)
	if scope == nil || scope.pin == nil || scope.write || scope.maintenance ||
		scope.operation || scope.partition || scope.pin.shared != nil {
		return ctx, nil
	}
	obs := m.ctePhases
	for i, target := range obs.defs {
		if def != target {
			continue
		}
		parent, _ := ctx.Value(ctePhaseFrameKey{}).(*ctePhaseFrame)
		depth := int64(1)
		if parent != nil {
			if parent.depth >= int64(len(obs.defs)) || parent.pin != scope.pin {
				return ctx, nil
			}
			depth = parent.depth + 1
		}
		f := &ctePhaseFrame{observer: obs, parent: parent, ordinal: i, depth: depth, pin: scope.pin, start: time.Now()}
		obs.ctes[i].depth.Store(depth)
		return context.WithValue(ctx, ctePhaseFrameKey{}, f), f
	}
	return ctx, nil
}

type ctePhaseClock struct {
	start  time.Time
	nested int64
}

func (f *ctePhaseFrame) clock() ctePhaseClock {
	if f == nil {
		return ctePhaseClock{}
	}
	return ctePhaseClock{time.Now(), f.nested.Load()}
}

func cteExclusiveNanos(elapsed, children int64) int64 {
	return max(0, elapsed-children)
}

func (f *ctePhaseFrame) elapsed(clock ctePhaseClock) int64 {
	return cteExclusiveNanos(time.Since(clock.start).Nanoseconds(), f.nested.Load()-clock.nested)
}

func (f *ctePhaseFrame) finish() {
	nanos := time.Since(f.start).Nanoseconds()
	f.observer.ctes[f.ordinal].materializeNanos.Add(cteExclusiveNanos(nanos, f.nested.Load()))
	if f.parent != nil {
		f.parent.nested.Add(nanos)
	}
}

func (e *executor) recordCTEPlan(ctx context.Context, f *ctePhaseFrame, clock ctePhaseClock, p *selectPlan) {
	if f == nil || p == nil {
		return
	}
	c := &f.observer.ctes[f.ordinal]
	c.plans.Add(1)
	c.planNanos.Add(f.elapsed(clock))
	if f.ordinal == 1 {
		f.scalars = e.bindCTEScalarPair(ctx, p)
	}
}

func (f *ctePhaseFrame) recordRun(clock ctePhaseClock, rows int) {
	if f == nil {
		return
	}
	c := &f.observer.ctes[f.ordinal]
	c.runs.Add(1)
	c.runNanos.Add(f.elapsed(clock))
	c.rows.Add(int64(rows))
}

// Classify only two noncorrelated bounds in the same owner, on the same
// outer field and from the same pinned source and pure filter. This only
// labels existing runs, so arithmetic and errors still use SQL evaluation.
func (e *executor) bindCTEScalarPair(ctx context.Context, p *selectPlan) [2]*Subquery {
	var pair [2]*Subquery
	var boundColumn string
	for _, term := range conjuncts(p.sel.Where, nil) {
		ref, op, value, ok := comparison(term)
		sq, scalar := value.(*Subquery)
		if !ok || !scalar || sq.Kind != SubqueryScalar {
			continue
		}
		i := 0
		switch op {
		case ">=":
		case "<=":
			i = 1
		default:
			return [2]*Subquery{}
		}
		if pair[i] != nil || boundColumn != "" && boundColumn != ref.Name ||
			!e.pureCTEScalarBound(ctx, sq) {
			return [2]*Subquery{}
		}
		boundColumn, pair[i] = ref.Name, sq
	}
	if pair[0] == nil || pair[1] == nil || pair[0] == pair[1] {
		return [2]*Subquery{}
	}
	a, b := pair[0].plan, pair[1].plan
	left := a.items[0].expr.(*Binary).L
	right := b.items[0].expr.(*Binary).L
	if a.meta.prefix() != b.meta.prefix() || a.items[0].typ != b.items[0].typ ||
		!exprEqual(left, right) || !exprEqual(a.sel.Where, b.sel.Where) {
		return [2]*Subquery{}
	}
	return pair
}

func (e *executor) pureCTEScalarBound(ctx context.Context, sq *Subquery) bool {
	p := sq.plan
	if sq.correlated || sq.Select == nil || !sq.Select.Distinct || len(sq.Select.DistinctOn) != 0 ||
		p == nil || p.sel == nil || p.meta == nil || !e.scalarCohortSource(ctx, p.meta) ||
		p.sel.From == nil || p.sel.FromSelect != nil || p.sel.FromFunc != nil || len(p.sel.With) != 0 ||
		p.setop != nil || len(p.sel.Joins) != 0 || len(p.items) != 1 || len(p.outerAggs) != 0 ||
		len(p.order) != 0 || p.sel.Limit != nil || p.sel.Offset != nil ||
		p.sel.LimitExpr != nil || p.sel.OffsetExpr != nil || p.having != nil || p.qualify != nil ||
		p.grouping != nil || p.windowed() || !p.items[0].typ.Kind.isInteger() ||
		p.sel.Where == nil || !snowflakePurePredicate(p.sel.Where, p.meta.types()) {
		return false
	}
	add, ok := p.items[0].expr.(*Binary)
	if !ok || add.Op != "+" {
		return false
	}
	column, named := add.L.(*ColumnRef)
	literal, typed := add.R.(*Literal)
	if !named || column.Outer != 0 || column.whole != nil || !typed ||
		literal.Unknown || literal.V.Null || !literal.V.T.Kind.isInteger() {
		return false
	}
	c, found := p.meta.column(column.Name)
	return found && c.Type.Kind.isInteger() &&
		(p.distinct || len(p.sel.GroupBy) == 1 && exprEqual(p.sel.GroupBy[0], add))
}

func cteScalarPhase(ctx context.Context, sq *Subquery) *cteScalarPhaseCounters {
	f, _ := ctx.Value(ctePhaseFrameKey{}).(*ctePhaseFrame)
	if f != nil {
		scope := snapshotOf(ctx)
		if scope == nil || scope.pin != f.pin {
			return nil
		}
		for i, candidate := range f.scalars {
			if sq == candidate {
				return &f.observer.scalars[i]
			}
		}
	}
	return nil
}

func (o *ctePhaseObserver) export(out map[string]int64) {
	if o == nil {
		return
	}
	for i := range o.ctes {
		c := &o.ctes[i]
		key := "cte_phase_" + strconv.Itoa(i+1) + "_"
		out[key+"depth"] = c.depth.Load()
		out[key+"plans"] = c.plans.Load()
		out[key+"runs"] = c.runs.Load()
		out[key+"rows"] = c.rows.Load()
		out[key+"materialize_exclusive_ns"] = c.materializeNanos.Load()
		out[key+"plan_exclusive_ns"] = c.planNanos.Load()
		out[key+"run_exclusive_ns"] = c.runNanos.Load()
	}
	for i := range o.scalars {
		c := &o.scalars[i]
		key := "cte_scalar_phase_" + strconv.Itoa(i+1) + "_"
		out[key+"runs"] = c.runs.Load()
		out[key+"rows"] = c.rows.Load()
		out[key+"ns"] = c.nanos.Load()
	}
}
