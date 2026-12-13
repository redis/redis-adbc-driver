// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"math"
	"slices"

	"github.com/apache/arrow-adbc/go/adbc"
)

// Identify the optional COUNT(*) plan while it reuses the table join
// command and the ordinary fixed-point reply reader.
type arrowRetainedRangeCountKey struct{}

type arrowRangeRetainedGroups struct {
	plan                 selectPlan
	count                *Func
	item, promo          *tableMeta
	itemKey, promoKey    string
	itemGroup, weekGroup int
	fields               [6]string // item, week, quantity, promotion, sold day, ship day
	dateShift            int64
}

// Keep the complete count of retained pairs in the existing V4 reducer.
// Item descriptions and promotion multiplicity do not affect the native
// join keys, and the guarded date predicate depends only on the grouped days.
func (e *executor) bindArrowRangeRetainedGroups(ctx context.Context, plan *selectPlan, bound *arrowRangeCountBinding) *arrowRangeRetainedGroups {
	if len(bound.groupRefs) != 3 || len(bound.dateGuards) != 1 {
		return nil
	}
	r := &arrowRangeRetainedGroups{count: &Func{Name: "COUNT", Star: true}, itemGroup: -1, weekGroup: -1}
	var itemLabel string
	for i, ref := range bound.groupRefs {
		if ref.Name == bound.retainedBucket {
			r.weekGroup = i
		} else if _, fromWarehouse := bound.warehouse.view().column(ref.Name); !fromWarehouse {
			if itemLabel != "" || plan.meta.types()[ref.Name].Kind != KindString {
				return nil
			}
			itemLabel, r.itemGroup = ref.Name, i
		}
	}
	if r.itemGroup < 0 || r.weekGroup < 0 {
		return nil
	}

	var promoRef string
	for _, call := range bound.aggregates {
		if call.Star {
			continue
		}
		// bindArrowRangeCountAggregate has already proved the one-clause
		// integer indicator and its direct IS [NOT] NULL argument.
		c := call.Args[0].(*Case)
		ref := c.Whens[0].When.(*IsNull).X.(*ColumnRef)
		if promoRef != "" && promoRef != ref.Name {
			return nil
		}
		promoRef = ref.Name
	}
	if promoRef == "" {
		return nil
	}

	fact := bound.join.items[0].view()
	trimmed := &joinPlan{}
	omitted := map[string]bool{}
	for _, item := range bound.join.items {
		view := item.view()
		_, itemSource := view.column(itemLabel)
		_, promoSource := view.column(promoRef)
		if !itemSource && !promoSource {
			trimmed.items = append(trimmed.items, item)
			continue
		}
		if itemSource && promoSource || !e.scalarCohortSource(ctx, view) ||
			*view.SnapshotRows > arrowRangeMapLimit || len(item.extra)+len(item.pushed) != 0 {
			return nil
		}
		relation, inputs, ok := retainedRangeLookupEdge(item, fact)
		if !ok {
			return nil
		}
		if itemSource {
			if item.kind != "INNER" || item.nullable || inputs != bound.retainedItem {
				return nil
			}
			r.item, r.itemKey = view, relation
		} else {
			if item.kind != "LEFT" || !item.nullable || relation != promoRef {
				return nil
			}
			r.promo, r.promoKey = view, relation
			r.fields[3] = inputs
		}
		omitted[item.tag] = true
		for _, c := range view.scanColumns() {
			omitted[c.Name] = true
		}
	}
	if r.item == nil || r.promo == nil || len(trimmed.items) < 2 || len(trimmed.items) > arrowTableJoinV3MaxRelations {
		return nil
	}
	survives := func(expr Expr) bool {
		refs := map[string]bool{}
		columnRefs(expr, refs)
		for name := range refs {
			if omitted[name] {
				return false
			}
		}
		return true
	}
	var filters []Expr
	for _, item := range trimmed.items {
		if !survives(item.on) || !survives(andAll(item.pushed)) || !survives(andAll(item.extra)) {
			return nil
		}
		for _, expr := range append(slices.Clone(item.pushed), item.extra...) {
			// The table-join binder consumes original ON and WHERE. If the
			// range planner synthesized another condition, decline rather
			// than losing it or moving it across a LEFT join.
			if !slices.ContainsFunc(conjuncts(bound.where, nil), func(term Expr) bool { return exprEqual(term, expr) }) {
				return nil
			}
		}
	}
	guard := bound.dateGuards[0]
	types := plan.meta.types()
	for _, term := range conjuncts(bound.where, nil) {
		if !survives(term) {
			return nil
		}
		if cmp, ok := term.(*Binary); ok && cmp.Op == ">" && !cmp.nested {
			ship, shipOK := arrowFixedColumn(plan.meta, cmp.L)
			shift, shifted := cmp.R.(*Binary)
			if shipOK && ship.Type.Kind == KindDate && shifted {
				sold, delta, ok := snowflakeDateOperand(shift, types)
				if !ok || sold.Name != guard.col || delta != guard.delta || r.fields[4] != "" {
					return nil
				}
				r.fields[4], r.fields[5], r.dateShift = sold.Name, ship.Name, delta
				continue
			}
		}
		filters = append(filters, term)
	}
	if r.fields[4] == "" || r.fields[5] == "" {
		return nil
	}
	r.fields[0], r.fields[1], r.fields[2] = bound.retainedItem, bound.retainedBucket, bound.retainedThreshold
	selectCopy := *plan.sel
	selectCopy.GroupBy = nil
	for _, name := range r.fields {
		selectCopy.GroupBy = append(selectCopy.GroupBy, &ColumnRef{Name: name})
	}
	selectCopy.Where = andAll(filters)
	meta := *plan.meta
	meta.join = trimmed
	r.plan = selectPlan{sel: &selectCopy, meta: &meta, aggregate: true}
	return r
}

