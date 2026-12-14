// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"math"
	"math/big"
	"strconv"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
)

type compactFixedWindow struct {
	keys      [2]columnMeta
	partition int
	order     int
	dateOrder planOrder
	result    ColType
	// Output columns refer to one of the two group keys or the window (slot 2).
	output []int
}

func bindCompactFixedWindow(plan *selectPlan, bound arrowFixedBinding, aggs []*Func) (compactFixedWindow, bool) {
	var out compactFixedWindow
	if len(bound.groups) != 2 || len(bound.types) != 1 || bound.types[0].kind != KindDecimal ||
		len(aggs) != 1 || aggs[0].Name != "SUM" || len(aggs[0].Args) != 1 ||
		len(plan.windows) != 1 || len(plan.order) != 0 || plan.distinct || plan.having != nil ||
		plan.qualify != nil || plan.sel.Limit != nil || plan.sel.Offset != nil ||
		len(plan.outerAggs) != 0 || len(plan.extraNeed) != 0 {
		return out, false
	}
	w := plan.windows[0]
	f := w.fn.Func
	if f.Name != "SUM" || f.Star || f.Distinct || f.Filter != nil || len(f.OrderBy) != 0 ||
		len(f.Args) != 1 || !exprEqual(f.Args[0], aggs[0]) || !isPrefixRowsFrame(w.fn.Over.Frame) ||
		len(w.fn.Over.PartitionBy) != 1 || len(w.fn.Over.OrderBy) != 1 ||
		w.typ.Kind != KindDecimal || w.typ.Scale != bound.types[0].scale {
		return out, false
	}
	// Keep the partial path limited to direct fixed decimal aggregate input.
	if arg, ok := arrowFixedColumn(plan.meta, aggs[0].Args[0]); !ok || arg.Type.Kind != KindDecimal {
		return out, false
	}
	slot := func(expr Expr) int {
		if r, ok := arrowComputeColumn(expr); ok {
			for i, key := range bound.groups {
				if key.Name == r.Name {
					return i
				}
			}
		}
		return -1
	}
	partition := slot(w.fn.Over.PartitionBy[0])
	order := w.fn.Over.OrderBy[0]
	date := slot(order.Expr)
	if partition < 0 || date < 0 || partition == date || !bound.groups[partition].Type.Kind.isInteger() ||
		bound.groups[date].Type.Kind != KindDate {
		return out, false
	}
	out = compactFixedWindow{
		keys: [2]columnMeta{bound.groups[0], bound.groups[1]}, partition: partition, order: date,
		dateOrder: planOrder{desc: order.Desc, nullsFirst: order.Nulls == NullsFirst, nullsLast: order.Nulls == NullsLast},
		result:    w.typ, output: make([]int, len(plan.items)),
	}
	for i, item := range plan.items {
		if exprEqual(item.expr, w.fn) {
			out.output[i] = 2
		} else if key := slot(item.expr); key >= 0 {
			out.output[i] = key
		} else {
			return compactFixedWindow{}, false
		}
	}
	return out, true
}

// A partial arriving on the wire always fits signed Decimal128, but merging
// several partials or advancing a window can exceed it. Promote once and
// keep the exact integer coefficient through the remainder of that sum.
type compactFixedCoefficient struct {
	small   decimal128.Num
	wide    *big.Int
	present bool
}

func (s *compactFixedCoefficient) add(v decimal128.Num) {
	s.present = true
	if s.wide != nil {
		s.wide.Add(s.wide, v.BigInt())
		return
	}
	next := s.small.Add(v)
	sign := s.small.HighBits() < 0
	if sign == (v.HighBits() < 0) && sign != (next.HighBits() < 0) {
		s.wide = s.small.BigInt()
		s.wide.Add(s.wide, v.BigInt())
		return
	}
	s.small = next
}

func (s *compactFixedCoefficient) merge(other *compactFixedCoefficient) {
	if !other.present {
		return
	}
	if other.wide == nil {
		s.add(other.small)
		return
	}
	if s.wide == nil {
		s.wide = s.small.BigInt()
	}
	s.wide.Add(s.wide, other.wide)
	s.present = true
}

func (s *compactFixedCoefficient) value(typ ColType) Value {
	if !s.present {
		return nullValue(typ)
	}
	if s.wide != nil {
		// A returned prefix must not change when the next row is added.
		return decimalValue(new(big.Int).Set(s.wide), typ.Precision, typ.Scale)
	}
	return decimalValue(s.small.BigInt(), typ.Precision, typ.Scale)
}

type compactFixedWindowKey struct {
	values [2]int64
	nulls  uint8
}

func (k compactFixedWindowKey) null(i int) bool {
	return k.nulls&(1<<i) != 0
}

type compactFixedWindowGroup struct {
	key compactFixedWindowKey
	sum compactFixedCoefficient
}

type compactWindowGroupResult struct {
	layout compactFixedWindow
	groups []compactFixedWindowGroup
}

type compactWindowCaptureKey struct{}

type compactWindowCapture struct {
	plan   *selectPlan
	result *compactWindowGroupResult
}

func compactCapture(ctx context.Context, plan *selectPlan) *compactWindowCapture {
	c, _ := ctx.Value(compactWindowCaptureKey{}).(*compactWindowCapture)
	if c != nil && c.plan == plan {
		return c
	}
	return nil
}

