// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/big"
	"strings"
)

type arrowOuterFactSums struct {
	plan        *selectPlan
	where       wherePlan
	native      [4]*Func
	returnsType ColType
	profitType  ColType
}

func (e *executor) arrowOuterFactFixedSums(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	if !arrowProfileOptimization(ctx, "REDIS_ARROW_OUTER_FACT_FIXED_SUMS") ||
		wp.none || wp.keys != nil || len(params) != 0 || e.outer != nil || !e.managedSegmentStarAvailable(ctx) {
		return nil, false, nil
	}
	bound, ok := bindArrowOuterFactSums(plan, aggs)
	if !ok {
		return nil, false, nil
	}
	groups, used, err := e.arrowSegmentTableJoin(ctx, bound.plan, bound.where, bound.native[:], params)
	if err != nil || !used {
		return nil, used, err
	}
	for i := range groups {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, true, err
		}
		if !bound.finish(groups[i], aggs[1], aggs[2]) {
			return nil, false, nil
		}
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.managedOuterFactFixedSums.Add(1)
	}
	return groups, true, nil
}

func bindArrowOuterFactSums(plan *selectPlan, aggs []*Func) (arrowOuterFactSums, bool) {
	var bound arrowOuterFactSums
	if plan.meta == nil || plan.meta.join == nil || len(plan.meta.join.items) != 6 ||
		len(plan.sel.GroupBy) != 1 || len(plan.items) != 4 || len(aggs) != 3 ||
		plan.grouping != nil || plan.distinct || plan.windowed() || plan.having != nil ||
		plan.qualify != nil || len(plan.order) != 0 || len(plan.outerAggs) != 0 {
		return bound, false
	}
	jp := plan.meta.join
	if len(jp.merged) != 0 || len(jp.unseen) != 0 {
		return bound, false
	}
	for _, it := range jp.items {
		if it.base == nil || it.lateral != nil || it.natural || it.isolated ||
			len(it.using) != 0 || len(it.scopeRels) != 0 {
			return bound, false
		}
	}
	for i, call := range aggs {
		if plan.items[i+1].expr != call || call.Name != "SUM" || call.Star || call.Distinct ||
			len(call.Args) != 1 || call.Filter != nil || len(call.OrderBy) != 0 || call.WithinGroup ||
			call.Nulls != NullsUnspecified || call.JSON != nil {
			return bound, false
		}
	}
	group, ok := arrowFixedColumn(plan.meta, plan.sel.GroupBy[0])
	out, outputOK := arrowFixedColumn(plan.meta, plan.items[0].expr)
	if !ok || !outputOK || group != out || group.Type.Kind != KindString ||
		group.Type.Fixed || group.Type.Collation != "" {
		return bound, false
	}

	fact, returns := jp.items[0], jp.items[1]
	sales, salesOK := arrowFixedColumn(plan.meta, aggs[0].Args[0])
	returnAmount, amountOK := arrowOuterFactZeroDefault(plan.meta, aggs[1].Args[0], returns.prefix)
	profitExpr, profitOK := aggs[2].Args[0].(*Binary)
	if !salesOK || !strings.HasPrefix(sales.Name, fact.prefix) || sales.Type.Kind != KindDecimal ||
		!arrowFixedComparable(sales.Type) || !amountOK || !profitOK || profitExpr.Op != "-" || profitExpr.nested {
		return bound, false
	}
	profit, profitOK := arrowFixedColumn(plan.meta, profitExpr.L)
	loss, lossOK := arrowOuterFactZeroDefault(plan.meta, profitExpr.R, returns.prefix)
	if !profitOK || !strings.HasPrefix(profit.Name, fact.prefix) || profit.Type.Kind != KindDecimal ||
		!arrowFixedComparable(profit.Type) || !lossOK || profit.Type.Scale != loss.Type.Scale {
		return bound, false
	}
	types := plan.meta.types()
	returnsType, returnsErr := inferType(aggs[1], types, nil)
	profitType, profitErr := inferType(aggs[2], types, nil)
	if returnsErr != nil || profitErr != nil || returnsType.Kind != KindDecimal || profitType.Kind != KindDecimal ||
		returnsType.Precision == 0 || profitType.Precision == 0 ||
		returnsType.Scale != returnAmount.Type.Scale || profitType.Scale != profit.Type.Scale {
		return bound, false
	}

	lower, filters, ok := lowerArrowOuterFactJoin(plan, group)
	if !ok {
		return bound, false
	}
	rawLoss := &ColumnRef{Name: loss.Name}
	indicator := &Case{
		Whens: []WhenClause{{When: &IsNull{X: rawLoss}, Then: &Literal{V: intValue(typeInt64, 1)}}},
		Else:  &Literal{V: intValue(typeInt64, 0)},
	}
	bound = arrowOuterFactSums{
		plan: lower, where: wherePlan{residual: filters}, returnsType: returnsType, profitType: profitType,
		native: [4]*Func{
			aggs[0],
			{Name: "SUM", Args: []Expr{&ColumnRef{Name: returnAmount.Name}}},
			{Name: "SUM", Args: []Expr{&Binary{Op: "-", L: profitExpr.L, R: rawLoss}}},
			{Name: "SUM", Args: []Expr{&Binary{Op: "*", L: profitExpr.L, R: indicator}}},
		},
	}
	return bound, true
}

