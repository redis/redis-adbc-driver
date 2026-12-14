// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
)

const joinedUnionFourSumOption = "REDIS_ARROW_JOINED_UNION_FOUR_SUMS"
const joinedUnionFourSumSlots = 6
const joinedUnionFourSumWideDimensionOption = "REDIS_ARROW_JOINED_UNION_WIDE_GROUP_DIMENSION"
const joinedUnionFourSumWideDimensionRows = 16 * 1024

// A dimension row count bounds build work. Real groups still have the
// ordinary partial and final group limits, applied after date selection.
func joinedUnionFourSumGroupRows(rows *int64, allowWide bool) (wide, ok bool) {
	if rows == nil || *rows <= 0 {
		return false, false
	}
	if *rows <= arrowFixedGroupLimit {
		return false, true
	}
	if allowWide && *rows <= joinedUnionFourSumWideDimensionRows {
		return true, true
	}
	return false, false
}

func joinedUnionFourSumTarget(sel *SelectStmt) *SelectStmt {
	if sel.FromSelect == nil || sel.FromAlias == "" || sel.From != nil || sel.FromFunc != nil ||
		sel.FromLateral || len(sel.FromColumns) != 0 || len(sel.FromGroup) != 0 || len(sel.Joins) != 2 ||
		len(sel.With) != 0 || sel.Where == nil || len(sel.Items) != 5 || len(sel.GroupBy) != 1 ||
		sel.GroupingSets != nil || sel.Distinct || sel.Having != nil || sel.Qualify != nil || len(sel.Windows) != 0 {
		return nil
	}
	union := sel.FromSelect.SetOp
	if union == nil || union.Op != "UNION" || !union.All {
		return nil
	}
	for _, leaf := range []*SelectStmt{union.Left, union.Right} {
		if leaf == nil || leaf.SetOp != nil || leaf.From == nil || leaf.FromSelect != nil ||
			len(leaf.Joins) != 0 || leaf.Where != nil || len(leaf.Items) != joinedUnionFourSumSlots {
			return nil
		}
	}
	for _, join := range sel.Joins {
		if !join.Comma || join.Table == nil || join.Select != nil || join.On != nil || join.Natural ||
			len(join.Using) != 0 || len(join.Columns) != 0 || join.Func != nil || join.Lateral || len(join.Group) != 0 {
			return nil
		}
	}
	return sel.FromSelect
}

type joinedUnionFourSumLeaf struct {
	source *tableMeta
	inputs [joinedUnionFourSumSlots]Expr
}

// Only identical UNION boundary types and complementary direct-decimal/zero
// lanes may move into the native grouped plans. Evaluate each constant with
// ordinary SQL coercion before replacing it with a typed literal.
func (e *executor) joinedUnionFourSumLeaves(ctx context.Context, root *selectPlan) ([2]joinedUnionFourSumLeaf, bool) {
	var leaves [2]joinedUnionFourSumLeaf
	if root == nil || root.setop == nil || len(root.items) != joinedUnionFourSumSlots || !streamedUnionSafe(root) {
		return leaves, false
	}
	measure := root.items[2].typ
	if measure.Kind != KindDecimal || !arrowFixedComparable(measure) || measure.Precision > 18 {
		return leaves, false
	}
	for i, leaf := range []*selectPlan{root.setop.left, root.setop.right} {
		if len(leaf.items) != joinedUnionFourSumSlots || leaf.sel.From == nil || leaf.setop != nil ||
			leaf.sel.Where != nil || leaf.meta.join != nil || len(leaf.sel.With) != 0 ||
			!e.boundedJoinedUnionSources(ctx, []*joinItem{{base: leaf.meta}}, measure) {
			return leaves, false
		}
		leaves[i].source = leaf.meta
		for slot, item := range leaf.items {
			if item.typ != root.items[slot].typ || slot < 2 && !item.typ.Kind.isInteger() || slot >= 2 && item.typ != measure {
				return leaves, false
			}
			real := slot < 2 || (slot-2)/2 == i
			if real {
				col, ok := arrowFixedColumn(leaf.meta, item.expr)
				if !ok || col.Type != item.typ || col.Encoding != "" {
					return leaves, false
				}
				scale, projected := leaf.meta.SnapshotArrow.columnScale(col.field())
				if !projected || scale != col.Type.Scale {
					return leaves, false
				}
				leaves[i].inputs[slot] = &ColumnRef{Name: col.Name}
				continue
			}
			if !unionConstant(item.expr) {
				return leaves, false
			}
			value, err := e.newEnv(ctx, nil, nil).eval(item.expr)
			if err != nil {
				return leaves, false
			}
			value, err = coerceIn(value, item.typ, e.zone())
			if err != nil || value.Null || value.D == nil || value.D.Sign() != 0 {
				return leaves, false
			}
			leaves[i].inputs[slot] = &Literal{V: value}
		}
	}
	return leaves, true
}

