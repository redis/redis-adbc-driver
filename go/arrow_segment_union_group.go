// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strings"
	"time"
)

type segmentUnionGroupLeaf struct {
	plan *selectPlan
	key  *ColumnRef
	sum  *Func
}

type segmentUnionGroupShape struct {
	leaves    []segmentUnionGroupLeaf
	dimension *tableMeta
	dimKey    *ColumnRef
	group     *ColumnRef
	tests     []Expr
	types     []ColType
}

type segmentUnionWeek struct {
	key  Value
	sums []*accumulator
}

func unionGroupColumn(x Expr) (*ColumnRef, bool) {
	col, ok := x.(*ColumnRef)
	return col, ok && col.Outer == 0 && col.item == "" && col.whole == nil && col.outerAgg == nil
}

// An inner equality to a dimension can consume SUM states grouped by the
// fact join key. Every match for that key sees the same dimension predicates.
// Duplicate dimension matches still contribute separately; NULL keys never join.
func (e *executor) segmentUnionGroupShape(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func) (segmentUnionGroupShape, bool) {
	var shape segmentUnionGroupShape
	jp := plan.meta.join
	if jp == nil || len(jp.items) != 2 || len(jp.merged) != 0 ||
		plan.grouping != nil || len(plan.sel.GroupBy) != 1 || len(plan.extraNeed) != 0 || len(plan.outerAggs) != 0 ||
		len(aggs) == 0 || len(aggs) > 16 || wp.none || wp.keys != nil {
		return shape, false
	}

	fact, dim := jp.items[0], jp.items[1]
	if fact.base.view == nil {
		fact, dim = dim, fact
	}
	view := fact.base.view
	if view == nil || !view.unionDemand || !e.deferredUnionSafe(ctx, view.plan) ||
		!e.scalarCohortSource(ctx, dim.base) || *dim.base.SnapshotRows > 100000 {
		return shape, false
	}
	shape.dimension = dim.view()
	factView := fact.view()
	for _, item := range jp.items {
		if item.kind != "" && item.kind != "INNER" && item.kind != "CROSS" ||
			item.nullable || item.lateral != nil || item.natural || len(item.using) != 0 ||
			item.isolated || item.usingOn != nil || len(item.pushed) != 0 {
			return shape, false
		}
	}

	// WHERE equijoins also appear in the second item's extra conditions.
	// Accept just the one bound predicate regardless of how the SQL wrote it.
	conditions := map[Expr]bool{}
	for _, expr := range []Expr{plan.sel.Where, wp.residual, jp.items[1].on} {
		if expr != nil {
			for _, term := range conjuncts(expr, nil) {
				conditions[term] = true
			}
		}
	}
	for _, item := range jp.items {
		for _, extra := range item.extra {
			conditions[extra] = true
		}
	}
	if len(conditions) != 1 {
		return shape, false
	}
	var factKey string
	for condition := range conditions {
		eq, ok := condition.(*Binary)
		if !ok || eq.Op != "=" {
			return shape, false
		}
		left, lok := unionGroupColumn(eq.L)
		right, rok := unionGroupColumn(eq.R)
		if !lok || !rok {
			return shape, false
		}
		if _, inDimension := shape.dimension.column(left.Name); inDimension {
			left, right = right, left
		}
		d, dok := shape.dimension.column(right.Name)
		f, fok := factView.column(left.Name)
		key, qualified := strings.CutPrefix(left.Name, fact.prefix)
		if !dok || !fok || !qualified || !d.Type.Kind.isInteger() || f.Type != d.Type {
			return shape, false
		}
		shape.dimKey = right
		factKey = key
	}
	group, ok := unionGroupColumn(plan.sel.GroupBy[0])
	if !ok {
		return shape, false
	}
	g, ok := shape.dimension.column(group.Name)
	if !ok || !g.Type.Kind.isInteger() {
		return shape, false
	}
	shape.group = group
	repNeed := aggregateRepresentativeNeed(plan, aggs)
	delete(repNeed, group.Name)
	if len(repNeed) != 0 {
		return shape, false
	}
	types := plan.meta.types()
	measure := ""
	for _, fn := range aggs {
		if fn.Name != "SUM" || fn.Star || fn.Distinct || fn.Filter != nil || fn.WithinGroup ||
			len(fn.Args) != 1 || len(fn.OrderBy) != 0 || fn.Nulls != NullsUnspecified || fn.JSON != nil {
			return shape, false
		}
		input := fn.Args[0]
		var test Expr
		if c, ok := input.(*Case); ok {
			if c.Operand != nil || len(c.Whens) != 1 {
				return shape, false
			}
			if c.Else != nil {
				v, ok := c.Else.(*Literal)
				if !ok || !v.V.Null {
					return shape, false
				}
			}
			test, input = c.Whens[0].When, c.Whens[0].Then
			if !unionGroupDimensionPredicate(test, shape.dimension) {
				return shape, false
			}
		}
		col, ok := unionGroupColumn(input)
		if !ok {
			return shape, false
		}
		c, ok := factView.column(col.Name)
		name, qualified := strings.CutPrefix(col.Name, fact.prefix)
		if !ok || !qualified || c.Type.Kind != KindDecimal || !arrowFixedComparable(c.Type) || measure != "" && measure != name {
			return shape, false
		}
		t, err := inferType(fn, types, nil)
		if err != nil || t.Kind != KindDecimal || t.Scale != c.Type.Scale {
			return shape, false
		}
		measure = name
		shape.tests = append(shape.tests, test)
		shape.types = append(shape.types, t)
	}
	if !e.segmentUnionGroupLeaves(ctx, view, factKey, measure, &shape.leaves) {
		return shape, false
	}
	return shape, len(shape.leaves) >= 2
}