func arrowOuterFactZeroDefault(meta *tableMeta, expr Expr, source string) (columnMeta, bool) {
	call, ok := expr.(*Func)
	if !ok || call.Name != "COALESCE" || len(call.Args) != 2 || call.Star || call.Distinct ||
		call.Filter != nil || len(call.OrderBy) != 0 || call.WithinGroup || call.Nulls != NullsUnspecified {
		return columnMeta{}, false
	}
	col, ok := arrowFixedColumn(meta, call.Args[0])
	zero, literal := call.Args[1].(*Literal)
	if !ok || !strings.HasPrefix(col.Name, source) || col.Type.Kind != KindDecimal ||
		!arrowFixedComparable(col.Type) || !literal || zero.Unknown || zero.V.Null ||
		!zero.V.T.Kind.isInteger() || zero.V.I != 0 {
		return columnMeta{}, false
	}
	return col, true
}

// Move only dimensions whose strict equality reads the fact and their own
// columns. Each has the same matching rows before and after null-extension
// on the returns relation, including duplicate chains.
func lowerArrowOuterFactJoin(plan *selectPlan, group columnMeta) (*selectPlan, Expr, bool) {
	jp := plan.meta.join
	items := jp.items
	outer := items[1]
	if outer.kind != "LEFT" || outer.comma || !outer.nullable {
		return nil, nil, false
	}
	leftKeys := conjuncts(outer.on, nil)
	if len(leftKeys) != 2 {
		return nil, nil, false
	}
	first, firstOK := arrowOuterFactEquality(plan.meta, leftKeys[0], items[0], outer)
	second, secondOK := arrowOuterFactEquality(plan.meta, leftKeys[1], items[0], outer)
	if !firstOK || !secondOK || first[0] == second[0] || first[1] == second[1] {
		return nil, nil, false
	}

	var keys [6]Expr
	var filters []Expr
	var date, price, text int
	var dateField string
	var lower, upper bool
	for _, term := range conjuncts(plan.sel.Where, nil) {
		refs, movable := jp.itemsOf(term)
		if !movable {
			return nil, nil, false
		}
		if len(refs) == 2 && refs[0] == 0 && refs[1] >= 2 {
			relation := refs[1]
			if _, ok := arrowOuterFactEquality(plan.meta, term, items[0], items[relation]); !ok || keys[relation] != nil {
				return nil, nil, false
			}
			keys[relation] = term
			continue
		}
		if len(refs) != 1 || refs[0] < 2 {
			return nil, nil, false
		}
		ref, op, constant, ok := comparison(term)
		if !ok || !isConstantTree(constant) {
			return nil, nil, false
		}
		col, found := arrowFixedColumn(plan.meta, ref)
		if !found {
			return nil, nil, false
		}
		relation := refs[0]
		switch {
		case col.Type.Kind == KindDate && (op == ">=" && !lower || op == "<=" && !upper):
			if date != 0 && (date != relation || dateField != col.Name) {
				return nil, nil, false
			}
			date, dateField = relation, col.Name
			lower, upper = lower || op == ">=", upper || op == "<="
		case col.Type.Kind == KindDecimal && arrowFixedComparable(col.Type) && op == ">" && price == 0:
			price = relation
		case col.Type.Kind == KindString && op == "=" && text == 0:
			if _, _, _, ok := arrowMultiJoinTextComparison(plan.meta, term); !ok {
				return nil, nil, false
			}
			text = relation
		default:
			return nil, nil, false
		}
		filters = append(filters, term)
	}
	if !lower || !upper || price == 0 || text == 0 || date == price || date == text || price == text {
		return nil, nil, false
	}

	for _, relation := range [...]int{0, 1, date, price, text} {
		if strings.HasPrefix(group.Name, items[relation].prefix) {
			return nil, nil, false
		}
	}

	// Leave room for the date slot up front so the returned bounds can
	// reject fact pages using the sold-date key before running the LEFT.
	ordered := make([]*joinItem, 2, len(items))
	ordered[0] = items[0]
	for relation := 2; relation < len(items); relation++ {
		item := *items[relation]
		if !item.comma || item.on != nil || item.nullable || keys[relation] == nil ||
			item.kind != "" && item.kind != "INNER" && item.kind != "CROSS" {
			return nil, nil, false
		}
		item.kind, item.on, item.comma = "INNER", keys[relation], false
		if relation == date {
			ordered[1] = &item
		} else {
			ordered = append(ordered, &item)
		}
	}
	ordered = append(ordered, outer)
	meta, joined := *plan.meta, *jp
	joined.items, meta.join = ordered, &joined
	return &selectPlan{meta: &meta, sel: &SelectStmt{GroupBy: plan.sel.GroupBy}}, andAll(filters), true
}

