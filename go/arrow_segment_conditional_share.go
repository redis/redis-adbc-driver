// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"

	"github.com/apache/arrow-adbc/go/adbc"
)

const arrowJoinShareLeafRows = 64

type arrowJoinShare struct {
	numerator, denominator *Func
	amount                 *Func
	year                   arrowJoinProjectionGroup
	yearInput              Expr
	label                  columnMeta
	match                  string
	numType, denType       ColType
}

// Conditional share queries can collapse two small leaves before a projected
// join. A singleton filtered leaf becomes one equality. An unconditional
// label leaf with a unique, contiguous key domain becomes a pair of bounds.
// Reduce by that key and compute CASE-based subtotals from the labels.
func (e *executor) arrowDerivedConditionalShare(ctx context.Context, outer, inner *selectPlan,
	aggs []*Func, params []Value,
) ([]aggGroup, bool, error) {
	if !arrowReadOptimizationEnabled("REDIS_ARROW_DERIVED_CONDITIONAL_SHARE") || outer.grouping != nil ||
		outer.sel.Where != nil || len(outer.outerAggs) != 0 || len(outer.sel.GroupBy) != 1 || len(aggs) != 2 ||
		!arrowDerivedJoinSource(inner) || len(inner.meta.join.items) != arrowTableJoinV3MaxRelations+2 {
		return nil, false, nil
	}
	layout, ok := bindArrowJoinShare(outer, inner, aggs)
	if !ok {
		return nil, false, nil
	}
	jp := inner.meta.join
	if len(jp.merged) != 0 || len(jp.unseen) != 0 {
		return nil, false, nil
	}
	for _, item := range jp.items {
		if item.kind != "" && item.kind != "CROSS" && item.kind != "INNER" ||
			item.on != nil || item.natural || len(item.using) != 0 || item.isolated ||
			item.lateral != nil || len(item.scopeRels) != 0 {
			return nil, false, nil
		}
	}
	terms := conjuncts(inner.sel.Where, nil)
	label, filter := e.arrowJoinShareLeaves(ctx, inner.meta, terms, layout.label)
	if label == nil || filter == nil || label.other == filter.index || filter.other == label.index {
		return nil, false, nil
	}
	labels, ok, err := e.readArrowShareLeaf(ctx, label, layout.label, params)
	if !ok || err != nil {
		return nil, ok, err
	}
	filters, ok, err := e.readArrowShareLeaf(ctx, filter, columnMeta{}, params)
	if !ok || err != nil {
		return nil, ok, err
	}
	if len(filters) != 1 || len(labels) == 0 {
		return nil, false, nil
	}
	var filterKey int64
	for k := range filters {
		filterKey = k
	}
	first := true
	var lo, hi int64
	for k := range labels {
		if first {
			lo, hi, first = k, k, false
		} else {
			lo, hi = min(lo, k), max(hi, k)
		}
	}
	if uint64(hi)-uint64(lo) != uint64(len(labels)-1) {
		return nil, false, nil
	}

	var residual []Expr
	for _, term := range terms {
		if !slices.Contains(label.remove, term) && !slices.Contains(filter.remove, term) {
			residual = append(residual, term)
		}
	}
	restrict := func(leaf *arrowShareLeaf, op string, v int64) Expr {
		return &Binary{Op: op, L: &ColumnRef{Name: leaf.neighbor.Name}, R: &Literal{V: intValue(leaf.neighbor.Type, v)}}
	}
	residual = append(residual, restrict(filter, "=", filterKey), restrict(label, ">=", lo), restrict(label, "<=", hi))
	joined := *jp
	joined.items = make([]*joinItem, 0, len(jp.items)-2)
	for i, item := range jp.items {
		if i != label.index && i != filter.index {
			joined.items = append(joined.items, item)
		}
	}
	meta := *inner.meta
	meta.join = &joined
	stmt := *inner.sel
	stmt.GroupBy = []Expr{layout.yearInput, &ColumnRef{Name: label.neighbor.Name}}
	stmt.Where = andAll(residual)
	groups, used, err := e.arrowSegmentTableJoinGroups(ctx, &selectPlan{meta: &meta, sel: &stmt},
		wherePlan{residual: stmt.Where}, []*Func{layout.amount}, params,
		[]arrowJoinProjectionGroup{layout.year, {output: label.neighbor}}, nil, nil, nil)
	if !used || err != nil {
		return nil, used, err
	}
	out, err := layout.merge(e.newEnv(ctx, outer.meta.types(), params), groups, label.neighbor.Name, labels)
	if err == nil {
		e.diagnostics.setPhase("managed_arrow_derived_conditional_share")
		if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
			metrics.managedDerivedJoinPlans.Add(1)
		}
	}
	return out, true, err
}

