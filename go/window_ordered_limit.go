// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
)

// A small ordered limit above a pure prefix window can stop after enough
// qualifying rows. The input query has already finished and owns its rows.
type orderedPrefixWindow struct {
	source                   *memPositional
	rows                     [][]Value
	fullProjection           *fullJoinProjection
	joined                   *fullJoinOrdinals
	projection               []orderedPrefixField
	partition                int
	order                    int
	partitionType, orderType ColType
	windowOrder              planOrder
}

type orderedPrefixField struct {
	slot int
	kind ColType
	// direction is zero for a forwarded column, -1 for MIN and +1 for MAX.
	direction int
}

func orderedPrefixConsumer(sel *SelectStmt) bool {
	return sel.FromSelect != nil && sel.Where != nil && len(sel.OrderBy) == 2 &&
		sel.Limit != nil && *sel.Limit > 0 && *sel.Limit <= 1024 &&
		(sel.Offset == nil || *sel.Offset >= 0 && *sel.Offset <= 1024) &&
		len(sel.GroupBy) == 0 && sel.GroupingSets == nil && !sel.Distinct &&
		sel.Qualify == nil && sel.Having == nil
}

func orderedPrefixColumn(expr Expr) (string, bool) {
	ref, ok := expr.(*ColumnRef)
	if !ok || ref.Outer != 0 || ref.whole != nil || ref.outerAgg != nil || ref.item != "" {
		return "", false
	}
	return ref.Name, true
}

func orderedPrefixType(t ColType, measure bool) bool {
	return t.Alias == "" && (t.Kind.isInteger() || t.Kind == KindDate || measure && t.Kind == KindDecimal)
}

func bindOrderedPrefixWindow(inner *selectPlan) (*orderedPrefixWindow, bool) {
	m, sel := inner.meta, inner.sel
	if m == nil || m.memPos == nil || m.group != nil || m.sourceKeys != nil || m.lazy != nil && m.fullProjection == nil ||
		m.view != nil || m.join != nil || inner.aggregate || inner.distinct || inner.grouping != nil ||
		inner.qualify != nil || len(inner.order) != 0 || len(inner.extraNeed) != 0 || len(inner.outerAggs) != 0 ||
		inner.having != nil || inner.noRows || inner.setop != nil || sel.Where != nil ||
		sel.Limit != nil || sel.Offset != nil || len(inner.windows) == 0 {
		return nil, false
	}
	names, rows, ok := m.memPos.positional()
	if !ok || m.fullProjection == nil && len(rows) < 1024 {
		return nil, false
	}
	slot := func(expr Expr) (int, ColType, bool) {
		name, ok := orderedPrefixColumn(expr)
		if !ok {
			return 0, ColType{}, false
		}
		i := slices.Index(names, name)
		col, found := m.column(name)
		return i, col.Type, found && i >= 0 && !slices.Contains(names[i+1:], name)
	}
	layout := &orderedPrefixWindow{
		source: m.memPos, fullProjection: m.fullProjection,
		projection: make([]orderedPrefixField, len(inner.items)),
	}
	first := inner.windows[0].fn.Over
	if len(first.PartitionBy) != 1 || len(first.OrderBy) != 1 {
		return nil, false
	}
	layout.partition, layout.partitionType, ok = slot(first.PartitionBy[0])
	if !ok || !orderedPrefixType(layout.partitionType, false) {
		return nil, false
	}
	order := first.OrderBy[0]
	layout.order, layout.orderType, ok = slot(order.Expr)
	if !ok || !orderedPrefixType(layout.orderType, false) {
		return nil, false
	}
	layout.windowOrder = planOrder{desc: order.Desc, nullsFirst: order.Nulls == NullsFirst, nullsLast: order.Nulls == NullsLast}

	for i, item := range inner.items {
		field := &layout.projection[i]
		field.kind = item.typ
		if !orderedPrefixType(field.kind, true) {
			return nil, false
		}
		if w, ok := item.expr.(*WindowFunc); ok {
			f := w.Func
			if !isPrefixRowsFrame(w.Over.Frame) || len(w.Over.PartitionBy) != 1 || len(w.Over.OrderBy) != 1 ||
				!exprEqual(w.Over.PartitionBy[0], first.PartitionBy[0]) ||
				!exprEqual(w.Over.OrderBy[0].Expr, order.Expr) ||
				w.Over.OrderBy[0].Desc != order.Desc || w.Over.OrderBy[0].Nulls != order.Nulls ||
				len(f.Args) != 1 || f.Filter != nil || f.Star || f.Distinct || len(f.OrderBy) != 0 ||
				(f.Name != "MAX" && f.Name != "MIN") {
				return nil, false
			}
			arg, typ, typed := slot(f.Args[0])
			if !typed || !orderedPrefixType(typ, true) || typ.Kind != field.kind.Kind {
				return nil, false
			}
			field.slot, field.direction = arg, 1
			if f.Name == "MIN" {
				field.direction = -1
			}
		} else {
			col, typ, typed := slot(item.expr)
			if !typed || !orderedPrefixType(typ, true) || typ.Kind != field.kind.Kind {
				return nil, false
			}
			field.slot = col
		}
	}
	return layout, true
}