func unionGroupDimensionPredicate(expr Expr, meta *tableMeta) bool {
	if !starPurePredicate(expr, meta.types()) {
		return false
	}
	valid := true
	walkExpr(expr, func(x Expr) {
		if _, ok := x.(*ColumnRef); ok {
			col, local := unionGroupColumn(x)
			if !local {
				valid = false
				return
			}
			_, found := meta.column(col.Name)
			valid = valid && found
		}
	})
	return valid
}

func (e *executor) segmentUnionGroupLeaves(ctx context.Context, view *lazyView, key, measure string, out *[]segmentUnionGroupLeaf) bool {
	keySlot, measureSlot := -1, -1
	for i, name := range view.names {
		if name == key {
			keySlot = i
		}
		if name == measure {
			measureSlot = i
		}
	}
	if keySlot < 0 || measureSlot < 0 {
		return false
	}
	return e.segmentUnionGroupBranches(ctx, view.plan, keySlot, measureSlot, out)
}

func (e *executor) segmentUnionGroupBranches(ctx context.Context, plan *selectPlan, key, measure int, out *[]segmentUnionGroupLeaf) bool {
	if len(*out) >= 8 || key >= len(plan.items) || measure >= len(plan.items) {
		return false
	}
	if set := plan.setop; set != nil {
		return e.segmentUnionGroupBranches(ctx, set.left, key, measure, out) &&
			e.segmentUnionGroupBranches(ctx, set.right, key, measure, out)
	}
	keyCol, keyOK := unionGroupColumn(plan.items[key].expr)
	measureCol, measureOK := unionGroupColumn(plan.items[measure].expr)
	if !keyOK || !measureOK {
		return false
	}
	meta := plan.meta
	if meta.view != nil {
		return e.segmentUnionGroupLeaves(ctx, meta.view, keyCol.Name, measureCol.Name, out)
	}
	projected := meta.SnapshotArrow
	if projected == nil || meta.SnapshotOverlay || len(meta.SnapshotSegments) != 0 || !e.scalarCohortSource(ctx, meta) {
		return false
	}
	k, keyOK := meta.column(keyCol.Name)
	m, measureOK := meta.column(measureCol.Name)
	if !keyOK || !measureOK {
		return false
	}
	kScale, kProjected := projected.columnScale(k.field())
	mScale, mProjected := projected.columnScale(m.field())
	if !kProjected || !mProjected || kScale != 0 || mScale != m.Type.Scale {
		return false
	}
	sum := &Func{Name: "SUM", Args: []Expr{measureCol}}
	branch := *plan
	sel := *plan.sel
	sel.GroupBy = []Expr{keyCol}
	branch.sel = &sel
	branch.aggregate = true
	branch.items = []planItem{{expr: keyCol}, {expr: sum}}
	*out = append(*out, segmentUnionGroupLeaf{plan: &branch, key: keyCol, sum: sum})
	return true
}