func (e *executor) arrowJoinedUnionFourSums(ctx context.Context, plan *selectPlan, wp wherePlan,
	aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	if len(aggs) != 4 || len(params) != 0 || wp.none || wp.keys != nil || plan.meta.join == nil ||
		!arrowProfileOptimization(ctx, joinedUnionFourSumOption) {
		return nil, false, nil
	}
	branches, key, types, wide, ok := e.bindJoinedUnionFourSums(ctx, plan, wp, aggs)
	if !ok {
		return nil, false, nil
	}
	out, used, err := e.mergeNativeUnionJoinBranches(ctx, plan, aggs, params, branches, []string{key}, types)
	if err != nil || !used {
		// The ordinary guarded UNION view can still accept join demand after
		// a speculative native refusal.
		return nil, false, cancelled(ctx)
	}
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.managedJoinedUnionFourSumArms.Add(int64(len(branches)))
		if wide {
			m.managedJoinedUnionWideGroupArms.Add(int64(len(branches)))
		}
	}
	return out, true, nil
}

func (e *executor) bindJoinedUnionFourSums(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func,
) ([]segmentUnionJoinBranch, string, []ColType, bool, bool) {
	refuse := func() ([]segmentUnionJoinBranch, string, []ColType, bool, bool) {
		return nil, "", nil, false, false
	}
	jp := plan.meta.join
	if len(jp.items) != 3 || len(jp.merged) != 0 || len(jp.unseen) != 0 || plan.grouping != nil ||
		plan.windowed() || plan.distinct || plan.having != nil || len(plan.extraNeed) != 0 || len(plan.outerAggs) != 0 ||
		len(plan.sel.GroupBy) != 1 || len(plan.items) != 5 || len(plan.order) != 0 ||
		plan.sel.Limit != nil || plan.sel.Offset != nil {
		return refuse()
	}
	for _, item := range jp.items {
		if !joinedUnionPureInner(item) {
			return refuse()
		}
	}
	union := jp.items[0].base.view
	if union == nil || !union.unionDemand || !union.arrowJoinedUnionFourSums {
		return refuse()
	}
	root := union.plan
	leaves, ok := e.joinedUnionFourSumLeaves(ctx, root)
	if !ok {
		return refuse()
	}
	slots := make(map[string]int, joinedUnionFourSumSlots)
	for i, col := range jp.items[0].view().Columns {
		slots[col.Name] = i
	}
	types := make([]ColType, len(aggs))
	inputs := [4]int{}
	env := e.newEnv(ctx, plan.meta.types(), nil)
	var usedSlots [joinedUnionFourSumSlots]bool
	for i, sum := range aggs {
		name, direct := exactJoinSum(sum)
		slot, found := slots[name]
		if !direct || !found || slot < 2 || slot >= joinedUnionFourSumSlots || usedSlots[slot] ||
			plan.items[i+1].expr != sum || sum.WithinGroup || sum.Nulls != NullsUnspecified || sum.JSON != nil {
			return refuse()
		}
		typ, err := inferType(sum, env.types, nil)
		if err != nil || typ.Kind != KindDecimal || typ.Scale != root.items[slot].typ.Scale {
			return refuse()
		}
		usedSlots[slot], inputs[i], types[i] = true, slot, typ
	}
	group, ok := arrowFixedColumn(plan.meta, plan.sel.GroupBy[0])
	output, direct := arrowFixedColumn(plan.meta, plan.items[0].expr)
	owners, local := jp.itemsOf(plan.sel.GroupBy[0])
	if !ok || !direct || group != output || group.Type.Kind != KindString || group.Type.Fixed || group.Type.Collation != "" ||
		!local || len(owners) != 1 || owners[0] == 0 {
		return refuse()
	}
	dimension := jp.items[owners[0]]
	physicalGroup, projected := dimension.view().column(group.Name)
	wide, bounded := joinedUnionFourSumGroupRows(dimension.base.SnapshotRows, arrowProfileOptimization(ctx, joinedUnionFourSumWideDimensionOption))
	if !projected || !bounded || dimension.base.SnapshotArrow == nil || !dimension.base.SnapshotArrow.Strings[physicalGroup.field()] {
		return refuse()
	}
	where := arrowWherePredicate(wp)
	if !boundJoinedUnionFourSumPredicates(plan, where, slots, 3-owners[0], env) {
		return refuse()
	}
	var branches []segmentUnionJoinBranch
	for _, leaf := range leaves {
		fact, first, second := *jp.items[0], *jp.items[1], *jp.items[2]
		fact.base = leaf.source
		joined := &joinPlan{items: []*joinItem{&fact, &first, &second}}
		meta, _ := joined.finish()
		if joined.err != nil || !e.boundedJoinedUnionSources(ctx, joined.items, root.items[2].typ) {
			return refuse()
		}
		qualified := leaf.inputs
		for i, input := range qualified {
			if col, ok := input.(*ColumnRef); ok {
				qualified[i] = &ColumnRef{Name: fact.prefix + col.Name}
			}
		}
		pushed, ok := pushableCopy(where, func(ref *ColumnRef) (Expr, bool) {
			if slot, found := slots[ref.Name]; found {
				return qualified[slot], true
			}
			copy := *ref
			return &copy, true
		})
		if !ok {
			return refuse()
		}
		branch := segmentUnionJoinBranch{
			plan: &selectPlan{meta: meta, sel: &SelectStmt{GroupBy: plan.sel.GroupBy, Where: pushed}},
			keys: []segmentUnionJoinKey{{column: &ColumnRef{Name: group.Name}}},
		}
		for i, sum := range aggs {
			copy := *sum
			copy.Args = []Expr{qualified[inputs[i]]}
			branch.aggs = append(branch.aggs, &copy)
		}
		branches = append(branches, branch)
	}
	return branches, group.Name, types, wide, true
}

