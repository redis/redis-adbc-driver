// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "math"

const projectedUnionDateFirstOption = "REDIS_ARROW_PROJECTED_UNION_DATE_FIRST"

type projectedUnionDateFirstPlanKey struct{}

// The V4 ACK can prune the leading fact projection field using the exact
// accepted keys of the first INNER build. Keep the fact and composite LEFT
// in place and prove that only the two independent INNERs can swap.
func bindProjectedUnionDateFirst(leaf *selectPlan, bound projectedUnionOperands) (columnMeta, bool) {
	join := leaf.meta.join
	fact, item, date, returns := join.items[0], join.items[1], join.items[2], join.items[3]
	if bound.source != item || len(join.merged) != 0 || fact.on != nil || fact.base.SnapshotArrow == nil {
		return columnMeta{}, false
	}
	factView := fact.view()
	keys := func(build *tableMeta, expr Expr) ([2]columnMeta, bool) {
		b, ok := expr.(*Binary)
		if !ok || b.nested || b.Op != "=" {
			return [2]columnMeta{}, false
		}
		for _, sides := range [2][2]Expr{{b.L, b.R}, {b.R, b.L}} {
			a, okA := arrowFixedColumn(factView, sides[0])
			b, okB := arrowFixedColumn(build, sides[1])
			if okA && okB && a.Type == b.Type && a.Type.Kind.isInteger() && a.Encoding == "" && b.Encoding == "" {
				return [2]columnMeta{a, b}, true
			}
		}
		return [2]columnMeta{}, false
	}
	dateView := date.view()
	itemKey, itemOK := keys(item.view(), item.on)
	dateKey, dateOK := keys(dateView, date.on)
	p := fact.base.SnapshotArrow
	if !itemOK || !dateOK || p.Filter != dateKey[0].field() || p.Filter == itemKey[0].field() {
		return columnMeta{}, false
	}
	returnView, returnTerms := returns.view(), conjuncts(returns.on, nil)
	if len(returnTerms) != 2 {
		return columnMeta{}, false
	}
	left, okLeft := keys(returnView, returnTerms[0])
	right, okRight := keys(returnView, returnTerms[1])
	if !okLeft || !okRight || left[0].Name == right[0].Name || left[1].Name == right[1].Name {
		return columnMeta{}, false
	}

	// Restrict eligibility to an already-pushed, narrow, exact integer
	// condition on the new first dimension. The ACK remains the sole
	// authority for which fact pages can be omitted.
	var dateTerms []Expr
	types := leaf.meta.types()
	for _, term := range conjuncts(leaf.sel.Where, nil) {
		if term == bound.filter {
			continue
		}
		refs, movable := join.itemsOf(term)
		if !movable || !starPurePredicate(term, types) || len(refs) != 1 || refs[0] != 0 && refs[0] != 2 {
			return columnMeta{}, false
		}
		if refs[0] != 2 {
			continue
		}
		// The existing lowering evaluates only literal operands under
		// this shape. Do not spend statement evaluation state in the proof.
		if lo, hi, ok := arrowContiguousIntegerBounds(leaf.meta, term, &evalEnv{}); ok {
			dateTerms = append(dateTerms, lo, hi)
		} else {
			dateTerms = append(dateTerms, term)
		}
		if len(dateTerms) > 2 {
			return columnMeta{}, false
		}
	}
	var dateField string
	lo, hi := int64(math.MinInt64), int64(math.MaxInt64)
	for _, term := range dateTerms {
		ref, op, other, ok := comparison(term)
		if !ok {
			return columnMeta{}, false
		}
		col, present := arrowFixedColumn(dateView, ref)
		lit, literal := other.(*Literal)
		if !present || !col.Type.Kind.isInteger() || !literal || lit.V.Null || !lit.V.T.Kind.isInteger() ||
			dateField != "" && dateField != col.Name {
			return columnMeta{}, false
		}
		dateField = col.Name
		switch op {
		case "=":
			lo, hi = max(lo, lit.V.I), min(hi, lit.V.I)
		case ">=":
			lo = max(lo, lit.V.I)
		case "<=":
			hi = min(hi, lit.V.I)
		default:
			return columnMeta{}, false
		}
	}
	if dateField == "" || hi < lo || uint64(hi)-uint64(lo) > 3 {
		return columnMeta{}, false
	}
	return itemKey[1], true
}

// A matched non-NULL key may contribute at most one row to the old first
// INNER. This preserves the original fact/item/date/returns row order
// when date has duplicates as well as when it is unique.
func rememberProjectedUnionUniqueKey(seen map[int64]struct{}, v Value, typ ColType) bool {
	if v.Null {
		return true
	}
	if v.T != typ {
		return false
	}
	if _, duplicate := seen[v.I]; duplicate {
		return false
	}
	seen[v.I] = struct{}{}
	return true
}