func retainedRangeLookupEdge(item *joinItem, fact *tableMeta) (string, string, bool) {
	t, ok := arrowRangeCountComparison(item.on)
	if !ok || t.op != "=" {
		return "", "", false
	}
	view := item.view()
	left, found := arrowIntegerField(view, t.left)
	if !found {
		t = t.reversed()
		left, found = arrowIntegerField(view, t.left)
	}
	right, factKey := arrowIntegerField(fact, t.right)
	if !found || !factKey || left.Type.Alias != "" || right.Type.Alias != "" ||
		left.Encoding != "" || right.Encoding != "" {
		return "", "", false
	}
	return left.Name, right.Name, true
}

func (e *executor) readRetainedPromoCounts(ctx context.Context, view *tableMeta, key string, params []Value) (map[int64]int64, bool, error) {
	out := make(map[int64]int64)
	req := scanRequest{meta: view, where: wherePlan{query: "*"}, need: map[string]bool{key: true}}
	err := e.scanPages(ctx, req, params, func(rows []map[string]Value) error {
		for _, row := range rows {
			v, ok := row[key]
			if !ok || !v.Null && !v.T.Kind.isInteger() {
				return errArrowRangeInputLimit
			}
			if !v.Null {
				out[v.I]++
			}
		}
		return nil
	})
	if errors.Is(err, errArrowRangeInputLimit) {
		return nil, false, nil
	}
	return out, true, err
}

