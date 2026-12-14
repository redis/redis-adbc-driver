// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import "context"

// Keep the preliminary pair cheap even if its filters get little selectivity.
const earlyJoinMaxInputRows = 32 * 1024

// earlyJoinFactPair selects small independent INNER inputs restricted by a
// predicate or materialized in memory. If both join to the same fact column,
// any output row must have a key present in both prepared dimensions.
func (e *executor) earlyJoinFactPair(ctx context.Context, shape *starShape, jp *joinPlan, order []int, sideways []snowflakeSideways) ([2]int, bool) {
	scope := snapshotOf(ctx)
	if scope == nil || scope.pin == nil || len(order) < 2 || shape.hasOuter() || len(shape.dateGuards) != 0 ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_JOIN_FACT_KEY_INTERSECTION") {
		return [2]int{}, false
	}
	dependent := make(map[int]bool, len(sideways)*2)
	for _, way := range sideways {
		dependent[way.src], dependent[way.dst] = true, true
	}
	first := map[string]int{}
	fact := jp.items[shape.fact].view()
	for _, d := range order {
		dim := &shape.dims[d]
		base := jp.items[dim.item].base
		if dependent[d] || dim.branch != nil || len(dim.factCols) != 1 || len(dim.dimCols) != 1 ||
			!dim.constrained && !base.isMem {
			continue
		}
		rows, ok := starRows(base)
		if !ok || rows > earlyJoinMaxInputRows {
			continue
		}
		key := dim.factCols[0]
		col, ok := fact.column(key)
		if !ok || !col.Type.Kind.isInteger() {
			continue
		}
		if prior, ok := first[key]; ok {
			if e.earlyJoinFactPairSafe(ctx, shape, jp) {
				return [2]int{prior, d}, true
			}
			return [2]int{}, false
		}
		first[key] = d
	}
	return [2]int{}, false
}

// The empty result may leave other inputs unread. Only reorder ordinary
// pinned inputs or rows that have already been materialized, with predicates
// safe to evaluate in any order. In particular a later branch can neither
// execute an effectful predicate nor report a row-dependent expression error.
func (e *executor) earlyJoinFactPairSafe(ctx context.Context, shape *starShape, jp *joinPlan) bool {
	types := map[string]ColType{}
	for i, item := range jp.items {
		base := item.base
		if base.isMem {
			if base.lazy != nil || base.view != nil || base.group != nil || base.join != nil {
				return false
			}
		} else if !e.publishedJoinSource(ctx, base) {
			return false
		}
		itemTypes := item.view().types()
		for _, term := range shape.filters[i] {
			if !snowflakePurePredicate(term, itemTypes) {
				return false
			}
		}
		for name, typ := range itemTypes {
			types[name] = typ
		}
	}
	if !snowflakePurePredicate(shape.residual, types) {
		return false
	}
	for _, item := range jp.items {
		for _, predicates := range [][]Expr{item.pushed, item.extra, {item.on}} {
			for _, term := range predicates {
				if !snowflakePurePredicate(term, types) {
					return false
				}
			}
		}
	}
	return true
}

// These dimensions are keyed by one exact integer. Reuse their prepared
// buckets directly and leave their rows and duplicate chains intact. NULL
// equals no fact key and already has no bucket.
func disjointJoinFactKeys(a, b *starDimRows) bool {
	if a == nil || b == nil || len(a.strs)+len(b.strs)+len(a.pairs)+len(b.pairs) != 0 {
		return false
	}
	if len(a.ints) > len(b.ints) {
		a, b = b, a
	}
	if len(a.ints) == 0 {
		return true
	}
	if len(a.ints) > earlyJoinMaxInputRows {
		return false
	}
	for key := range a.ints {
		if _, ok := b.ints[key]; ok {
			return false
		}
	}
	return true
}
