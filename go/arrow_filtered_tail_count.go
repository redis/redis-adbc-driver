// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"slices"
	"strings"
)

const filteredTailCountOption = "REDIS_ARROW_FILTERED_TAIL_COUNT"
const filteredTailClosedRangeOption = "REDIS_ARROW_FILTERED_TAIL_CLOSED_RANGE"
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
}

func (e *executor) arrowFilteredTailCount(ctx context.Context, plan *selectPlan, wp wherePlan,
	aggs []*Func, params []Value,
) ([]aggGroup, bool, error) {
	if !arrowProfileOptimization(ctx, filteredTailCountOption) || wp.none || wp.keys != nil || len(params) != 0 ||
		e.outer != nil || !e.managedSegmentStarAvailable(ctx) || e.store.restrictedReader {
		return nil, false, nil
	}
	direct := e.store.client.(*directRedisClient)
	if !direct.segmentJoinLocalIntegerOR || !arrowProfileOptimization(ctx, "REDIS_ARROW_LOCAL_INTEGER_OR") {
		return nil, false, nil
	}
	bound := e.bindFilteredTailCount(ctx, plan, plan.sel.Where, aggs)
	if bound == nil {
		return nil, false, nil
	}
	partial, used, err := e.arrowSegmentTableJoin(context.WithValue(ctx, filteredTailCountKey{}, bound),
		bound.native, wherePlan{residual: bound.native.sel.Where}, aggs, nil)
	if err != nil || !used || len(partial) > filteredTailCountGroups {
		return nil, false, cancelled(ctx)
	}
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
	// The terminal projection is still an authoritative source read,
	// including when the three-way reduction found no join keys.
	if ok, err := e.readFilteredTailCounts(ctx, bound, weights); !ok || err != nil {
		return nil, false, cancelled(ctx)
	}
	groups, used, err := mergeFilteredTailCounts(ctx, bound, aggs[0], partial, weights)
	if used && err == nil {
		if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
			m.filteredTailCountPlans.Add(1)
			m.filteredTailCountPartials.Add(int64(len(partial)))
			m.filteredTailCountGroups.Add(int64(len(groups)))
		}
	}
	return groups, used, err
}

func (e *executor) bindFilteredTailCount(ctx context.Context, plan *selectPlan, where Expr, aggs []*Func) *filteredTailCount {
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
	b := &filteredTailCount{tail: tail.view()}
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
	var tailPreds, nativePreds []Expr
	tailTypes := b.tail.types()
	var tailField string
	var factEdges [4]columnMeta
	var rangeOwner int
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
			if !snowflakePurePredicate(term, tailTypes) {
				if guarded || !filteredTailGuardedRatio(term, tailTypes) {
					return nil
				}
				guarded = true
			}
			tailPreds = append(tailPreds, term)
			continue
		} else if refs[0] > 0 {
			if lowered := filteredTailRangeOR(plan.meta, term); lowered != nil {
				if rangeOwner != 0 {
					return nil
				}
				rangeOwner, term = refs[0], lowered
			}
		}
		nativePreds = append(nativePreds, term)
	}
	if rangeOwner == 0 && arrowProfileOptimization(ctx, filteredTailClosedRangeOption) {
		rangeOwner = filteredTailClosedRangeOwner(plan.meta, nativePreds)
	}
	if !guarded || b.key.Name == "" || factEdges[1].Name == "" || factEdges[2].Name == "" || rangeOwner == 0 {
		return nil
	}
	// A join output retains the SQL name. Resolve its physical source
	// column before comparing with the projection's ordered probe key.
	probeKey := factEdges[rangeOwner]
	physical, ok := fact.column(probeKey.Name)
	if !ok || physical.Type != probeKey.Type || physical.Encoding != "" || physical.MissingThrough != 0 ||
		fact.SnapshotArrow.Filter != physical.field() {
		return nil
	}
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
	b.order = [3]int{0, rangeOwner, 3 - rangeOwner}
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

