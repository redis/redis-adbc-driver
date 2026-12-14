// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"os"
	"slices"
	"strings"
)

const filteredTailCountOption = "REDIS_ARROW_FILTERED_TAIL_COUNT"
const filteredTailCountGroups = 8192

type filteredTailCountKey struct{}

type filteredTailCount struct {
	native *selectPlan
	tail   *tableMeta
	key    columnMeta
	inputs []columnMeta
	where  Expr
	order  [3]int
	groups [2]columnMeta
	trace  *arrowHashScanMetrics
}

func (e *executor) arrowFilteredTailCount(ctx context.Context, plan *selectPlan, wp wherePlan,
	aggs []*Func, params []Value, trace *arrowHashScanMetrics,
) ([]aggGroup, bool, error) {
	if os.Getenv(filteredTailCountOption) != "1" || wp.none || wp.keys != nil || len(params) != 0 ||
		e.outer != nil || !e.managedSegmentStarAvailable(ctx) || e.store.restrictedReader {
		return nil, false, nil
	}
	trace.noteFilteredTailCount(tailTraceEligible)
	direct := e.store.client.(*directRedisClient)
	if !direct.segmentJoinLocalIntegerOR || os.Getenv("REDIS_ARROW_LOCAL_INTEGER_OR") != "1" {
		return nil, false, nil
	}
	trace.noteFilteredTailCount(tailTraceV12)
	bound := e.bindFilteredTailCount(ctx, plan, plan.sel.Where, aggs, trace)
	if bound == nil {
		return nil, false, nil
	}
	trace.noteFilteredTailCount(tailTraceLowered)
	partial, used, err := e.arrowSegmentTableJoin(context.WithValue(ctx, filteredTailCountKey{}, bound),
		bound.native, wherePlan{residual: bound.native.sel.Where}, aggs, nil)
	if err != nil || !used || len(partial) > filteredTailCountGroups {
		return nil, false, cancelled(ctx)
	}
	trace.noteFilteredTailCount(tailTraceNativeGroups)
	weights := make(map[int64]int64)
	for _, group := range partial {
		v, found := group.rep[bound.key.Name]
		if !found || v.T != bound.key.Type {
			return nil, false, nil
		}
		if !v.Null {
			weights[v.I] = 0
		}
	}
	trace.noteFilteredTailCount(tailTraceDemand)
	if len(weights) != 0 {
		if ok, err := e.readFilteredTailCounts(ctx, bound, weights); !ok || err != nil {
			return nil, false, cancelled(ctx)
		}
	}
	trace.noteFilteredTailCount(tailTraceTailComplete)
	groups, used, err := mergeFilteredTailCounts(ctx, bound, aggs[0], partial, weights)
	if used && err == nil {
		trace.noteFilteredTailCount(tailTraceMerged)
		if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
			m.filteredTailCountPlans.Add(1)
			m.filteredTailCountPartials.Add(int64(len(partial)))
			m.filteredTailCountGroups.Add(int64(len(groups)))
		}
	}
	return groups, used, err
}

