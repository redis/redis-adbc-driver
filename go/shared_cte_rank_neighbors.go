// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
	"strings"
)

const sharedCTERankNeighborsOption = "REDIS_SHARED_CTE_RANK_NEIGHBORS"
const sharedCTERankInputLimit = 8192
const sharedCTERankOutputLimit = 16384
const sharedCTERankPartitionWidth = 4

type sharedCTERankColumn struct{ item, slot int }

type sharedCTERankNeighbors struct {
	input     [][]Value
	types     []columnMeta
	output    []sharedCTERankColumn
	partition []int
	rank      int
	offsets   [2]int64
}

// The plain FROM list joins the same completed relation to two of its
// aliases. Only direct column projections and the complete proven join
// predicate are consumed. The equal cardinalities and the first alias's
// edges give the ordinary join its written scan order.
func bindSharedCTERankNeighbors(plan *selectPlan, req scanRequest) *sharedCTERankNeighbors {
	if req.meta == nil || !req.meta.isMem || req.meta.lazy != nil || req.meta.view != nil ||
		req.meta.group != nil || req.meta.sourceKeys != nil || req.where.none || req.where.keys != nil || req.late != nil ||
		plan.windowed() || len(plan.order) != 0 || len(plan.extraNeed) != 0 || len(plan.items) == 0 ||
		len(plan.items) > 12 || plan.hasCorrelated() || plan.hasSetReturning() || plan.sel.Limit != nil ||
		plan.sel.Offset != nil || plan.sel.LimitExpr != nil || plan.sel.OffsetExpr != nil {
		return nil
	}
	jp := req.meta.join
	if jp == nil || len(jp.items) != 3 || len(jp.merged) != 0 || len(jp.unseen) != 0 {
		return nil
	}
	base := jp.items[0].base
	if base == nil || !base.isMem || base.memPos == nil || base.memLen() > sharedCTERankInputLimit ||
		base.join != nil || base.lazy != nil || base.view != nil || base.group != nil ||
		base.sourceKeys != nil || len(base.Columns) == 0 || len(base.Columns) > 16 {
		return nil
	}
	terms := conjuncts(req.where.residual, nil)
	if len(terms) < 4 || len(terms) > 2*(sharedCTERankPartitionWidth+1) {
		return nil
	}
	for _, it := range jp.items {
		if it.base != base || it.on != nil || len(it.pushed) != 0 || it.nullable || it.isolated || it.lateral != nil ||
			it.natural || len(it.using) != 0 || len(it.scopeRels) != 0 ||
			it.kind != "" && it.kind != "INNER" && it.kind != "CROSS" {
			return nil
		}
		for _, extra := range it.extra {
			if !slices.ContainsFunc(terms, func(term Expr) bool { return exprEqual(extra, term) }) {
				return nil
			}
		}
	}
	names, rows, held := base.memPos.positional()
	if !held || len(names) != len(base.Columns) {
		return nil
	}
	slot := func(expr Expr) (sharedCTERankColumn, bool) {
		c, ok := arrowComputeColumn(expr)
		if !ok {
			return sharedCTERankColumn{}, false
		}
		for i, it := range jp.items {
			if name, found := strings.CutPrefix(c.Name, it.prefix); found {
				at := slices.Index(names, name)
				return sharedCTERankColumn{i, at}, at >= 0 && base.Columns[at].Name == name
			}
		}
		return sharedCTERankColumn{}, false
	}
	b := &sharedCTERankNeighbors{input: rows, types: base.Columns, rank: -1}
	var partitions [2][]int
	for _, term := range terms {
		eq, ok := term.(*Binary)
		if !ok || eq.Op != "=" || eq.nested {
			return nil
		}
		hub, rhs := eq.L, eq.R
		left, found := slot(hub)
		if !found || left.item != 0 {
			hub, rhs = rhs, hub
			left, found = slot(hub)
			if !found || left.item != 0 {
				return nil
			}
		}
		if right, direct := slot(rhs); direct {
			if right.item == 0 || right.slot != left.slot || !plainScanText(base.Columns[left.slot].Type) {
				return nil
			}
			part := &partitions[right.item-1]
			if slices.Contains(*part, right.slot) {
				return nil
			}
			*part = append(*part, right.slot)
			continue
		}
		op, valid := rhs.(*Binary)
		if !valid || op.nested || op.Op != "+" && op.Op != "-" {
			return nil
		}
		right, direct := slot(op.L)
		one, literal := op.R.(*Literal)
		if !direct || right.item == 0 || right.slot != left.slot || !literal || one.Unknown ||
			one.V.Null || !one.V.T.Kind.isInteger() || one.V.I != 1 || base.Columns[left.slot].Type != typeInt64 ||
			b.offsets[right.item-1] != 0 || b.rank >= 0 && b.rank != left.slot {
			return nil
		}
		b.rank = left.slot
		b.offsets[right.item-1] = -1
		if op.Op == "-" {
			b.offsets[right.item-1] = 1
		}
	}
	slices.Sort(partitions[0])
	slices.Sort(partitions[1])
	if b.rank < 0 || b.offsets[0] == 0 || b.offsets[0]+b.offsets[1] != 0 ||
		len(partitions[0]) == 0 || len(partitions[0]) > sharedCTERankPartitionWidth ||
		!slices.Equal(partitions[0], partitions[1]) {
		return nil
	}
	b.partition = partitions[0]
	for _, item := range plan.items {
		c, ok := slot(item.expr)
		if !ok || item.typ != base.Columns[c.slot].Type {
			return nil
		}
		b.output = append(b.output, c)
	}
	return b
}