// Match only the checked, one-arm ratio with a guard on the same integer
// denominator. Other local filters must already pass the ordinary pure
// predicate proof. The ratio still runs through the original SQL evaluator.
func filteredTailGuardedRatio(expr Expr, types map[string]ColType) bool {
	predicate, ok := expr.(*Binary)
	if !ok || predicate.Op != ">" || !filteredTailNumericLiteral(predicate.R) {
		return false
	}
	guarded, ok := predicate.L.(*Case)
	if !ok || guarded.Operand != nil || len(guarded.Whens) != 1 {
		return false
	}
	if guarded.Else != nil {
		null, ok := guarded.Else.(*Literal)
		if !ok || !null.V.Null {
			return false
		}
	}
	arm := guarded.Whens[0]
	denominator, op, threshold, ok := comparison(arm.When)
	if !ok || op != ">" || !types[denominator.Name].Kind.isInteger() {
		return false
	}
	zero, ok := threshold.(*Literal)
	if !ok || zero.V.Null || !zero.V.T.Kind.isInteger() || zero.V.I != 0 {
		return false
	}
	ratio, ok := arm.Then.(*Binary)
	if !ok || ratio.Op != "/" {
		return false
	}
	right, ok := arrowComputeColumn(ratio.R)
	if !ok || right.Name != denominator.Name {
		return false
	}
	numerator, ok := ratio.L.(*Binary)
	if !ok || numerator.Op != "*" || !filteredTailNumericLiteral(numerator.R) {
		return false
	}
	dependents, ok := arrowComputeColumn(numerator.L)
	return ok && types[dependents.Name].Kind.isInteger()
}

func filteredTailNumericLiteral(expr Expr) bool {
	lit, ok := expr.(*Literal)
	return ok && !lit.Unknown && !lit.V.Null && lit.V.T.Alias == "" &&
		(lit.V.T.Kind.isInteger() || lit.V.T.Kind == KindDecimal && lit.V.D != nil)
}

// A short, closed interval on the date-side dimension can keep its ordinary
// native bounds. A BETWEEN expression is bound as consecutive conjuncts.
func filteredTailClosedRangeOwner(meta *tableMeta, terms []Expr) int {
	var owner int
	for i := 1; i < len(terms); i++ {
		_, lo, hi, ok := filteredTailIntegerRange(meta, terms[i-1:i+1])
		if !ok || uint64(hi)-uint64(lo) >= 8 {
			continue
		}
		refs, movable := meta.join.itemsOf(terms[i-1])
		if !movable || len(refs) != 1 || refs[0] < 1 || refs[0] > 2 {
			continue
		}
		if owner != 0 {
			return 0
		}
		owner = refs[0]
	}
	return owner
}

func filteredTailIntegerRange(meta *tableMeta, terms []Expr) (columnMeta, int64, int64, bool) {
	var column columnMeta
	var bound [2]int64
	if len(terms) != len(bound) {
		return columnMeta{}, 0, 0, false
	}
	for i, term := range terms {
		ref, op, rhs, ok := comparison(term)
		if !ok || op != [2]string{">=", "<="}[i] {
			return columnMeta{}, 0, 0, false
		}
		col, found := arrowFixedColumn(meta, ref)
		literal, ok := rhs.(*Literal)
		if !found || !col.Type.Kind.isInteger() || !ok || literal.V.Null || !literal.V.T.Kind.isInteger() ||
			i != 0 && column != col {
			return columnMeta{}, 0, 0, false
		}
		column, bound[i] = col, literal.V.I
	}
	return column, bound[0], bound[1], bound[0] <= bound[1]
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
		col, lo, hi, valid := filteredTailIntegerRange(meta, conjuncts(arm, nil))
		if !valid || column.Name != "" && column != col || uint64(hi)-uint64(lo) >= uint64(8-len(values)) {
			return nil
		}
		column = col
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
		if err := cancelled(ctx); err != nil {
			return err
		}
		seen++
		if seen > *bound.tail.SnapshotRows || len(values) != len(bound.inputs) || values[0].T != bound.key.Type {
			return errArrowFixedBudget
		}
		for i, col := range bound.inputs {
			row[col.Name] = values[i]
		}
		// Evaluate the complete source predicate before weighting. A
		// speculative evaluation or read error discards the entire path so
		// the ordinary executor reports errors in its usual order.
		if pass, err := starResidualPasses(env, bound.where, row); !pass || err != nil {
			return err
		}
		if key := values[0]; !key.Null {
			if _, exists := weights[key.I]; exists {
				weights[key.I]++
			}
		}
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