func (c compactFixedWindow) run(ctx context.Context, bound arrowFixedBinding,
	read func(func(arrow.RecordBatch, int) error) (bool, error), capture *compactWindowCapture) ([][]Value, bool, error) {
	index := make(map[compactFixedWindowKey]int)
	groups := make([]compactFixedWindowGroup, 0)
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow fixed-point partial aggregates")
	batches := int64(0)
	handled, err := read(func(batch arrow.RecordBatch, rows int) error {
		columns, err := bound.partialColumns(batch, rows)
		if err != nil {
			return err
		}
		batches++
		counts, values := columns.counts[0], columns.values[0]
		for row := range int(batch.NumRows()) {
			if err := fixedJoinCheckpoint(ctx, row); err != nil {
				return err
			}
			var key compactFixedWindowKey
			for i, column := range columns.keys {
				if column.IsNull(row) {
					key.nulls |= 1 << i
					continue
				}
				text := string(column.Value(row))
				value, err := strconv.ParseInt(text, 10, 64)
				if err != nil {
					// Maintain the established decoder for a noncanonical
					// representation on the wire.
					decoded, err := decodeStored(text, c.keys[i].Type)
					if err != nil {
						return invalid
					}
					value = decoded.I
				}
				if c.keys[i].Type.Kind == KindDate && (value < math.MinInt32 || value > math.MaxInt32) {
					return errArrowFixedBudget
				}
				key.values[i] = value
			}
			id, found := index[key]
			if !found {
				id = len(groups)
				index[key] = id
				groups = append(groups, compactFixedWindowGroup{key: key})
			}
			n := counts.Value(row)
			if counts.IsNull(row) || n < 0 || n > int64(rows) || values.IsNull(row) != (n == 0) {
				return invalid
			}
			if n != 0 {
				groups[id].sum.add(values.Value(row))
			}
		}
		if len(groups) > max(arrowFixedGroupLimit, bound.groupLimit) {
			return errArrowFixedBudget
		}
		return nil
	})
	if errors.Is(err, errArrowFixedBudget) {
		return nil, false, nil
	}
	if err != nil || !handled {
		return nil, handled, err
	}
	var rows [][]Value
	var wide int64
	if capture != nil {
		capture.result = &compactWindowGroupResult{layout: c, groups: groups}
	} else {
		rows, wide, err = c.rows(ctx, groups)
		if err != nil {
			return nil, true, err
		}
	}
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.compactFixedWindowBatches.Add(batches)
		m.compactFixedWindowRows.Add(int64(len(groups)))
		m.compactFixedWindowWideSums.Add(wide)
	}
	return rows, true, nil
}

type compactWindowPartitionKey struct {
	value int64
	null  bool
}

type compactWindowPartitions struct {
	membership []int
	starts     []int
	positions  []int
}

func (c compactFixedWindow) partitions(ctx context.Context, groups []compactFixedWindowGroup) (compactWindowPartitions, error) {
	ids := make(map[compactWindowPartitionKey]int)
	membership := make([]int, len(groups))
	starts := []int{0}
	for i, group := range groups {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return compactWindowPartitions{}, err
		}
		k := compactWindowPartitionKey{group.key.values[c.partition], group.key.null(c.partition)}
		id, found := ids[k]
		if !found {
			id = len(ids)
			ids[k] = id
			starts = append(starts, 0)
		}
		membership[i] = id
		starts[id+1]++
	}
	for i := 1; i < len(starts); i++ {
		starts[i] += starts[i-1]
	}
	next := append([]int(nil), starts[:len(starts)-1]...)
	positions := make([]int, len(groups))
	for i, id := range membership {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return compactWindowPartitions{}, err
		}
		positions[next[id]] = i
		next[id]++
	}
	return compactWindowPartitions{membership: membership, starts: starts, positions: positions}, nil
}

func (c compactFixedWindow) sortPartition(ctx context.Context, positions []int, groups []compactFixedWindowGroup) error {
	less := func(a, b compactFixedWindowKey) bool {
		an, bn := a.null(c.order), b.null(c.order)
		if an != bn {
			return an == c.dateOrder.nullFirst(Value{})
		}
		if c.dateOrder.desc {
			return a.values[c.order] > b.values[c.order]
		}
		return a.values[c.order] < b.values[c.order]
	}

	for i := 1; i < len(positions); i++ {
		if less(groups[positions[i]].key, groups[positions[i-1]].key) {
			return sortSliceUnstable(ctx, positions, func(i, j int) bool {
				return less(groups[positions[i]].key, groups[positions[j]].key)
			})
		}
	}
	return nil
}

func (c compactFixedWindow) rows(ctx context.Context, groups []compactFixedWindowGroup) ([][]Value, int64, error) {
	partitions, err := c.partitions(ctx, groups)
	if err != nil {
		return nil, 0, err
	}
	starts := partitions.starts

	out := make([][]Value, len(groups))
	values := make([]Value, len(groups)*len(c.output))
	var wide int64
	for part := 0; part+1 < len(starts); part++ {
		positions := partitions.positions[starts[part]:starts[part+1]]
		if err := c.sortPartition(ctx, positions, groups); err != nil {
			return nil, 0, err
		}
		var running compactFixedCoefficient
		for i, row := range positions {
			if err := fixedJoinCheckpoint(ctx, i); err != nil {
				return nil, 0, err
			}
			group := &groups[row]
			running.merge(&group.sum)
			if running.wide != nil {
				wide++
			}
			window := running.value(c.result)
			start := row * len(c.output)
			out[row] = values[start : start+len(c.output) : start+len(c.output)]
			for i, slot := range c.output {
				if slot == 2 {
					out[row][i] = window
				} else if group.key.null(slot) {
					out[row][i] = nullValue(c.keys[slot].Type)
				} else {
					out[row][i] = intValue(c.keys[slot].Type, group.key.values[slot])
				}
			}
		}
	}
	return out, wide, nil
}