func (e *executor) bindFilteredTailCount(ctx context.Context, plan *selectPlan, where Expr, aggs []*Func, trace *arrowHashScanMetrics) *filteredTailCount {
	jp, sel := plan.meta.join, plan.sel
	if jp == nil || len(jp.items) != 4 || len(jp.merged) != 0 || len(jp.unseen) != 0 ||
		len(sel.Joins) != 3 || len(sel.GroupBy) != 2 || plan.grouping != nil || plan.windowed() ||
		plan.distinct || plan.having != nil || len(plan.order) != 0 || len(plan.extraNeed) != 0 ||
		len(plan.outerAggs) != 0 || sel.Limit != nil || sel.LimitExpr != nil ||
		sel.Offset != nil || sel.OffsetExpr != nil || len(aggs) != 1 {
		return nil
	}
	count := aggs[0]
	if count.Name != "COUNT" || !count.Star || count.Distinct || !directScalarAggregateInputs(aggs) {
		return nil
	}
	trace.noteFilteredTailCount(tailTraceShape)
	for i, item := range jp.items {
		m := item.base
		if (item.kind != "" && item.kind != "INNER" && item.kind != "CROSS") || (i > 0 && !item.comma) ||
			item.on != nil || item.nullable || item.natural || len(item.using) != 0 ||
			item.lateral != nil || item.isolated || len(item.scopeRels) != 0 || !e.scalarCohortSource(ctx, m) ||
			m.SnapshotOverlay || len(m.SnapshotSegments) != 0 || m.SnapshotArrow == nil ||
			m.SnapshotArrow.Data != snapshotDataID(m.prefix()) {
			return nil
		}
		for _, previous := range jp.items[:i] {
			if sameSemiTable(m, previous.base) {
				return nil
			}
		}
	}
	tail, fact := jp.items[3], jp.items[0].view()
	if *tail.base.SnapshotRows > arrowManagedSegmentRows {
		return nil
	}
	trace.noteFilteredTailCount(tailTraceSources)
	b := &filteredTailCount{tail: tail.view(), trace: trace}
	for i, expr := range sel.GroupBy {
		col, ok := arrowFixedColumn(fact, expr)
		if !ok || !col.Type.Kind.isInteger() {
			return nil
		}
		b.groups[i] = col
	}
	if b.groups[0].Name == b.groups[1].Name {
		return nil
	}
	for field := range aggregateRepresentativeNeed(plan, aggs) {
		if field != b.groups[0].Name && field != b.groups[1].Name {
			return nil
		}
	}
	trace.noteFilteredTailCount(tailTraceGrouping)
	var tailPreds, nativePreds []Expr
	var tailField string
	var factEdges [4]columnMeta
	var disjointRangeOwner int
	guarded := false
	for _, term := range conjuncts(where, nil) {
		refs, movable := jp.itemsOf(term)
		if !movable || !filteredTailCountPure(term) {
			return nil
		}
		if len(refs) == 2 && refs[0] == 0 {
			side := refs[1]
			_, key, field, ok := weightedRollupTailEdge(plan.meta, jp.items[side], []Expr{term})
			if !ok || factEdges[side].Name != "" {
				return nil
			}
			factEdges[side] = key
			if side == 3 {
				b.key, tailField = key, field
				continue
			}
		} else if len(refs) != 1 {
			return nil
		} else if refs[0] == 3 {
			tailPreds = append(tailPreds, term)
			guarded = guarded || exprContains(term, func(x Expr) bool { _, ok := x.(*Case); return ok })
			continue
		} else if refs[0] > 0 {
			if lowered := filteredTailRangeOR(plan.meta, term); lowered != nil {
				if disjointRangeOwner != 0 {
					return nil
				}
				disjointRangeOwner, term = refs[0], lowered
			}
		}
		nativePreds = append(nativePreds, term)
	}
	trace.noteFilteredTailCount(tailTracePredicates)
	guardedEdges := guarded && b.key.Name != "" && factEdges[1].Name != "" && factEdges[2].Name != ""
	if guardedEdges {
		trace.noteFilteredTailCount(tailTraceGuardedEdges)
	}
	if disjointRangeOwner != 0 {
		trace.noteFilteredTailCount(tailTraceRangeOR)
	}
	if !guardedEdges || disjointRangeOwner == 0 {
		return nil
	}
	// Join-plan columns name SQL values. Resolve the physical field on
	// the source before checking the projection's ordered probe key.
	probeKey := factEdges[disjointRangeOwner]
	physical, ok := fact.column(probeKey.Name)
	if !ok || physical.Type != probeKey.Type || physical.Encoding != "" ||
		fact.SnapshotArrow.Filter != physical.field() {
		return nil
	}
	trace.noteFilteredTailCount(tailTraceEdgesAndOrder)
	b.where = andAll(tailPreds)
	tailFields := map[string]bool{}
	columnRefs(b.where, tailFields)
	for _, col := range b.tail.Columns {
		if col.field() == tailField {
			b.inputs = append(b.inputs, col)
			delete(tailFields, col.Name)
			break
		}
	}
	if len(b.inputs) != 1 {
		return nil
	}
	for _, field := range b.tail.Columns {
		if !tailFields[field.Name] {
			continue
		}
		col, ok := arrowFixedColumn(b.tail, &ColumnRef{Name: field.Name})
		if !ok || col.Encoding != "" {
			return nil
		}
		p := b.tail.SnapshotArrow
		if scale, projected := p.columnScale(col.field()); col.Type.Kind.isInteger() && projected && scale == 0 ||
			plainScanText(col.Type) && p.Strings[col.field()] {
			b.inputs = append(b.inputs, col)
			delete(tailFields, col.Name)
			continue
		}
		return nil
	}
	if len(tailFields) != 0 || len(b.inputs) > 8 {
		return nil
	}
	lower := *plan
	private := *sel
	private.Where = andAll(nativePreds)
	private.GroupBy = append(slices.Clone(sel.GroupBy), &ColumnRef{Name: b.key.Name})
	private.Joins = slices.Clone(sel.Joins[:2])
	lower.sel = &private
	meta := *plan.meta
	meta.Columns = slices.DeleteFunc(slices.Clone(meta.Columns), func(col columnMeta) bool {
		return strings.HasPrefix(col.Name, tail.prefix)
	})
	meta.join = &joinPlan{items: slices.Clone(jp.items[:3])}
	lower.meta = &meta
	b.native = &lower
	b.order = [3]int{0, disjointRangeOwner, 3 - disjointRangeOwner}
	return b
}