type sharedCTERankKey struct {
	rank int64
	text [sharedCTERankPartitionWidth]string
}

type sharedCTERankChain struct{ first, count int }

func (b *sharedCTERankNeighbors) run(ctx context.Context) ([][]Value, bool, error) {
	keys := make([]sharedCTERankKey, len(b.input))
	buckets := make(map[sharedCTERankKey]sharedCTERankChain, len(b.input))
	next := make([]int, len(b.input))
	for row := len(b.input) - 1; row >= 0; row-- {
		if err := fixedJoinCheckpoint(ctx, row); err != nil {
			return nil, true, err
		}
		values := b.input[row]
		if len(values) != len(b.types) {
			return nil, false, nil
		}
		rank := values[b.rank]
		if rank.Null {
			continue
		}
		// A bounded positive rank makes both written integer additions
		// total. Values outside that proof retain ordinary error behavior.
		if rank.T != typeInt64 || rank.I < 1 || rank.I > int64(len(b.input)) {
			return nil, false, nil
		}
		key := sharedCTERankKey{rank: rank.I}
		for i, slot := range b.partition {
			v := values[slot]
			if v.Null {
				key.rank = 0
				break
			}
			if !plainScanText(v.T) || strings.IndexByte(v.S, 0) >= 0 {
				return nil, false, nil
			}
			key.text[i] = v.S
		}
		if key.rank == 0 {
			continue
		}
		keys[row] = key
		chain := buckets[key]
		next[row] = chain.first
		buckets[key] = sharedCTERankChain{first: row + 1, count: chain.count + 1}
	}
	find := func(key sharedCTERankKey) (sharedCTERankChain, sharedCTERankChain) {
		rank := key.rank
		key.rank = rank + b.offsets[0]
		first := buckets[key]
		key.rank = rank + b.offsets[1]
		return first, buckets[key]
	}
	var count int
	for _, key := range keys {
		if key.rank != 0 {
			l, r := find(key)
			count += l.count * r.count
			if count > sharedCTERankOutputLimit {
				return nil, false, nil
			}
		}
	}
	result := make([][]Value, 0, count)
	out := make([]Value, count*len(b.output))
	for row, key := range keys {
		if err := fixedJoinCheckpoint(ctx, row); err != nil {
			return nil, true, err
		}
		if key.rank == 0 {
			continue
		}
		first, last := find(key)
		if first.first == 0 || last.first == 0 {
			continue
		}
		for l := first.first; l != 0; l = next[l-1] {
			for r := last.first; r != 0; r = next[r-1] {
				at := [3]int{row, l - 1, r - 1}
				resultRow := out[:len(b.output):len(b.output)]
				out = out[len(b.output):]
				for i, col := range b.output {
					resultRow[i] = b.input[at[col.item]][col.slot]
				}
				result = append(result, resultRow)
			}
		}
	}
	return result, true, nil
}

func (e *executor) selectSharedCTERankNeighbors(ctx context.Context, plan *selectPlan, req scanRequest, params []Value) ([][]Value, bool, error) {
	if !arrowProfileOptimization(ctx, sharedCTERankNeighborsOption) || e.outer != nil || e.gpuRequested || e.retained != nil ||
		len(params) != 0 || ctx.Value(retainedAllocationKey{}) != nil {
		return nil, false, nil
	}
	b := bindSharedCTERankNeighbors(plan, req)
	if b == nil {
		return nil, false, nil
	}
	rows, used, err := b.run(ctx)
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); used && err == nil && m != nil {
		m.sharedCTERankNeighborPlans.Add(1)
		m.sharedCTERankNeighborInputRows.Add(int64(len(b.input)))
		m.sharedCTERankNeighborOutputRows.Add(int64(len(rows)))
	}
	return rows, used, err
}
