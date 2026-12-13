// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"slices"

	"github.com/apache/arrow-adbc/go/adbc"
)

type arrowLeftCountSource struct {
	left, right              *tableMeta
	leftKey, rightKey, value columnMeta
	filters                  []Expr
	countAt                  int
}

func (e *executor) bindArrowLeftCountSource(ctx context.Context, plan *selectPlan) *arrowLeftCountSource {
	if plan.meta == nil {
		return nil
	}
	snapshot := snapshotOf(ctx)
	jp := plan.meta.join
	if jp == nil || snapshot == nil || snapshot.pin == nil || snapshot.write || snapshot.maintenance || ctx.Value(arrowHashScanKey{}) == nil || e.retained != nil || e.gpu != nil || len(jp.items) != 2 || jp.items[1].kind != "LEFT" ||
		len(jp.merged) != 0 || plan.sel.Where != nil || plan.having != nil ||
		len(plan.sel.GroupBy) != 1 || len(plan.items) != 2 || len(plan.order) != 0 || plan.windowed() ||
		plan.distinct || len(plan.outerAggs) != 0 || len(plan.extraNeed) != 0 ||
		plan.sel.Limit != nil || plan.sel.Offset != nil ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_PREAGGREGATE") {
		return nil
	}
	left, right := jp.items[0], jp.items[1]
	for _, item := range jp.items {
		if item.lateral != nil || item.natural || len(item.using) != 0 || len(item.scopeRels) != 0 || item.isolated ||
			item == left && len(item.pushed) != 0 || len(item.extra) != 0 || !managedRowIDTable(item.base) ||
			item.base.SnapshotRows == nil || *item.base.SnapshotRows > 1024*1024 || snapshotOwns(ctx, item.base.prefix()) {
			return nil
		}
	}
	leftView, rightView := left.view(), right.view()
	groupKey, ok := arrowFixedColumn(leftView, plan.sel.GroupBy[0])
	if !ok || !groupKey.Type.Kind.isInteger() {
		return nil
	}
	var rightKey columnMeta
	var filters []Expr
	for _, term := range conjuncts(right.on, nil) {
		if b, ok := term.(*Binary); ok && b.Op == "=" && !b.nested && rightKey.Name == "" {
			for _, pair := range [][2]Expr{{b.L, b.R}, {b.R, b.L}} {
				a, aOK := arrowFixedColumn(leftView, pair[0])
				z, zOK := arrowFixedColumn(rightView, pair[1])
				if aOK && zOK && a.Name == groupKey.Name && a.Type == z.Type {
					rightKey = z
					break
				}
			}
			if rightKey.Name != "" {
				continue
			}
		}
		items, movable := jp.itemsOf(term)
		if !movable || len(items) != 1 || items[0] != 1 || !safeLeftCountFilter(term, rightView.types()) {
			return nil
		}
		filters = append(filters, term)
	}
	aggs := plan.aggregateCalls()
	if rightKey.Name == "" || len(aggs) != 1 || slices.ContainsFunc(right.pushed, func(expr Expr) bool {
		return !slices.Contains(filters, expr)
	}) {
		return nil
	}
	count := aggs[0]
	if count.Name != "COUNT" || count.Star || count.Distinct || count.Filter != nil ||
		len(count.OrderBy) != 0 || len(count.Args) != 1 {
		return nil
	}
	value, ok := arrowFixedColumn(rightView, count.Args[0])
	if !ok {
		return nil
	}
	groupFirst := exprEqual(plan.items[0].expr, plan.sel.GroupBy[0])
	if groupFirst && !exprEqual(plan.items[1].expr, count) ||
		!groupFirst && (!exprEqual(plan.items[0].expr, count) || !exprEqual(plan.items[1].expr, plan.sel.GroupBy[0])) {
		return nil
	}
	countAt := 1
	if !groupFirst {
		countAt = 0
	}
	return &arrowLeftCountSource{left: leftView, right: rightView, leftKey: groupKey, rightKey: rightKey,
		value: value, filters: filters, countAt: countAt}
}

