// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"container/heap"
	"context"
	"os"
	"sort"
)

const boundedWindowRankOption = "REDIS_ARROW_BOUNDED_WINDOW_RANK"
const boundedWindowRankMax = 128
const boundedWindowRankRows = 262144
const boundedWindowRankPartitions = 256

type boundedWindowRankKey struct{}

type rankDemand struct {
	input *SelectStmt
	name  string
	limit int
}

// Only the sole outer predicate can demand a prefix of an unshared derived
// table's ranks. Leave the outer predicate, projection, order and limit in
// place. The exact SELECT pointer keeps the demand out of nested sources.
func (e *executor) derivedRankDemand(ctx context.Context, sel *SelectStmt) context.Context {
	if sel.FromSelect == nil || len(sel.Joins) != 0 || sel.FromLateral || sel.FromColumns != nil ||
		os.Getenv(boundedWindowRankOption) != "1" || e.planOnly || e.retained != nil || e.gpuRequested ||
		ctx.Value(retainedAllocationKey{}) != nil {
		return ctx
	}
	ref, op, right, ok := comparison(sel.Where)
	lit, literal := right.(*Literal)
	if !ok || op != "<=" || !literal || lit.Unknown || lit.V.Null || !lit.V.T.Kind.isInteger() ||
		lit.V.I < 1 || lit.V.I > boundedWindowRankMax ||
		ref.whole != nil || ref.Schema != "" || ref.Catalog != "" || ref.Qualifier != "" && ref.Qualifier != sel.FromAlias {
		return ctx
	}
	name := ref.Name
	if ref.written != "" {
		name = ref.written
	}
	return context.WithValue(ctx, boundedWindowRankKey{}, rankDemand{input: sel.FromSelect, name: name, limit: int(lit.V.I)})
}

type boundedRankPlan struct {
	window                   *WindowFunc
	partition                *ColumnRef
	order                    *ColumnRef
	orderType, partitionType ColType
	ordering                 planOrder
	limit                    int
}

func bindBoundedWindowRank(ctx context.Context, source *SelectStmt, plan *selectPlan) *boundedRankPlan {
	demand, _ := ctx.Value(boundedWindowRankKey{}).(rankDemand)
	sel := plan.sel
	if demand.limit == 0 || source != demand.input || plan.meta == nil || !plan.meta.isMem ||
		plan.meta.lazy != nil || plan.meta.view != nil || plan.meta.group != nil || plan.meta.join != nil ||
		plan.aggregate || plan.distinct || plan.setop != nil || plan.grouping != nil || plan.qualify != nil ||
		len(plan.order) != 0 || len(plan.windows) != 1 || len(plan.extraNeed) != 0 ||
		sel.Limit != nil || sel.Offset != nil || sel.LimitExpr != nil || sel.OffsetExpr != nil {
		return nil
	}
	win := plan.windows[0].fn
	if win.Func.Name != "RANK" || len(win.Func.Args) != 0 || win.Func.Filter != nil ||
		len(win.Over.PartitionBy) != 1 || len(win.Over.OrderBy) != 1 {
		return nil
	}
	rankFound := false
	for _, item := range plan.items {
		if item.name == demand.name {
			if rankFound || item.expr != win {
				return nil
			}
			rankFound = true
			continue
		}
		col, ok := item.expr.(*ColumnRef)
		if !ok || col.Outer != 0 || col.whole != nil || col.outerAgg != nil || col.item != "" {
			return nil
		}
	}
	partition, pok := win.Over.PartitionBy[0].(*ColumnRef)
	order := win.Over.OrderBy[0]
	key, kok := order.Expr.(*ColumnRef)
	if !rankFound || !pok || !kok || partition.Outer != 0 || key.Outer != 0 || partition.whole != nil || key.whole != nil {
		return nil
	}
	pCol, pok := plan.meta.column(partition.Name)
	kCol, kok := plan.meta.column(key.Name)
	if !pok || !kok || pCol.Type.Alias != "" || pCol.Type.Collation != "" ||
		!(pCol.Type.Kind == KindString || pCol.Type.Kind.isInteger()) ||
		kCol.Type.Alias != "" || !(kCol.Type.Kind.isInteger() || kCol.Type.Kind == KindDecimal) {
		return nil
	}
	return &boundedRankPlan{
		window: win, partition: partition, order: key, orderType: kCol.Type, partitionType: pCol.Type, limit: demand.limit,
		ordering: planOrder{desc: order.Desc, nullsFirst: order.Nulls == NullsFirst, nullsLast: order.Nulls == NullsLast},
	}
}

type rankThresholdHeap struct {
	plan *boundedRankPlan
	keys []Value
}