func filteredTailCountPure(expr Expr) bool {
	return !exprContains(expr, func(x Expr) bool {
		switch n := x.(type) {
		case *Literal:
			return false
		case *ColumnRef:
			_, ok := arrowComputeColumn(n)
			return !ok
		case *Case:
			return n.Operand != nil || len(n.Whens) != 1
		case *Binary:
			return n.nested || n.keyDemand || !slices.Contains(
				[]string{"AND", "OR", "=", "<>", "!=", "<", "<=", ">", ">=", "+", "-", "*", "/"}, n.Op)
		default:
			return true
		}
	})
}

// An OR of two closed integer ranges retains UNKNOWN for NULL and becomes
// a bounded same-side equality disjunction accepted by the V12 binder.
func filteredTailRangeOR(meta *tableMeta, expr Expr) Expr {
	or, ok := expr.(*Binary)
	if !ok || or.Op != "OR" {
		return nil
	}
	var column columnMeta
	var values []Expr
	for _, arm := range []Expr{or.L, or.R} {
		terms := conjuncts(arm, nil)
		if len(terms) != 2 {
			return nil
		}
		var lo, hi int64
		for i, term := range terms {
			ref, op, rhs, ok := comparison(term)
			if !ok || op != [2]string{">=", "<="}[i] {
				return nil
			}
			col, found := arrowFixedColumn(meta, ref)
			literal, ok := rhs.(*Literal)
			if !found || !col.Type.Kind.isInteger() || !ok || literal.V.Null || !literal.V.T.Kind.isInteger() ||
				column.Name != "" && column != col {
				return nil
			}
			column = col
			if i == 0 {
				lo = literal.V.I
			} else {
				hi = literal.V.I
			}
		}
		if hi < lo || uint64(hi)-uint64(lo) >= uint64(8-len(values)) {
			return nil
		}
		for n := lo; ; n++ {
			values = append(values, &Binary{Op: "=", L: &ColumnRef{Name: column.Name}, R: &Literal{V: intValue(typeInt64, n)}})
			if n == hi {
				break
			}
		}
	}
	var out Expr = values[0]
	for _, term := range values[1:] {
		out = &Binary{Op: "OR", L: out, R: term}
	}
	return out
}

func (e *executor) readFilteredTailCounts(ctx context.Context, bound *filteredTailCount, weights map[int64]int64) (bool, error) {
	need := make(map[string]bool, len(bound.inputs))
	items := make([]planItem, 0, len(bound.inputs))
	for _, col := range bound.inputs {
		need[col.Name] = true
		items = append(items, planItem{expr: &ColumnRef{Name: col.Name}})
	}
	env := e.newEnv(ctx, bound.tail.types(), nil)
	row := make(map[string]Value, len(items))
	var seen int64
	used, err := e.scanAggregateProjection(ctx, scanRequest{meta: bound.tail,
		where: wherePlan{query: "*"}, need: need, aggregateInputs: true}, nil, items, func(values []Value) error {
		seen++
		if seen > *bound.tail.SnapshotRows || values[0].T != bound.key.Type {
			return errArrowFixedBudget
		}
		key := values[0]
		if _, ok := weights[key.I]; key.Null || !ok {
			return nil
		}
		for i, col := range bound.inputs {
			row[col.Name] = values[i]
		}
		if pass, err := starResidualPasses(env, bound.where, row); !pass || err != nil {
			return err
		}
		weights[key.I]++
		return nil
	})
	if err != nil || !used || seen != *bound.tail.SnapshotRows {
		return false, err
	}
	return true, snapshotOf(ctx).pin.valid(ctx)
}

func mergeFilteredTailCounts(ctx context.Context, bound *filteredTailCount, count *Func,
	partial []aggGroup, weights map[int64]int64,
) ([]aggGroup, bool, error) {
	positions := make(map[compactFixedWindowKey]int)
	var groups []aggGroup
	for i, group := range partial {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, true, err
		}
		key := group.rep[bound.key.Name]
		weight := weights[key.I]
		if key.Null || weight == 0 {
			continue
		}
		n, found := group.results[count]
		if !found || n.T != typeInt64 || n.Null || n.I <= 0 || n.I > math.MaxInt64/weight {
			return nil, false, nil
		}
		contribution := n.I * weight
		var pair compactFixedWindowKey
		var vals [2]Value
		for j, col := range bound.groups {
			v, found := group.rep[col.Name]
			if !found || v.T != col.Type {
				return nil, false, nil
			}
			vals[j] = v
			if v.Null {
				pair.nulls |= 1 << j
			} else {
				pair.values[j] = v.I
			}
		}
		if idx, exists := positions[pair]; exists {
			previous := groups[idx].results[count].I
			if previous > math.MaxInt64-contribution {
				return nil, false, nil
			}
			groups[idx].results[count] = intValue(typeInt64, previous+contribution)
		} else {
			positions[pair] = len(groups)
			groups = append(groups, aggGroup{
				rep:     map[string]Value{bound.groups[0].Name: vals[0], bound.groups[1].Name: vals[1]},
				results: map[*Func]Value{count: intValue(typeInt64, contribution)},
			})
		}
	}
	return groups, true, nil
}