func (e *executor) segmentUnionGroupedAggregate(ctx context.Context, plan *selectPlan, wp wherePlan,
	aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	if !e.segmentCTEEnabled(ctx) || !e.advancedSegmentStarAvailable() ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_FIXED_AGGREGATE") ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_UNION_GROUPS") {
		return nil, false, nil
	}
	shape, ok := e.segmentUnionGroupShape(ctx, plan, wp, aggs)
	if !ok {
		return nil, false, nil
	}
	// Preflight every branch before spending time on any of them.
	branchWhere := wherePlan{query: "*"}
	for _, leaf := range shape.leaves {
		env := e.newEnv(ctx, leaf.plan.meta.types(), params)
		if _, ok := bindManagedSegmentFixed(leaf.plan, branchWhere, []*Func{leaf.sum}, env); !ok {
			return nil, false, nil
		}
	}
	sums := map[int64]*accumulator{}
	var lower, upper Value
	var typedBranches, typedGroups int64
	typed := os.Getenv(segmentUnionTypedSumOption) == "1"
	observer := q2TypedPhaseObserver(ctx)
	for branch, leaf := range shape.leaves {
		readStart := q2PhaseStart(observer)
		branchCtx := ctx
		var capture *segmentUnionTypedSum
		if typed {
			capture = newSegmentUnionTypedSum(leaf)
			if capture != nil {
				branchCtx = context.WithValue(ctx, segmentUnionTypedSumKey{}, capture)
			}
		}
		groups, used, err := e.managedArrowAggregate(branchCtx, leaf.plan, branchWhere, []*Func{leaf.sum}, params)
		if err != nil || !used {
			return nil, used, err
		}
		mergeStart := q2PhaseStart(observer)
		add := func(key, value Value) {
			if key.Null {
				return
			}
			if len(sums) == 0 || key.I < lower.I {
				lower = key
			}
			if len(sums) == 0 || key.I > upper.I {
				upper = key
			}
			a := sums[key.I]
			if a == nil {
				a = newAccumulator(leaf.sum)
				sums[key.I] = a
			}
			a.add(value)
		}
		if capture != nil && capture.complete {
			keyType := leaf.plan.meta.types()[leaf.key.Name]
			typedBranches++
			typedGroups += int64(len(capture.groups))
			for i := range capture.groups {
				if err := cancelled(ctx); err != nil {
					return nil, true, err
				}
				group := &capture.groups[i]
				if !group.null {
					add(intValue(keyType, group.key), group.sum.value(capture.result))
				}
			}
		} else {
			for _, group := range groups {
				add(group.rep[leaf.key.Name], group.results[leaf.sum])
			}
		}
		if observer != nil {
			partialGroups := len(groups)
			if capture != nil && capture.complete {
				partialGroups = len(capture.groups)
			}
			emitQ2Phase(observer, "q2_native_branch", map[string]any{
				"branch": branch + 1, "native_ns": mergeStart.Sub(readStart).Nanoseconds(),
				"union_merge_ns": time.Since(mergeStart).Nanoseconds(), "partial_groups": partialGroups,
			})
		}
	}
	results, err := e.reduceSegmentUnionGroups(ctx, shape, aggs, sums, lower, upper, params)
	if err == nil {
		if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
			m.managedCTEGroupedBranches.Add(int64(len(shape.leaves)))
			m.managedCTETypedSumBranches.Add(typedBranches)
			m.managedCTETypedSumGroups.Add(typedGroups)
		}
	}
	return results, true, err
}

