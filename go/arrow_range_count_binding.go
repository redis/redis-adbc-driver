// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
	"strings"
)

// A range-count branch is an integer-keyed inner branch that can be
// replaced by exact counts keyed by the warehouse key. Date and warehouse
// key uniqueness still needs a statement-local proof from the exact rows.
type arrowRangeCountBinding struct {
	leftPair                                                              *arrowLeftPairCount
	inventory, date, warehouse                                            *joinItem
	inventoryItem, inventoryBucket, inventoryQuantity, inventoryWarehouse string
	retainedItem, retainedThreshold, retainedBucket                       string
	dateKey, dateBucket, warehouseKey                                     string
	groupRefs                                                             []*ColumnRef
	aggregates                                                            []*Func
	join                                                                  *joinPlan
	where                                                                 Expr
	dateGuards                                                            []snowflakeDateGuard // indexes refer to the original join
}

type arrowRangeCountTerm struct {
	left, op, right string
}

func arrowRangeCountComparison(expr Expr) (arrowRangeCountTerm, bool) {
	b, ok := expr.(*Binary)
	if !ok || b.nested {
		return arrowRangeCountTerm{}, false
	}
	left, lok := arrowComputeColumn(b.L)
	right, rok := arrowComputeColumn(b.R)
	if !lok || !rok {
		return arrowRangeCountTerm{}, false
	}
	return arrowRangeCountTerm{left.Name, b.Op, right.Name}, true
}

func (t arrowRangeCountTerm) reversed() arrowRangeCountTerm {
	return arrowRangeCountTerm{t.right, flipOp[t.op], t.left}
}

func (t arrowRangeCountTerm) matches(other arrowRangeCountTerm) bool {
	return t == other || t == other.reversed()
}

func (e *executor) bindArrowRangeCount(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func) (*arrowRangeCountBinding, bool) {
	if wp.none || wp.keys != nil || plan.meta.join == nil || plan.having != nil || plan.windowed() || plan.distinct || plan.grouping != nil ||
		len(plan.extraNeed) != 0 || len(plan.outerAggs) != 0 || len(aggs) == 0 || len(plan.sel.GroupBy) == 0 {
		return nil, false
	}
	jp := plan.meta.join
	if len(jp.unseen) != 0 || len(jp.merged) != 0 || jp.err != nil {
		return nil, false
	}
	types := plan.meta.types()
	need := map[string]bool{}
	for _, item := range plan.items {
		columnRefs(item.expr, need)
	}
	for _, item := range plan.order {
		columnRefs(item.expr, need)
	}
	for _, expr := range plan.sel.GroupBy {
		columnRefs(expr, need)
	}
	where := arrowWherePredicate(wp)
	shape, ok := e.planSnowflakeShape(ctx, jp, need, where)
	if !ok || shape.fact != 0 {
		return nil, false
	}
	owners := map[string]int{}
	for i, item := range jp.items {
		if item.comma || item.kind != "" && item.kind != "INNER" && item.kind != "LEFT" {
			return nil, false
		}
		for _, col := range item.view().scanColumns() {
			if _, duplicate := owners[col.Name]; duplicate {
				return nil, false
			}
			owners[col.Name] = i
		}
	}
	var result *arrowRangeCountBinding
	for i := range shape.dims {
		b, ok := bindArrowRangeCountBranch(plan, jp, shape, i, where, aggs, types, owners)
		if !ok {
			continue
		}
		if result != nil {
			return nil, false
		}
		result = b
	}
	return result, result != nil
}

