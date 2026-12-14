// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"container/heap"
	"context"
	"os"
	"time"
)

const nativeGroupedDecimalTopKOption = "REDIS_ARROW_NATIVE_GROUPED_DECIMAL_TOPK"

type nativeGroupedDecimalTopK struct {
	order   planOrder
	limit   int
	sumSlot int
	output  [arrowPartialGroupMemoColumns + 1]string
	rows    [][]Value
}

func bindNativeGroupedDecimalTopK(plan *selectPlan, columns []columnMeta, sum *Func, result ColType) *nativeGroupedDecimalTopK {
	sel := plan.sel
	if os.Getenv(nativeGroupedDecimalTopKOption) != "1" || plan.grouping != nil || plan.having != nil ||
		plan.qualify != nil || plan.windowed() || plan.hasSetReturning() || plan.distinct || len(plan.distinctOn) != 0 ||
		sel.Distinct || len(sel.DistinctOn) != 0 || len(plan.outerAggs) != 0 || len(plan.extraNeed) != 0 ||
		sel.Limit == nil || *sel.Limit < 1 || *sel.Limit > 512 || sel.Offset != nil ||
		sel.LimitExpr != nil || sel.OffsetExpr != nil || len(plan.order) != 1 || plan.order[0].expr != sum ||
		len(plan.items) != len(columns)+1 || len(columns) > arrowPartialGroupMemoColumns {
		return nil
	}
	finish := &nativeGroupedDecimalTopK{order: plan.order[0], limit: int(*sel.Limit), sumSlot: -1}
	var used uint64
	for i, item := range plan.items {
		if item.expr == sum && item.typ == result && finish.sumSlot < 0 {
			finish.sumSlot = i
			continue
		}
		ref, ok := arrowComputeColumn(item.expr)
		if !ok {
			return nil
		}
		at := 0
		for at < len(columns) && columns[at].Name != ref.Name {
			at++
		}
		if at == len(columns) || columns[at].Type != item.typ || used&(uint64(1)<<at) != 0 {
			return nil
		}
		used |= uint64(1) << at
		finish.output[i] = ref.Name
	}
	if finish.sumSlot < 0 {
		return nil
	}
	return finish
}

// Heap entries refer to the completed merge in first-seen order. The root is
// the worst retained group, using the same NULL and stable tie rules as SQL.
type nativeGroupedDecimalOrder struct {
	ids    []int
	groups []nativeGroupedDecimalSumGroup
	order  planOrder
}

// All groups use the same result scale. Compare their exact coefficients,
// including sums promoted beyond Decimal128, without changing either sum.
func compareNativeSumCoefficients(left, right *compactFixedCoefficient) int {
	if left.wide == nil && right.wide == nil {
		return left.small.Cmp(right.small)
	}
	if left.wide == nil {
		return left.small.BigInt().Cmp(right.wide)
	}
	if right.wide == nil {
		return left.wide.Cmp(right.small.BigInt())
	}
	return left.wide.Cmp(right.wide)
}

func (h nativeGroupedDecimalOrder) better(a, b int) bool {
	left, right := &h.groups[a].sum, &h.groups[b].sum
	if left.present != right.present {
		return left.present != h.order.nullFirst(Value{})
	}
	if left.present {
		if cmp := compareNativeSumCoefficients(left, right); cmp != 0 {
			if h.order.desc {
				return cmp > 0
			}
			return cmp < 0
		}
	}
	return a < b
}

func (h nativeGroupedDecimalOrder) Len() int { return len(h.ids) }
func (h nativeGroupedDecimalOrder) Less(i, j int) bool {
	return h.better(h.ids[j], h.ids[i])
}
func (h nativeGroupedDecimalOrder) Swap(i, j int)   { h.ids[i], h.ids[j] = h.ids[j], h.ids[i] }
func (h *nativeGroupedDecimalOrder) Push(value any) { h.ids = append(h.ids, value.(int)) }
func (h *nativeGroupedDecimalOrder) Pop() any {
	at := len(h.ids) - 1
	id := h.ids[at]
	h.ids = h.ids[:at]
	return id
}

func (f *nativeGroupedDecimalTopK) finish(ctx context.Context, groups []nativeGroupedDecimalSumGroup, result ColType, width int) error {
	phase := nativeGroupPhaseMetrics(ctx)
	var started time.Time
	if phase != nil {
		started = time.Now()
	}
	order := nativeGroupedDecimalOrder{
		ids: make([]int, 0, min(f.limit, len(groups))), groups: groups, order: f.order,
	}
	for id := range groups {
		if err := fixedJoinCheckpoint(ctx, id); err != nil {
			return err
		}
		if len(order.ids) < f.limit {
			heap.Push(&order, id)
		} else if order.better(id, order.ids[0]) {
			order.ids[0] = id
			heap.Fix(&order, 0)
		}
	}
	if err := sortSlice(ctx, order.ids, func(i, j int) bool { return order.better(order.ids[i], order.ids[j]) }); err != nil {
		return err
	}
	values := make([]Value, width*len(order.ids))
	rows := make([][]Value, len(order.ids))
	for i, id := range order.ids {
		if err := cancelled(ctx); err != nil {
			return err
		}
		group := &groups[id]
		row := values[width*i : width*(i+1) : width*(i+1)]
		for slot, name := range f.output[:width] {
			if slot == f.sumSlot {
				row[slot] = group.sum.value(result)
			} else {
				row[slot] = group.rep[name]
			}
		}
		rows[i] = row
	}
	if phase != nil {
		phase.nativeGroupOutputNanos.Add(time.Since(started).Nanoseconds())
	}
	f.rows = rows
	return nil
}
