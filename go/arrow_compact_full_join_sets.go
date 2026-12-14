// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

const compactFullJoinSetsOption = "REDIS_ARROW_COMPACT_FULL_JOIN_SETS"
const compactFullJoinSmallerProbeOption = "REDIS_ARROW_COMPACT_FULL_JOIN_SMALLER_PROBE"
const compactFullJoinObserverOption = "REDIS_ARROW_COMPACT_FULL_JOIN_OBSERVER"
const compactFullJoinBlocksOption = "REDIS_ARROW_COMPACT_FULL_JOIN_BLOCKS"
const compactFullJoinKeyAtoiOption = "REDIS_ARROW_COMPACT_FULL_JOIN_KEY_ATOI"

type compactFullJoinArmMetrics struct {
	batches, firstRows, maxRows, rawRows, uniqueRows   atomic.Int64
	firstCapacity, finalCapacity, growths, nanoseconds atomic.Int64
}

func compactFullJoinObserver(ctx context.Context) *arrowHashScanMetrics {
	if os.Getenv(compactFullJoinObserverOption) != "1" {
		return nil
	}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	return metrics
}

type compactFullJoinArmsKey struct{}
type compactFullJoinCaptureKey struct{}

func (e *executor) markCompactFullJoinArms(ctx context.Context, sel *SelectStmt) context.Context {
	if os.Getenv(compactFullJoinSetsOption) != "1" || e.planOnly || e.gpuRequested || e.retained != nil ||
		ctx.Value(retainedAllocationKey{}) != nil || !e.managedSegmentStarAvailable(ctx) ||
		len(sel.With) == 0 || sel.Where != nil || sel.Having != nil || sel.Qualify != nil ||
		len(sel.GroupBy) != 0 || len(sel.GroupingSets) != 0 || len(sel.Windows) != 0 || len(sel.Items) == 0 || len(sel.Items) > 8 ||
		sel.Distinct || sel.FromLateral || sel.FromColumns != nil || len(sel.Joins) != 1 {
		return ctx
	}
	join := sel.Joins[0]
	if join.Kind != "FULL" || join.Natural || join.Lateral || len(join.Using) != 0 || join.Columns != nil ||
		len(conjuncts(join.On, nil)) != 2 {
		return ctx
	}
	// Keep ordinary binding, including final aggregate and ON validation.
	for _, item := range sel.Items {
		agg, ok := item.Expr.(*Func)
		if !ok || agg.Name != "SUM" || len(agg.Args) != 1 {
			return ctx
		}
		if _, ok := agg.Args[0].(*Case); !ok {
			return ctx
		}
	}
	var arms [2]*CTE
	for i, table := range [2]*TableName{sel.From, join.Table} {
		if table == nil || table.Schema != "" || table.Catalog != "" {
			return ctx
		}
		def, list := e.lookupCTE(table.Name)
		if def == nil || list != len(e.ctes)-1 || def.Select == nil || def.Search != nil || def.Cycle != nil || !e.cteAllowsFacts(def) {
			return ctx
		}
		arms[i] = def
	}
	if arms[0] == arms[1] {
		return ctx
	}
	return context.WithValue(ctx, compactFullJoinArmsKey{}, arms)
}

type compactFullJoinCapture struct {
	plan      *selectPlan
	types     [2]ColType
	result    *compactFullJoinSet
	observer  *compactFullJoinArmMetrics
	typedKeys bool
}