func (h rankThresholdHeap) Len() int { return len(h.keys) }
func (h rankThresholdHeap) Less(i, j int) bool {
	return h.plan.compare(h.keys[i], h.keys[j]) > 0
}
func (h rankThresholdHeap) Swap(i, j int) { h.keys[i], h.keys[j] = h.keys[j], h.keys[i] }
func (h *rankThresholdHeap) Push(x any)   { h.keys = append(h.keys, x.(Value)) }
func (h *rankThresholdHeap) Pop() any {
	i := len(h.keys) - 1
	v := h.keys[i]
	h.keys[i] = Value{}
	h.keys = h.keys[:i]
	return v
}

// The validated numeric domain admits exact signed integers and equal-scale
// decimal coefficients. Match compareKeys' SQL order without rescaling or
// copying the decimal inputs.
func (p *boundedRankPlan) compare(a, b Value) int {
	if a.Null || b.Null {
		return compareKeys([]Value{a}, []Value{b}, []planOrder{p.ordering})
	}
	c := 0
	if p.orderType.Kind == KindDecimal {
		c = a.D.Cmp(b.D)
	} else {
		c = cmpInt(a.I, b.I)
	}
	if p.ordering.desc {
		return -c
	}
	return c
}

func (p *boundedRankPlan) ranks(env *evalEnv, n int, setRow func(int), ordinal *boundedRankOrdinals) ([]int, bool, error) {
	if n > boundedWindowRankRows || ordinal != nil && len(ordinal.rows) != n {
		return nil, false, nil
	}
	keys, ids := make([]Value, n), make([]int, n)
	var partitions map[string]int
	var ordinalPartitions map[boundedRankPartition]int
	if ordinal == nil {
		partitions = make(map[string]int)
	} else {
		ordinalPartitions = make(map[boundedRankPartition]int)
	}
	var heaps []*rankThresholdHeap
	for i := range n {
		if err := cancelled(env.ctx); err != nil {
			return nil, true, err
		}
		var part, key Value
		var err error
		if ordinal == nil {
			setRow(i)
			part, err = env.eval(p.partition)
			if err != nil {
				return nil, false, nil
			}
			key, err = env.eval(p.order)
		} else {
			row := ordinal.rows[i]
			if len(row) != ordinal.width {
				return nil, false, nil
			}
			part, key = row[ordinal.partition], row[ordinal.order]
			if !part.Null && part.T != p.partitionType {
				return nil, false, nil
			}
		}
		if err != nil || !key.Null && (key.T.Alias != "" || p.orderType.Kind == KindDecimal &&
			(key.T.Kind != KindDecimal || key.T.Scale != p.orderType.Scale || key.D == nil) ||
			p.orderType.Kind.isInteger() && !key.T.Kind.isInteger()) {
			return nil, false, nil
		}
		var label string
		var typed boundedRankPartition
		var id int
		var ok bool
		if ordinal == nil {
			label = rowKey([]Value{part})
			id, ok = partitions[label]
		} else {
			typed = boundedRankPartition{null: part.Null}
			if !part.Null {
				if p.partitionType.Kind == KindString {
					typed.text = part.S
				} else {
					typed.integer = part.I
				}
			}
			id, ok = ordinalPartitions[typed]
		}
		if !ok {
			if len(heaps) == boundedWindowRankPartitions {
				return nil, false, nil
			}
			id = len(heaps)
			if ordinal == nil {
				partitions[label] = id
			} else {
				ordinalPartitions[typed] = id
			}
			heaps = append(heaps, &rankThresholdHeap{plan: p})
		}
		keys[i], ids[i] = key, id
		h := heaps[id]
		if len(h.keys) < p.limit {
			heap.Push(h, key)
		} else if p.compare(key, h.keys[0]) < 0 {
			h.keys[0] = key
			heap.Fix(h, 0)
		}
	}
	for _, h := range heaps {
		if err := sortSliceUnstable(env.ctx, h.keys, func(i, j int) bool { return p.compare(h.keys[i], h.keys[j]) < 0 }); err != nil {
			return nil, true, err
		}
	}

	// The first limit sorted keys contain every row strictly ahead of
	// their boundary. Replay in original row order, keeping all peers at
	// that boundary and computing every survivor's rank by strict count.
	values := make([]Value, n)
	keep := make([]int, 0, min(n, len(heaps)*p.limit))
	for i, key := range keys {
		if err := cancelled(env.ctx); err != nil {
			return nil, true, err
		}
		best := heaps[ids[i]].keys
		if p.compare(key, best[len(best)-1]) > 0 {
			continue
		}
		rank := sort.Search(len(best), func(j int) bool { return p.compare(best[j], key) >= 0 }) + 1
		values[i] = intValue(typeInt64, int64(rank))
		keep = append(keep, i)
	}
	env.win[p.window] = values
	if m, _ := env.ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.boundedRankInputs.Add(int64(n))
		m.boundedRankRows.Add(int64(len(keep)))
		if ordinal != nil {
			m.boundedRankOrdinalInputs.Add(int64(n))
		}
	}
	return keep, true, nil
}