func arrowOuterFactEquality(meta *tableMeta, expr Expr, fact, dimension *joinItem) ([2]string, bool) {
	var keys [2]string
	b, ok := expr.(*Binary)
	if !ok || b.Op != "=" || b.nested {
		return keys, false
	}
	left, leftOK := arrowFixedColumn(meta, b.L)
	right, rightOK := arrowFixedColumn(meta, b.R)
	if !leftOK || !rightOK || !left.Type.Kind.isInteger() || left.Type != right.Type {
		return keys, false
	}
	if strings.HasPrefix(right.Name, fact.prefix) {
		left, right = right, left
	}
	if !strings.HasPrefix(left.Name, fact.prefix) || !strings.HasPrefix(right.Name, dimension.prefix) {
		return keys, false
	}
	return [2]string{left.Name, right.Name}, true
}

// The masked SUM is NULL exactly when every fact profit in the group is
// NULL. Otherwise it adds profits for unmatched rows or NULL losses; the
// difference SUM supplies profits for rows with a non-NULL loss.
func (b arrowOuterFactSums) finish(group aggGroup, returns, profit *Func) bool {
	rawReturns, hasReturns := group.results[b.native[1]]
	diff, hasDiff := group.results[b.native[2]]
	masked, hasMasked := group.results[b.native[3]]
	if !hasReturns || !hasDiff || !hasMasked || masked.Null && !diff.Null {
		return false
	}
	coefficient := func(value Value, typ ColType) (*big.Int, bool) {
		if value.T.Kind != KindDecimal || value.T.Scale != typ.Scale {
			return nil, false
		}
		if value.Null {
			return new(big.Int), true
		}
		return value.D, value.D != nil
	}
	r, rOK := coefficient(rawReturns, b.returnsType)
	a, aOK := coefficient(diff, b.profitType)
	z, zOK := coefficient(masked, b.profitType)
	if !rOK || !aOK || !zOK {
		return false
	}
	delete(group.results, b.native[1])
	delete(group.results, b.native[2])
	delete(group.results, b.native[3])
	group.results[returns] = decimalValue(r, b.returnsType.Precision, b.returnsType.Scale)
	group.results[profit] = nullValue(b.profitType)
	if !masked.Null {
		group.results[profit] = decimalValue(new(big.Int).Add(a, z), b.profitType.Precision, b.profitType.Scale)
	}
	return true
}