func captureCompactFullJoinArm(ctx context.Context, key any, plan *selectPlan) *compactFullJoinCapture {
	arms, _ := ctx.Value(compactFullJoinArmsKey{}).([2]*CTE)
	def, ok := key.(*CTE)
	if !ok || def != arms[0] && def != arms[1] || plan.meta == nil || plan.meta.join == nil ||
		len(plan.meta.join.items) != 2 || len(plan.items) != 2 || len(plan.sel.GroupBy) != 2 ||
		len(plan.aggregateCalls()) != 0 || plan.grouping != nil || plan.distinct || plan.windowed() ||
		plan.having != nil || plan.hasCorrelated() || len(plan.extraNeed) != 0 || len(plan.outerAggs) != 0 ||
		len(plan.order) != 0 || plan.sel.Offset != nil || plan.sel.Limit != nil ||
		plan.sel.OffsetExpr != nil || plan.sel.LimitExpr != nil {
		return nil
	}
	jp := plan.meta.join
	if jp.items[0].kind != "" || (jp.items[1].kind != "" && jp.items[1].kind != "INNER" && jp.items[1].kind != "CROSS") {
		return nil
	}
	capture := &compactFullJoinCapture{plan: plan}
	if metrics := compactFullJoinObserver(ctx); metrics != nil {
		arm := 0
		if def == arms[1] {
			arm = 1
		}
		capture.observer = &metrics.compactFullJoinArms[arm]
	}
	for i, item := range plan.items {
		group, gok := arrowFixedColumn(plan.meta, plan.sel.GroupBy[i])
		output, ook := arrowFixedColumn(plan.meta, item.expr)
		if !gok || !ook || group != output || group.Type != item.typ || !group.Type.Kind.isInteger() {
			return nil
		}
		capture.types[i] = group.Type
	}
	return capture
}

func compactFullJoinCaptureFor(ctx context.Context, plan *selectPlan) *compactFullJoinCapture {
	capture, _ := ctx.Value(compactFullJoinCaptureKey{}).(*compactFullJoinCapture)
	if capture == nil || capture.plan != plan {
		return nil
	}
	return capture
}

type compactFullJoinSet struct {
	types  [2]ColType
	keys   map[compactFixedWindowKey]struct{}
	order  []compactFixedWindowKey
	blocks [][]compactFixedWindowKey
}

func (s *compactFullJoinSet) len() int {
	if s.blocks != nil {
		return len(s.keys)
	}
	return len(s.order)
}

func (s *compactFullJoinSet) orderedBlocks(flat *[1][]compactFixedWindowKey) [][]compactFixedWindowKey {
	if s.blocks != nil {
		return s.blocks
	}
	flat[0] = s.order
	return flat[:]
}

// Fill any unused capacity from the prior reply before allocating a new
// block. When no space is left, room is bounded by the remaining rows in
// this validated reply and the unchanged retained group budget.
func (s *compactFullJoinSet) appendBlock(key compactFixedWindowKey, room int) int {
	if n := len(s.blocks); n != 0 {
		last := s.blocks[n-1]
		if len(last) < cap(last) {
			s.blocks[n-1] = append(last, key)
			return 0
		}
	}
	block := make([]compactFixedWindowKey, 1, room)
	block[0] = key
	s.blocks = append(s.blocks, block)
	return room
}

func (s *compactFullJoinSet) rows() [][]Value {
	out := make([][]Value, s.len())
	values := make([]Value, 2*len(out))
	var flat [1][]compactFixedWindowKey
	i := 0
	for _, block := range s.orderedBlocks(&flat) {
		for _, key := range block {
			row := values[2*i : 2*i+2 : 2*i+2]
			for j, t := range s.types {
				row[j] = intValue(t, key.values[j])
				if key.null(j) {
					row[j] = nullValue(t)
				}
			}
			out[i] = row
			i++
		}
	}
	return out
}

func parseCompactFullJoinInteger(raw []byte, useAtoi bool) (int64, error) {
	// Atoi has a short decimal path and supports the full signed range on 64-bit hosts.
	if strconv.IntSize == 64 && useAtoi {
		n, err := strconv.Atoi(string(raw))
		return int64(n), err
	}
	return strconv.ParseInt(string(raw), 10, 64)
}