func (e *executor) collectGroupedRangeInputs(ctx context.Context, bound *arrowRangeCountBinding, r *arrowRangeRetainedGroups,
	env *evalEnv, params []Value,
) ([]arrowRangeInput, []arrowRangeProbe, bool, error) {
	nativeCtx := context.WithValue(ctx, arrowRetainedRangeCountKey{}, true)
	groups, used, err := e.arrowSegmentTableJoin(nativeCtx, &r.plan, wherePlan{residual: r.plan.sel.Where}, []*Func{r.count}, params)
	if err != nil || !used {
		return nil, nil, used, err
	}
	if len(groups) == 0 {
		return nil, nil, true, nil
	}
	items, used, err := e.readArrowRangeLookup(ctx, r.item, r.itemKey, bound.groupRefs[r.itemGroup].Name, nil, params)
	if err != nil || !used {
		return nil, nil, used, err
	}
	promos, used, err := e.readRetainedPromoCounts(ctx, r.promo, r.promoKey, params)
	if err != nil || !used {
		return nil, nil, used, err
	}

	// An equality match on the promotion key proves the referenced value
	// non-NULL. All admitted aggregates observe only that presence.
	var increments [2][]int64
	for mode := range increments {
		value := nullValue(env.types[r.promoKey])
		if mode == 1 {
			value = intValue(value.T, 1)
		}
		env.row = map[string]Value{r.promoKey: value}
		increments[mode] = make([]int64, len(bound.aggregates))
		for i, call := range bound.aggregates {
			if call.Star {
				increments[mode][i] = 1
				continue
			}
			bit, err := env.eval(call.Args[0])
			if err != nil {
				return nil, nil, true, err
			}
			if bit.Null || !bit.T.Kind.isInteger() || bit.I < 0 || bit.I > 1 {
				return nil, nil, false, nil
			}
			increments[mode][i] = bit.I
		}
	}
	var inputs []arrowRangeInput
	distinct := make(map[arrowRangeProbe]struct{})
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow retained range group")
	for _, g := range groups {
		if err := cancelled(ctx); err != nil {
			return nil, nil, true, err
		}
		sold, ship := g.rep[r.fields[4]], g.rep[r.fields[5]]
		if sold.Null || ship.Null {
			continue
		}
		if sold.T.Kind != KindDate || ship.T.Kind != KindDate || !snowflakeDateShiftFits(sold.I, r.dateShift) ||
			sold.I < math.MinInt32 || sold.I > math.MaxInt32 || ship.I < math.MinInt32 || ship.I > math.MaxInt32 {
			return nil, nil, true, invalid
		}
		if ship.I <= sold.I+r.dateShift {
			continue
		}
		item, week, qty := g.rep[r.fields[0]], g.rep[r.fields[1]], g.rep[r.fields[2]]
		if item.Null || week.Null || qty.Null {
			continue
		}
		if !item.T.Kind.isInteger() || !week.T.Kind.isInteger() || !qty.T.Kind.isInteger() {
			return nil, nil, true, invalid
		}
		label, exists := items[item.I]
		if !exists {
			continue
		}
		count := g.results[r.count]
		if count.Null || count.T.Kind != KindInt64 || count.I <= 0 {
			return nil, nil, true, invalid
		}
		mode, copies := 0, count.I
		promo := g.rep[r.fields[3]]
		if !promo.Null {
			if !promo.T.Kind.isInteger() {
				return nil, nil, true, invalid
			}
			if matches := promos[promo.I]; matches > 0 {
				if copies > math.MaxInt64/matches {
					return nil, nil, false, nil
				}
				mode, copies = 1, copies*matches
			}
		}
		probe := arrowRangeProbe{item.I, week.I, qty.I}
		distinct[probe] = struct{}{}
		if len(distinct) > arrowRangeProbeLimit || len(inputs) >= arrowRangeInputLimit {
			return nil, nil, false, nil
		}
		keys := make([]Value, len(bound.groupRefs))
		keys[r.itemGroup], keys[r.weekGroup] = label, week
		inputs = append(inputs, arrowRangeInput{probe: probe, copies: copies, keys: keys, increments: increments[mode]})
	}
	probes := make([]arrowRangeProbe, 0, len(distinct))
	for p := range distinct {
		probes = append(probes, p)
	}
	slices.SortFunc(probes, compareArrowRangeProbes)
	return inputs, probes, true, nil
}