func bindArrowJoinShare(outer, inner *selectPlan, aggs []*Func) (arrowJoinShare, bool) {
	var b arrowJoinShare
	if len(outer.meta.Columns) != len(inner.items) {
		return b, false
	}
	projected := make(map[string]Expr, len(inner.items))
	for i, col := range outer.meta.Columns {
		projected[col.Name] = inner.items[i].expr
	}
	if len(projected) != 3 {
		return b, false
	}
	year, ok := arrowFixedColumn(outer.meta, outer.sel.GroupBy[0])
	if !ok {
		return b, false
	}
	input, ok := arrowJoinYearSource(inner.meta, projected[year.Name])
	if !ok {
		return b, false
	}
	b.year, b.yearInput = arrowJoinProjectionGroup{output: year, year: true}, input
	for name := range aggregateRepresentativeNeed(outer, aggs) {
		if name != year.Name {
			return b, false
		}
	}
	var branch *Case
	for _, agg := range aggs {
		if agg.Name != "SUM" || agg.Distinct || agg.Filter != nil || agg.WithinGroup ||
			len(agg.OrderBy) != 0 || len(agg.Args) != 1 {
			return b, false
		}
		if c, ok := agg.Args[0].(*Case); ok && b.numerator == nil {
			b.numerator, branch = agg, c
		} else if b.denominator == nil {
			b.denominator = agg
		} else {
			return b, false
		}
	}
	if b.numerator == nil || b.denominator == nil || branch.Operand != nil || len(branch.Whens) != 1 ||
		!exprEqual(branch.Whens[0].Then, b.denominator.Args[0]) {
		return b, false
	}
	zero, ok := branch.Else.(*Literal)
	if !ok || zero.V.Null || !zero.V.T.Kind.isInteger() || zero.V.I != 0 {
		return b, false
	}
	label, op, pattern, ok := arrowMultiJoinTextComparison(outer.meta, branch.Whens[0].When)
	amount, amountOK := arrowFixedColumn(outer.meta, b.denominator.Args[0])
	if !ok || op != "eq" || !amountOK || label.Name == year.Name || label.Name == amount.Name || amount.Name == year.Name {
		return b, false
	}
	b.label, ok = arrowFixedColumn(inner.meta, projected[label.Name])
	if !ok || b.label.Type != label.Type || projected[amount.Name] == nil {
		return b, false
	}
	b.match = pattern
	sum := *b.denominator
	sum.Args = []Expr{projected[amount.Name]}
	b.amount = &sum
	num, nErr := inferType(b.numerator, outer.meta.types(), nil)
	den, dErr := inferType(b.denominator, outer.meta.types(), nil)
	part, pErr := inferType(b.amount, inner.meta.types(), nil)
	if nErr != nil || dErr != nil || pErr != nil || num.Kind != KindDecimal ||
		den != part || part.Kind != KindDecimal {
		return b, false
	}
	b.numType, b.denType = num, den
	return b, true
}

type arrowShareLeaf struct {
	index, other int
	view         *tableMeta
	key          columnMeta
	neighbor     columnMeta
	filter       Expr
	remove       []Expr
}