func bindArrowRangeCountBranch(plan *selectPlan, jp *joinPlan, shape *starShape, index int, where Expr, aggs []*Func,
	types map[string]ColType, owners map[string]int,
) (*arrowRangeCountBinding, bool) {
	dim := &shape.dims[index]
	if dim.outer || dim.branch == nil || len(dim.branchItems) != 3 || len(dim.dimCols) != 1 || len(dim.factCols) != 1 {
		return nil, false
	}
	removed := func(item int) bool { return slices.Contains(dim.branchItems, item) }
	removedColumn := func(name string) bool {
		i, ok := owners[name]
		return ok && removed(i)
	}
	for _, i := range dim.branchItems {
		if jp.items[i].kind != "INNER" || jp.items[i].nullable || !arrowRangeCountSyntheticFilters(shape.filters[i]) || !managedRowIDTable(jp.items[i].base) {
			return nil, false
		}
	}
	b := &arrowRangeCountBinding{inventory: jp.items[dim.item], inventoryItem: dim.dimCols[0], retainedItem: dim.factCols[0]}
	dateIndex, warehouseIndex := -1, -1
	for _, edge := range shape.crossKeys {
		if edge.a != index && edge.b != index {
			continue
		}
		from, to, fromCol, toCol := edge.aItem, edge.bItem, edge.aCol, edge.bCol
		if edge.b == index {
			from, to, fromCol, toCol = to, from, toCol, fromCol
		}
		if dateIndex >= 0 || from == dim.item || !removed(from) || removed(to) || jp.items[to].nullable {
			return nil, false
		}
		dateIndex, b.dateBucket, b.retainedBucket = from, fromCol, toCol
	}
	if dateIndex < 0 {
		return nil, false
	}
	for _, item := range dim.branchItems {
		if item != dim.item && item != dateIndex {
			warehouseIndex = item
		}
	}
	if warehouseIndex < 0 {
		return nil, false
	}
	b.date, b.warehouse = jp.items[dateIndex], jp.items[warehouseIndex]

	// The copied branch contains its tree edges and any internal residuals.
	// Require exactly the two dimension lookups and no other branch work.
	for _, item := range dim.branch.items {
		if !arrowRangeCountSyntheticFilters(item.pushed) || item.on != nil || item.nullable {
			return nil, false
		}
		for _, expr := range item.extra {
			term, ok := arrowRangeCountComparison(expr)
			if !ok || term.op != "=" {
				return nil, false
			}
			if owners[term.right] == dim.item {
				term = term.reversed()
			}
			if owners[term.left] != dim.item {
				return nil, false
			}
			switch owners[term.right] {
			case dateIndex:
				if b.dateKey != "" {
					return nil, false
				}
				b.inventoryBucket, b.dateKey = term.left, term.right
			case warehouseIndex:
				if b.warehouseKey != "" {
					return nil, false
				}
				b.inventoryWarehouse, b.warehouseKey = term.left, term.right
			default:
				return nil, false
			}
		}
	}
	for _, expr := range conjuncts(shape.residual, nil) {
		term, ok := arrowRangeCountComparison(expr)
		if !ok {
			continue
		}
		if term.op == ">" {
			term = term.reversed()
		}
		if term.op != "<" || owners[term.left] != dim.item || owners[term.right] != shape.fact {
			continue
		}
		if b.inventoryQuantity != "" {
			return nil, false
		}
		b.inventoryQuantity, b.retainedThreshold = term.left, term.right
	}
	for _, name := range []string{b.inventoryItem, b.inventoryBucket, b.inventoryQuantity, b.inventoryWarehouse,
		b.retainedItem, b.retainedThreshold, b.retainedBucket, b.dateKey, b.dateBucket, b.warehouseKey} {
		i, ok := owners[name]
		if !ok {
			return nil, false
		}
		col, ok := arrowIntegerField(jp.items[i].view(), name)
		if !ok || col.Type.Alias != "" || col.Encoding != "" {
			return nil, false
		}
	}
	terms := []arrowRangeCountTerm{
		{b.inventoryItem, "=", b.retainedItem},
		{b.inventoryBucket, "=", b.dateKey},
		{b.inventoryWarehouse, "=", b.warehouseKey},
		{b.dateBucket, "=", b.retainedBucket},
		{b.inventoryQuantity, "<", b.retainedThreshold},
	}
	mappedSeen := make([]bool, len(terms))
	prune := func(expr Expr, allowBranch, allowDate bool) ([]Expr, bool) {
		var keep []Expr
		for _, x := range conjuncts(expr, nil) {
			if x == nil {
				continue
			}
			refs := map[string]bool{}
			columnRefs(x, refs)
			touchesBranch := false
			for name := range refs {
				touchesBranch = touchesBranch || removedColumn(name)
			}
			if touchesBranch {
				term, ok := arrowRangeCountComparison(x)
				match := slices.IndexFunc(terms, term.matches)
				if !allowBranch || !ok || match < 0 {
					return nil, false
				}
				mappedSeen[match] = true
				continue
			}
			if allowDate {
				if !snowflakeGuardedPredicate(x, types, func(string, int64) {}) {
					return nil, false
				}
			} else if !snowflakePurePredicate(x, types) {
				return nil, false
			}
			keep = append(keep, x)
		}
		return keep, true
	}
	remaining, ok := prune(where, true, true)
	if !ok {
		return nil, false
	}
	b.where = andAll(remaining)
	b.join = &joinPlan{}
	for i, item := range jp.items {
		on, onOK := prune(item.on, item.kind != "LEFT", true)
		extra, extraOK := prune(andAll(item.extra), true, true)
		pushed, pushOK := prune(andAll(item.pushed), false, false)
		if !onOK || !extraOK || !pushOK {
			return nil, false
		}
		if removed(i) {
			// A retained-only predicate attached to a removed INNER join
			// is still a join condition and must be applied by the pruned join.
			b.where = andAll(append([]Expr{b.where}, append(on, extra...)...))
			continue
		}
		copy := *item
		copy.on, copy.extra, copy.pushed = andAll(on), extra, pushed
		b.join.items = append(b.join.items, &copy)
	}
	if slices.Contains(mappedSeen, false) {
		return nil, false
	}
	for _, guard := range shape.dateGuards {
		if removed(guard.item) {
			return nil, false
		}
		b.dateGuards = append(b.dateGuards, guard)
	}

	warehouseGroup := ""
	for _, expr := range plan.sel.GroupBy {
		ref, ok := arrowComputeColumn(expr)
		if !ok || !arrowRangeCountGroupType(types[ref.Name]) {
			return nil, false
		}
		// Execution identifies the warehouse slot by its qualified prefix.
		// A quoted, dotted alias may share that text without owning it.
		if strings.HasPrefix(ref.Name, b.warehouse.prefix) != (owners[ref.Name] == warehouseIndex) {
			return nil, false
		}
		if removedColumn(ref.Name) {
			if owners[ref.Name] != warehouseIndex || warehouseGroup != "" {
				return nil, false
			}
			warehouseGroup = ref.Name
		}
		b.groupRefs = append(b.groupRefs, ref)
	}
	if warehouseGroup == "" || !arrowRangeCountOrderSafe(plan, b.groupRefs) {
		return nil, false
	}
	for name := range aggregateRepresentativeNeed(plan, aggs) {
		if !slices.ContainsFunc(b.groupRefs, func(ref *ColumnRef) bool { return ref.Name == name }) {
			return nil, false
		}
	}
	for _, f := range aggs {
		if !arrowRangeCountAggregate(f, removedColumn) {
			return nil, false
		}
	}
	b.aggregates = aggs
	projectionSafe := func(expr Expr) bool {
		safe := true
		walkExpr(expr, func(x Expr) {
			switch v := x.(type) {
			case *Subquery:
				safe = false
			case *ColumnRef:
				if v.Outer != 0 || v.whole != nil || removedColumn(v.Name) && v.Name != warehouseGroup {
					safe = false
				}
			}
		})
		return safe
	}
	for _, item := range plan.items {
		if !projectionSafe(item.expr) {
			return nil, false
		}
	}
	for _, item := range plan.order {
		if !projectionSafe(item.expr) {
			return nil, false
		}
	}
	return b, true
}