func (c *compactFullJoinCapture) read(ctx context.Context, bound arrowFixedBinding, read func(func(arrow.RecordBatch, int) error) (bool, error)) (bool, error) {
	if len(bound.groups) != len(c.types) || len(bound.types) != 1 ||
		bound.groups[0].Type != c.types[0] || bound.groups[1].Type != c.types[1] {
		return false, nil
	}
	set := &compactFullJoinSet{types: c.types}
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow fixed-point partial aggregates")
	limit := min(arrowWindowJoinMaxGroups, max(arrowFixedGroupLimit, bound.groupLimit))
	var lows, highs [2]int64
	for i, typ := range c.types {
		lows[i], highs[i] = intRange(typ.Kind)
	}
	capped := false
	observed := c.observer != nil
	useBlocks := os.Getenv(compactFullJoinBlocksOption) == "1"
	useAtoi := os.Getenv(compactFullJoinKeyAtoiOption) == "1"
	var batches, firstRows, maxRows, rawRows, firstCapacity, growths, blockCapacity int
	var callbackTime time.Duration
	var typedRows int64
	handled, err := read(func(batch arrow.RecordBatch, rows int) error {
		if observed {
			start := time.Now()
			defer func() { callbackTime += time.Since(start) }()
		}
		var binaryKeys []*array.Binary
		var typedKeys [2]*array.Int64
		var counts *array.Int64
		var values *array.Decimal128
		if c.typedKeys {
			var err error
			typedKeys, counts, values, err = compactFullJoinTypedColumns(batch, rows)
			if err != nil {
				return err
			}
			typedRows += batch.NumRows()
		} else {
			part, err := bound.partialColumns(batch, rows)
			if err != nil {
				return err
			}
			binaryKeys, counts, values = part.keys, part.counts[0], part.values[0]
		}
		batchRows := int(batch.NumRows())
		if observed && batchRows > 0 {
			if batches == 0 {
				firstRows = batchRows
			}
			batches++
			maxRows = max(maxRows, batchRows)
			rawRows += batchRows
		}
		if set.keys == nil && batchRows > 0 {
			hint := min(batchRows, limit)
			set.keys = make(map[compactFixedWindowKey]struct{}, hint)
			if !useBlocks {
				set.order = make([]compactFixedWindowKey, 0, hint)
				if observed {
					firstCapacity = cap(set.order)
				}
			}
		}
		for row := range batchRows {
			if err := fixedJoinCheckpoint(ctx, row); err != nil {
				return err
			}
			if counts.IsNull(row) || counts.Value(row) <= 0 || counts.Value(row) > int64(rows) || !values.IsNull(row) {
				return invalid
			}
			var key compactFixedWindowKey
			for i := range key.values {
				var n int64
				if c.typedKeys {
					if typedKeys[i].IsNull(row) {
						key.nulls |= 1 << i
						continue
					}
					n = typedKeys[i].Value(row)
				} else {
					if binaryKeys[i].IsNull(row) {
						key.nulls |= 1 << i
						continue
					}
					var err error
					n, err = parseCompactFullJoinInteger(binaryKeys[i].Value(row), useAtoi)
					if err != nil {
						return invalid
					}
				}
				if n < lows[i] || n > highs[i] {
					return invalid
				}
				key.values[i] = n
			}
			if capped {
				continue // Drain and validate the remaining replies, including the final handle release.
			}
			before := len(set.keys)
			if before == limit {
				_, exists := set.keys[key]
				capped = !exists
				continue
			}
			set.keys[key] = struct{}{}
			if len(set.keys) != before {
				if useBlocks {
					allocated := set.appendBlock(key, min(batchRows-row, limit-before))
					blockCapacity += allocated
					if observed && firstCapacity == 0 {
						firstCapacity = allocated
					}
				} else {
					if observed && len(set.order) == cap(set.order) {
						growths++
					}
					set.order = append(set.order, key)
				}
			}
		}
		return nil
	})
	if errors.Is(err, errArrowFixedBudget) {
		return false, nil
	}
	if err != nil || !handled {
		return handled, err
	}
	if capped {
		return false, nil
	}
	c.result = set
	if arm := c.observer; arm != nil {
		arm.batches.Store(int64(batches))
		arm.firstRows.Store(int64(firstRows))
		arm.maxRows.Store(int64(maxRows))
		arm.rawRows.Store(int64(rawRows))
		arm.uniqueRows.Store(int64(set.len()))
		arm.firstCapacity.Store(int64(firstCapacity))
		arm.finalCapacity.Store(int64(cap(set.order) + blockCapacity))
		arm.growths.Store(int64(growths))
		arm.nanoseconds.Store(callbackTime.Nanoseconds())
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.compactFullJoinSetRows.Add(int64(set.len()))
		if c.typedKeys {
			metrics.compactFullJoinTypedPlans.Add(1)
			metrics.compactFullJoinTypedRows.Add(typedRows)
		}
		if len(set.blocks) != 0 {
			metrics.compactFullJoinOrderBlocks.Add(int64(len(set.blocks)))
			metrics.compactFullJoinOrderSlots.Add(int64(blockCapacity))
		}
	}
	return true, nil
}