func boundJoinedUnionFourSumPredicates(plan *selectPlan, where Expr, slots map[string]int, dateOwner int, env *evalEnv) bool {
	jp := plan.meta.join
	var edges [3]bool
	var usedSlots [2]bool
	var lower, upper bool
	var dateField string
	for _, term := range conjuncts(where, nil) {
		if edge, ok := snowflakeEdgeOf(jp, term); ok {
			side, unionColumn := edge.b, edge.aCol
			if edge.b == 0 {
				side, unionColumn = edge.a, edge.bCol
			}
			slot, found := slots[unionColumn]
			col, fixed := arrowFixedColumn(plan.meta, &ColumnRef{Name: unionColumn})
			if side == 0 || edges[side] || !found || slot >= len(usedSlots) || usedSlots[slot] ||
				!fixed || !col.Type.Kind.isInteger() {
				return false
			}
			edges[side], usedSlots[slot] = true, true
			continue
		}
		owners, local := jp.itemsOf(term)
		ref, op, value, compare := comparison(term)
		if !local || len(owners) != 1 || owners[0] != dateOwner || !compare {
			return false
		}
		col, fixed := arrowFixedColumn(plan.meta, ref)
		var binder arrowFixedBinding
		if !fixed || col.Type != typeDate ||
			!isConstantTree(value) || !foldable(value) || !binder.filter(term, plan.meta, env) ||
			dateField != "" && dateField != col.Name {
			return false
		}
		dateField = col.Name
		switch {
		case op == ">=" && !lower:
			lower = true
		case op == "<=" && !upper:
			upper = true
		default:
			return false
		}
	}
	return edges[1] && edges[2] && lower && upper
}