func (e *executor) reduceSegmentUnionGroups(ctx context.Context, shape segmentUnionGroupShape, aggs []*Func,
	sums map[int64]*accumulator, lower, upper Value, params []Value) ([]aggGroup, error) {
	if len(sums) == 0 {
		return nil, nil
	}
	observer := q2TypedPhaseObserver(ctx)
	setupStart := q2PhaseStart(observer)
	where, err := e.planWhere(ctx, &Binary{Op: "AND",
		L: &Binary{Op: ">=", L: shape.dimKey, R: &Literal{V: lower}},
		R: &Binary{Op: "<=", L: shape.dimKey, R: &Literal{V: upper}}}, shape.dimension, params)
	if err != nil {
		return nil, err
	}
	need := map[string]bool{shape.dimKey.Name: true, shape.group.Name: true}
	for _, predicate := range shape.tests {
		if predicate != nil {
			columnRefs(predicate, need)
		}
	}
	env := e.newEnv(ctx, shape.dimension.types(), params)
	partials := make(map[int64]Value, len(sums))
	for key, sum := range sums {
		v, err := sum.result(env, shape.types[0])
		if err != nil {
			return nil, invalidArg(err)
		}
		partials[key] = v
	}
	type weekKey struct {
		integer int64
		null    bool
	}
	byWeek := map[weekKey]*segmentUnionWeek{}
	var order []*segmentUnionWeek
	req := scanRequest{meta: shape.dimension, where: where, need: need}
	scanStart := q2PhaseStart(observer)
	var fold time.Duration
	var dateRows, matchedDates int
	dateCtx := ctx
	if observer != nil {
		dateCtx = context.WithValue(ctx, q2WeeklyDateScanKey{}, true)
	}
	err = e.scanPages(dateCtx, req, params, func(rows []map[string]Value) error {
		if observer != nil {
			start := time.Now()
			dateRows += len(rows)
			defer func() { fold += time.Since(start) }()
		}
		for _, row := range rows {
			key := row[shape.dimKey.Name]
			value, ok := partials[key.I]
			if key.Null || !ok {
				continue
			}
			if observer != nil {
				matchedDates++
			}
			week := row[shape.group.Name]
			id := weekKey{integer: week.I, null: week.Null}
			group := byWeek[id]
			if group == nil {
				group = &segmentUnionWeek{key: week, sums: make([]*accumulator, len(aggs))}
				for i, fn := range aggs {
					group.sums[i] = newAccumulator(fn)
				}
				byWeek[id] = group
				order = append(order, group)
			}
			env.row = row
			for i, test := range shape.tests {
				if test != nil {
					condition, err := env.eval(test)
					if err != nil {
						return err
					}
					if match, _ := truthy(condition); !match {
						continue
					}
				}
				group.sums[i].add(value)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	finishStart := q2PhaseStart(observer)
	env.row = nil
	groups := make([]aggGroup, 0, len(order))
	for _, group := range order {
		results := make(map[*Func]Value, len(aggs))
		for i, fn := range aggs {
			v, err := group.sums[i].result(env, shape.types[i])
			if err != nil {
				return nil, invalidArg(err)
			}
			results[fn] = v
		}
		groups = append(groups, aggGroup{rep: map[string]Value{shape.group.Name: group.key}, results: results})
	}
	if observer != nil {
		emitQ2Phase(observer, "q2_weekly_reduce", map[string]any{
			"date_setup_ns":             scanStart.Sub(setupStart).Nanoseconds(),
			"date_scan_without_fold_ns": (finishStart.Sub(scanStart) - fold).Nanoseconds(),
			"weekly_fold_ns":            fold.Nanoseconds(), "weekly_finalize_ns": time.Since(finishStart).Nanoseconds(),
			"date_rows": dateRows, "matched_dates": matchedDates, "weeks": len(groups),
		})
	}
	return groups, nil
}