func (e *executor) compactFullJoinNullSums(ctx context.Context, plan *selectPlan, aggs []*Func) ([]aggGroup, bool, error) {
	jp := plan.meta.join
	if jp == nil || len(jp.items) != 2 || len(jp.merged) != 0 || len(jp.unseen) != 0 ||
		plan.sel.Where != nil || jp.items[0].kind != "" || jp.items[1].kind != "FULL" ||
		len(plan.sel.GroupBy) != 0 || plan.grouping != nil || plan.windowed() || plan.having != nil ||
		len(plan.outerAggs) != 0 || len(aggs) == 0 || len(aggs) > 8 || len(aggregateRepresentativeNeed(plan, aggs)) != 0 {
		return nil, false, nil
	}
	var sets [2]*compactFullJoinSet
	var sides [2]positionalRelation
	for i, item := range jp.items {
		if item.lateral != nil || item.natural || item.isolated || item.comma ||
			len(item.using) != 0 || len(item.scopeRels) != 0 || len(item.extra) != 0 || len(item.pushed) != 0 || item.base.memPos == nil {
			return nil, false, nil
		}
		mem := item.base.memPos
		mem.mu.Lock()
		sets[i] = mem.pairs
		mem.mu.Unlock()
		if sets[i] == nil || len(item.base.Columns) != 2 {
			return nil, false, nil
		}
		for _, col := range item.base.Columns {
			sides[i].names = append(sides[i].names, item.prefix+col.Name)
		}
	}
	terms := conjuncts(jp.items[1].on, nil)
	if len(terms) != 2 || jp.items[0].on != nil {
		return nil, false, nil
	}
	var slots [2][2]int
	for i, term := range terms {
		b, ok := term.(*Binary)
		if !ok || b.Op != "=" || b.nested {
			return nil, false, nil
		}
		l, lok := positionalJoinSlot(jp.items[0], sides[0], b.L)
		r, rok := positionalJoinSlot(jp.items[1], sides[1], b.R)
		if !lok || !rok {
			l, lok = positionalJoinSlot(jp.items[0], sides[0], b.R)
			r, rok = positionalJoinSlot(jp.items[1], sides[1], b.L)
		}
		if !lok || !rok || l.kind != KindInt64 || r.kind != KindInt64 {
			return nil, false, nil
		}
		slots[0][i], slots[1][i] = l.slot, r.slot
	}
	if slots[0][0] == slots[0][1] || slots[1][0] == slots[1][1] {
		return nil, false, nil
	}
	fields := [2]string{sides[0].names[slots[0][0]], sides[1].names[slots[1][0]]}
	types := plan.meta.types()
	masks := make([]uint8, len(aggs))
	for i, agg := range aggs {
		mask, ok := bindFullJoinNullSum(agg, types, fields)
		if !ok {
			return nil, false, nil
		}
		masks[i] = mask
	}
	observer := compactFullJoinObserver(ctx)
	var start time.Time
	if observer != nil {
		start = time.Now()
	}
	counts, err := compactFullJoinCounts(ctx, sets, slots)
	if observer != nil && err == nil {
		observer.compactFullJoinIntersectionNanos.Store(time.Since(start).Nanoseconds())
	}
	if err != nil {
		return nil, true, err
	}
	values := make(map[*Func]Value, len(aggs))
	nonempty := sets[0].len()+sets[1].len() != 0
	for i, agg := range aggs {
		value := nullValue(typeInt64)
		if nonempty {
			value = intValue(typeInt64, counts[masks[i]])
		}
		values[agg] = value
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.compactFullJoinSetHits.Add(1)
	}
	return []aggGroup{{results: values}}, true, nil
}