// Aggregate the right side of a LEFT equijoin by key before examining the
// left input. Each left row contributes the exact number of non-NULL right
// values. An unmatched row and a matched all-NULL group both contribute zero.
func (e *executor) arrowLeftJoinCounts(ctx context.Context, plan *selectPlan, params []Value) ([][]Value, bool, error) {
	source := e.bindArrowLeftCountSource(ctx, plan)
	if source == nil {
		return nil, false, nil
	}
	counts, projected, err := e.readArrowProjectedLeftCounts(ctx, source.right, source.rightKey, source.value, source.filters)
	if err != nil {
		return nil, true, err
	}
	if !projected {
		counts = make(map[int64]int64)
		if err := e.scanArrowCountJoinColumns(ctx, source.right, params, andAll(source.filters),
			[]columnMeta{source.rightKey, source.value}, func(row []Value) error {
				if !row[0].Null && !row[1].Null {
					counts[row[0].I]++
				}
				return nil
			}); err != nil {
			return nil, true, err
		}
	}

	type key struct {
		value int64
		null  bool
	}
	countAt := source.countAt
	seen := make(map[key]int)
	var result [][]Value
	err = e.scanArrowCountJoinColumns(ctx, source.left, params, nil, []columnMeta{source.leftKey}, func(row []Value) error {
		col := row[0]
		k := key{col.I, col.Null}
		var n int64
		if !col.Null {
			n = counts[col.I]
		}
		if at, present := seen[k]; present {
			v := &result[at][countAt]
			if v.I > math.MaxInt64-n {
				return errorf(adbc.StatusInvalidData, "COUNT exceeds signed 64-bit range")
			}
			v.I += n
		} else {
			seen[k] = len(result)
			r := make([]Value, 2)
			r[countAt], r[1-countAt] = intValue(typeInt64, n), col
			result = append(result, r)
		}
		return nil
	})
	if err != nil {
		return nil, true, err
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.preaggregatedLeftJoin.Add(1)
	}
	return result, true, nil
}

func safeLeftCountFilter(expr Expr, types map[string]ColType) bool {
	switch predicate := expr.(type) {
	case *Unary:
		return predicate.Op == "NOT" && safeLeftCountFilter(predicate.X, types)
	case *IsNull:
		_, column := arrowComputeColumn(predicate.X)
		return !predicate.field && column
	case *Binary:
		if predicate.Op == "AND" || predicate.Op == "OR" {
			return safeLeftCountFilter(predicate.L, types) && safeLeftCountFilter(predicate.R, types)
		}
		_, comparison := arrowComputeOperator(predicate.Op)
		col, column := arrowComputeColumn(predicate.L)
		lit, literal := predicate.R.(*Literal)
		return comparison && column && literal && types[col.Name].Kind.isInteger() && lit.V.T.Kind.isInteger()
	case *Func:
		if predicate.Name != "LIKE" || len(predicate.Args) != 2 {
			return false
		}
		col, column := arrowComputeColumn(predicate.Args[0])
		lit, literal := predicate.Args[1].(*Literal)
		return column && literal && types[col.Name].Kind == KindString && lit.V.T.Kind == KindString
	}
	return false
}

func (e *executor) scanArrowCountJoinColumns(ctx context.Context, meta *tableMeta, params []Value,
	filter Expr, cols []columnMeta, visit func([]Value) error) error {
	wp, err := e.planWhere(ctx, filter, meta, params)
	if err != nil || wp.none {
		return err
	}
	need := map[string]bool{}
	columnRefs(filter, need)
	items := make([]planItem, len(cols))
	for i, col := range cols {
		items[i] = planItem{expr: &ColumnRef{Name: col.Name}, typ: col.Type}
		need[col.Name] = true
	}
	req := scanRequest{meta: meta, where: wp, need: need, aggregateInputs: true}
	if used, err := e.scanAggregateProjection(ctx, req, params, items, visit); used || err != nil {
		return err
	}
	values := make([]Value, len(cols))
	return e.scanPages(ctx, req, params, func(rows []map[string]Value) error {
		for _, row := range rows {
			for i, col := range cols {
				value, ok := row[col.Name]
				if !ok {
					value = nullValue(col.Type)
				}
				values[i] = value
			}
			if err := visit(values); err != nil {
				return err
			}
		}
		return nil
	})
}