// Planner-generated range demands already follow from the exact join.
// The independent audit of the original join still rejects user filters
// on the removed inputs.
func arrowRangeCountSyntheticFilters(filters []Expr) bool {
	return !slices.ContainsFunc(filters, func(expr Expr) bool {
		b, ok := expr.(*Binary)
		return !ok || !b.starRangeDemand
	})
}

// Multiplicity reduction may encounter groups in a different order. Only
// physical representations with one exact value per grouping equivalence
// can be used as the representative independently of that order.
func arrowRangeCountGroupType(typ ColType) bool {
	return typ.Alias == "" && (typ.Kind.isInteger() || typ.Kind == KindBool || typ.Kind == KindDate ||
		typ.Kind == KindString && !typ.Fixed && typ.Collation == "")
}

func arrowRangeCountOrderSafe(plan *selectPlan, groups []*ColumnRef) bool {
	sel := plan.sel
	if sel.Limit == nil && sel.Offset == nil && sel.LimitExpr == nil && sel.OffsetExpr == nil {
		return true
	}
	for _, group := range groups {
		if !slices.ContainsFunc(plan.order, func(order planOrder) bool {
			ref, ok := arrowComputeColumn(order.expr)
			return ok && ref.Name == group.Name
		}) {
			return false
		}
	}
	return true
}

func arrowRangeCountAggregate(f *Func, removedColumn func(string) bool) bool {
	if f.Distinct || f.Filter != nil || len(f.OrderBy) != 0 || f.WithinGroup || f.Nulls != NullsUnspecified {
		return false
	}
	if f.Name == "COUNT" {
		return f.Star && len(f.Args) == 0
	}
	if f.Name != "SUM" || f.Star || len(f.Args) != 1 {
		return false
	}
	c, ok := f.Args[0].(*Case)
	if !ok || c.Operand != nil || len(c.Whens) != 1 {
		return false
	}
	n, ok := c.Whens[0].When.(*IsNull)
	if !ok || n.field {
		return false
	}
	ref, ok := arrowComputeColumn(n.X)
	if !ok || removedColumn(ref.Name) {
		return false
	}
	bit := func(expr Expr) bool {
		l, ok := expr.(*Literal)
		return ok && !l.Unknown && !l.V.Null && l.V.T.Kind.isInteger() && (l.V.I == 0 || l.V.I == 1)
	}
	return bit(c.Whens[0].Then) && bit(c.Else)
}