func (p *orderedPrefixWindow) rowCount() int {
	if p.joined != nil {
		return len(p.joined.pairs)
	}
	return len(p.rows)
}

func (p *orderedPrefixWindow) value(row, slot int) Value {
	if p.joined != nil {
		return p.joined.value(row, slot)
	}
	return p.rows[row][slot]
}

type orderedPrefixKey struct {
	value int64
	null  bool
}

func prefixKey(v Value) orderedPrefixKey {
	if v.Null {
		return orderedPrefixKey{null: true}
	}
	return orderedPrefixKey{value: v.I}
}

func prefixKeyLess(a, b orderedPrefixKey, order planOrder) bool {
	if a.null != b.null {
		return a.null == order.nullFirst(Value{})
	}
	if order.desc {
		return a.value > b.value
	}
	return a.value < b.value
}

type orderedPrefixPartition struct {
	key    orderedPrefixKey
	lo, hi int
}

// Validate physical value domains before visiting any output row. Prefix
// comparisons and extrema are total in these domains, including rows that a
// small limit will not visit. An order-NULL mismatch needs ordinary execution.
func (p *orderedPrefixWindow) partitions(ctx context.Context, outerOrder planOrder) ([]orderedPrefixPartition, []int, error) {
	ids := make(map[orderedPrefixKey]int)
	partitions := make([]orderedPrefixPartition, 0)
	membership := make([]int, p.rowCount())
	allowNullOrder := p.windowOrder.nullFirst(Value{}) == outerOrder.nullFirst(Value{})
	for i := range membership {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, nil, err
		}
		if p.joined == nil {
			row := p.rows[i]
			if !prefixOrderedValue(row, p.partition, p.partitionType) || !prefixOrderedValue(row, p.order, p.orderType) {
				return nil, nil, nil
			}
			for _, field := range p.projection {
				if !prefixOrderedValue(row, field.slot, field.kind) {
					return nil, nil, nil
				}
			}
		}
		if !allowNullOrder && p.value(i, p.order).Null {
			return nil, nil, nil
		}
		key := prefixKey(p.value(i, p.partition))
		id, ok := ids[key]
		if !ok {
			id = len(partitions)
			ids[key] = id
			partitions = append(partitions, orderedPrefixPartition{key: key})
		}
		membership[i] = id
		partitions[id].hi++
	}
	for i, at := 0, 0; i < len(partitions); i++ {
		part := &partitions[i]
		part.lo, part.hi = at, part.hi+at
		at = part.hi
	}
	positions := make([]int, len(membership))
	next := make([]int, len(partitions))
	for i, part := range partitions {
		next[i] = part.lo
	}
	for i, id := range membership {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, nil, err
		}
		positions[next[id]] = i
		next[id]++
	}
	return partitions, positions, nil
}

func prefixOrderedValue(row []Value, slot int, typ ColType) bool {
	if slot >= len(row) {
		return false
	}
	v := &row[slot]
	return v.Null || (v.T.Alias == "" && v.T.Kind == typ.Kind && (typ.Kind != KindDecimal || v.D != nil))
}