// A removable leaf must appear in exactly one same-type integer equality,
// plus the optional one-column literal filter. All its other uses would
// require passing the relation into the projected join unchanged.
func (e *executor) arrowJoinShareLeaves(ctx context.Context, meta *tableMeta, terms []Expr,
	labelCol columnMeta,
) (label, filter *arrowShareLeaf) {
	jp := meta.join
	for i, item := range jp.items {
		if !e.scalarCohortSource(ctx, item.base) || *item.base.SnapshotRows > arrowJoinShareLeafRows {
			continue
		}
		view := item.view()
		_, hasLabel := view.column(labelCol.Name)
		leaf := arrowShareLeaf{index: i, view: view}
		for _, term := range terms {
			refs, movable := jp.itemsOf(term)
			if !slices.Contains(refs, i) {
				continue
			}
			if !movable {
				leaf.key = columnMeta{}
				break
			}
			if len(refs) == 1 && leaf.filter == nil && !hasLabel {
				if _, op, _, ok := arrowMultiJoinTextComparison(view, term); ok && op == "eq" {
					leaf.filter = term
					leaf.remove = append(leaf.remove, term)
					continue
				}
			}
			b, binary := term.(*Binary)
			if len(refs) != 2 || leaf.key.Name != "" || !binary || b.Op != "=" || b.nested {
				leaf.key = columnMeta{}
				break
			}
			key, valid := arrowFixedColumn(view, b.L)
			otherExpr := b.R
			if !valid {
				key, valid = arrowFixedColumn(view, b.R)
				otherExpr = b.L
			}
			neighbor, related := arrowFixedColumn(meta, otherExpr)
			if !valid || !related || !key.Type.Kind.isInteger() || key.Type != neighbor.Type {
				leaf.key = columnMeta{}
				break
			}
			leaf.other = refs[0]
			if leaf.other == i {
				leaf.other = refs[1]
			}
			leaf.key, leaf.neighbor = key, neighbor
			leaf.remove = append(leaf.remove, term)
		}
		if leaf.key.Name != "" {
			if hasLabel && leaf.filter == nil {
				label = &leaf
			} else if filter == nil && leaf.filter != nil {
				filter = &leaf
			}
		}
	}
	return label, filter
}

func (e *executor) readArrowShareLeaf(ctx context.Context, leaf *arrowShareLeaf, label columnMeta,
	params []Value,
) (map[int64]Value, bool, error) {
	where, err := e.planWhere(ctx, leaf.filter, leaf.view, params)
	if err != nil {
		return nil, true, err
	}
	need := map[string]bool{leaf.key.Name: true}
	if label.Name != "" {
		need[label.Name] = true
	}
	_, rows, err := e.scan(ctx, scanRequest{meta: leaf.view, where: where, need: need}, params)
	if err != nil {
		return nil, true, err
	}
	keys := make(map[int64]Value, len(rows))
	for _, row := range rows {
		key, ok := row[leaf.key.Name]
		if !ok || key.Null {
			continue
		}
		if _, duplicate := keys[key.I]; duplicate {
			return nil, false, nil
		}
		value, present := row[label.Name]
		if !present {
			value = nullValue(label.Type)
		}
		keys[key.I] = value
	}
	return keys, true, nil
}

func (b arrowJoinShare) merge(env *evalEnv, partials []aggGroup, key string, labels map[int64]Value) ([]aggGroup, error) {
	type subtotal struct {
		year                   Value
		numerator, denominator *accumulator
	}
	states := make(map[string]*subtotal)
	var order []*subtotal
	for _, partial := range partials {
		if err := cancelled(env.ctx); err != nil {
			return nil, err
		}
		year := partial.rep[b.year.output.Name]
		k := rowKey([]Value{year})
		state := states[k]
		if state == nil {
			state = &subtotal{year: year, numerator: newAccumulator(b.numerator), denominator: newAccumulator(b.denominator)}
			states[k] = state
			order = append(order, state)
		}
		sum := partial.results[b.amount]
		if !sum.Null {
			state.denominator.add(sum)
		}
		id, hasKey := partial.rep[key]
		label, found := labels[id.I]
		if !hasKey || id.Null || !found {
			return nil, errorf(adbc.StatusInvalidData, "invalid Arrow conditional share key")
		}
		if label.Null || label.S != b.match {
			state.numerator.add(intValue(typeInt64, 0))
		} else if !sum.Null {
			state.numerator.add(sum)
		}
	}
	out := make([]aggGroup, 0, len(order))
	for _, state := range order {
		numerator, err := state.numerator.result(env, b.numType)
		if err != nil {
			return nil, err
		}
		denominator, err := state.denominator.result(env, b.denType)
		if err != nil {
			return nil, err
		}
		out = append(out, aggGroup{rep: map[string]Value{b.year.output.Name: state.year},
			results: map[*Func]Value{b.numerator: numerator, b.denominator: denominator}})
	}
	return out, nil
}