// Each arm grouped on both join keys, so their strict intersection has
// multiplicity one. A NULL item cannot match but still contributes to the
// non-NULL customer category. NULL customers can never match either side.
func compactFullJoinCounts(ctx context.Context, sets [2]*compactFullJoinSet, slots [2][2]int) ([4]int64, error) {
	var counts [4]int64
	if err := cancelled(ctx); err != nil {
		return counts, err
	}
	probe := 0
	if os.Getenv(compactFullJoinSmallerProbeOption) == "1" && sets[1].len() < sets[0].len() {
		probe = 1
	}
	lookup := sets[1-probe].keys
	// With two distinct slots the mapping is either identity or a swap.
	// Probe orientation is independent of the SQL left and right sides.
	swap := slots[0] != slots[1]
	var nonNullCustomers [2]int64
	var probes int64
	for side, set := range sets {
		doProbe := side == probe
		var flat [1][]compactFixedWindowKey
		start := 0
		for _, block := range set.orderedBlocks(&flat) {
			for i, key := range block {
				if err := fixedJoinCheckpoint(ctx, start+i); err != nil {
					return counts, err
				}
				if key.null(slots[side][0]) {
					counts[3]++
					continue
				}
				nonNullCustomers[side]++
				if !doProbe || key.nulls != 0 {
					continue
				}
				if swap {
					key.values[0], key.values[1] = key.values[1], key.values[0]
				}
				probes++
				if _, found := lookup[key]; found {
					counts[0]++
				}
			}
			start += len(block)
		}
	}
	counts[1] = nonNullCustomers[1] - counts[0]
	counts[2] = nonNullCustomers[0] - counts[0]
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.compactFullJoinHashProbes.Add(probes)
	}
	return counts, nil
}

func bindFullJoinNullSum(agg *Func, types map[string]ColType, fields [2]string) (uint8, bool) {
	if agg.Name != "SUM" || agg.Star || agg.Distinct || agg.Filter != nil ||
		len(agg.OrderBy) != 0 || agg.WithinGroup || len(agg.Args) != 1 {
		return 0, false
	}
	branch, ok := agg.Args[0].(*Case)
	if !ok || branch.Operand != nil || len(branch.Whens) != 1 {
		return 0, false
	}
	when := branch.Whens[0]
	for value, expr := range []Expr{branch.Else, when.Then} {
		v, ok := expr.(*Literal)
		if !ok || v.Unknown || v.V.Null || !v.V.T.Kind.isInteger() || v.V.I != int64(value) {
			return 0, false
		}
	}
	result, err := inferType(agg, types, nil)
	and, ok := when.When.(*Binary)
	if err != nil || result != typeInt64 || !ok || and.Op != "AND" || and.nested {
		return 0, false
	}
	var seen, mask uint8
	for _, term := range []Expr{and.L, and.R} {
		test, ok := term.(*IsNull)
		if !ok || test.field {
			return 0, false
		}
		col, ok := arrowComputeColumn(test.X)
		if !ok {
			return 0, false
		}
		for side, field := range fields {
			if col.Name == field {
				seen |= 1 << side
				if !test.Not {
					mask |= 1 << side
				}
			}
		}
	}
	return mask, seen == 3
}