func (e *executor) selectOrderedPrefix(ctx context.Context, plan *selectPlan, params []Value) ([][]Value, bool, error) {
	bound := plan.meta.orderedPrefix
	if bound == nil || !orderedPrefixConsumer(plan.sel) ||
		len(plan.order) != 2 || plan.windowed() || len(plan.extraNeed) != 0 || plan.hasSetReturning() ||
		!rowLocalExpr(plan.sel.Where) || !snowflakePurePredicate(plan.sel.Where, plan.meta.types()) {
		return nil, false, nil
	}
	p := *bound
	names := plan.meta.memNames()
	if len(names) != len(p.projection) {
		return nil, false, nil
	}
	projected := func(expr Expr) (orderedPrefixField, bool) {
		name, ok := orderedPrefixColumn(expr)
		if i := slices.Index(names, name); ok && i >= 0 && !slices.Contains(names[i+1:], name) {
			return p.projection[i], true
		}
		return orderedPrefixField{}, false
	}
	for _, item := range plan.items {
		if _, ok := projected(item.expr); !ok {
			return nil, false, nil
		}
	}
	for i, slot := range []int{p.partition, p.order} {
		field, ok := projected(plan.order[i].expr)
		if !ok || field.direction != 0 || field.slot != slot {
			return nil, false, nil
		}
	}
	if plan.order[1].desc != p.windowOrder.desc {
		return nil, false, nil
	}

	limit, offset := int(*plan.sel.Limit), 0
	if plan.sel.Offset != nil {
		offset = int(*plan.sel.Offset)
	}
	if p.fullProjection == nil {
		_, rows, held := p.source.positional()
		if !held {
			return nil, false, nil
		}
		p.rows = rows
	} else {
		joined, err := p.fullProjection.ordinals(ctx)
		if err != nil || joined == nil {
			return nil, err != nil, err
		}
		p.joined = joined
	}
	if limit+offset >= p.rowCount()/4 {
		return nil, false, nil
	}
	partitions, positions, err := p.partitions(ctx, plan.order[1])
	if err != nil || partitions == nil {
		return nil, err != nil, err
	}
	e.diagnostics.setPhase("select_ordered_prefix_window_limit")
	if err := sortSliceUnstable(ctx, partitions, func(i, j int) bool {
		return prefixKeyLess(partitions[i].key, partitions[j].key, plan.order[0])
	}); err != nil {
		return nil, true, err
	}
	env := e.newEnv(ctx, plan.meta.types(), params)
	env.row = make(map[string]Value, len(names))
	best := make([]Value, len(names))
	result := make([][]Value, 0, limit)
	var examined, visited int64
	for _, part := range partitions {
		visited++
		segment := positions[part.lo:part.hi]
		if len(segment) > 1 {
			if err := sortSliceUnstable(ctx, segment, func(i, j int) bool {
				a, b := segment[i], segment[j]
				x, y := prefixKey(p.value(a, p.order)), prefixKey(p.value(b, p.order))
				if x == y {
					return a < b
				}
				return prefixKeyLess(x, y, p.windowOrder)
			}); err != nil {
				return nil, true, err
			}
		}
		for i, field := range p.projection {
			best[i] = nullValue(field.kind)
		}
		for _, ordinal := range segment {
			if err := cancelled(ctx); err != nil {
				return nil, true, err
			}
			examined++
			for i, field := range p.projection {
				var v Value
				if p.joined == nil {
					v = p.rows[ordinal][field.slot]
				} else {
					v, err = p.joined.projectedValue(ctx, ordinal, field.slot)
					if err != nil {
						return nil, true, err
					}
				}
				if field.direction != 0 {
					if !v.Null {
						if best[i].Null {
							best[i] = v
						} else if c, _ := compareValues(v, best[i]); c*field.direction >= 0 {
							best[i] = v
						}
					}
					v = best[i]
				}
				env.row[names[i]] = v
			}
			pass, err := env.eval(plan.sel.Where)
			if err != nil {
				return nil, true, invalidArg(err)
			}
			if truth, valid := truthy(pass); !valid || !truth {
				continue
			}
			if offset > 0 {
				offset--
				continue
			}
			values, err := evalItems(env, plan.items)
			if err != nil {
				return nil, true, err
			}
			result = append(result, values)
			if len(result) == limit {
				break
			}
		}
		if len(result) == limit {
			break
		}
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.orderedPrefixInputRows.Add(int64(p.rowCount()))
		if p.joined != nil {
			metrics.orderedPrefixFullJoinRows.Add(int64(p.rowCount()))
			metrics.positionalFullJoinRows.Add(int64(p.rowCount()))
			for _, arm := range p.joined.arms {
				if arm != nil {
					metrics.orderedPrefixArmSumRows.Add(arm.rows)
					metrics.compactFixedWindowWideSums.Add(arm.wide)
				}
			}
		}
		metrics.orderedPrefixEvaluatedRows.Add(examined)
		metrics.orderedPrefixPartitions.Add(visited)
	}
	return result, true, nil
}
