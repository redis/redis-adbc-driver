// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/big"
	"slices"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

type managedArrowGroup struct {
	key          Value
	count, valid int64
	sum          big.Int
}

// The first decimal lane handles exact integer-quantity times decimal-price,
// with one projected integer grouping key and optional COUNT(*).
func (e *executor) managedArrowGroupAggregate(ctx context.Context, plan *selectPlan, p *arrowSegmentProjection, aggs []*Func, params []Value, lo, hi int64) ([]aggGroup, bool, error) {
	m := plan.meta
	if len(plan.sel.GroupBy) != 1 || plan.sel.GroupingSets != nil || p.Group == "" || p.Price == "" {
		return nil, false, nil
	}
	group, ok := arrowFixedColumn(m, plan.sel.GroupBy[0])
	if !ok || !group.Type.Kind.isInteger() || group.field() != p.Group {
		return nil, false, nil
	}
	var sumCalls int
	for _, f := range aggs {
		if f.Filter != nil || f.Distinct || len(f.OrderBy) != 0 || f.WithinGroup {
			return nil, false, nil
		}
		if f.Name == "COUNT" && f.Star {
			continue
		}
		if f.Name != "SUM" || len(f.Args) != 1 {
			return nil, false, nil
		}
		mul, ok := f.Args[0].(*Binary)
		if !ok || mul.Op != "*" || mul.nested {
			return nil, false, nil
		}
		left, lOK := arrowFixedColumn(m, mul.L)
		right, rOK := arrowFixedColumn(m, mul.R)
		if !lOK || !rOK {
			return nil, false, nil
		}
		if left.field() == p.Price {
			left, right = right, left
		}
		if left.field() != p.Value || !left.Type.Kind.isInteger() || right.field() != p.Price ||
			right.Type.Kind != KindDecimal || right.Type.Scale != p.PriceScale {
			return nil, false, nil
		}
		sumCalls++
	}
	if sumCalls == 0 {
		return nil, false, nil
	}
	selected, err := p.overlappingPages(*m.SnapshotRows, lo, hi)
	if err != nil {
		return nil, true, err
	}
	e.diagnostics.setPhase("managed_arrow_segment_group_aggregate")
	groups := map[string]*managedArrowGroup{}
	invalid := errorf(adbc.StatusInvalidData, "invalid managed Arrow grouped partial")
	for start := 0; start < len(selected); start += 4 {
		batch := selected[start:min(start+4, len(selected))]
		pipe := e.store.redis(ctx).Pipeline()
		cmds := make([]*goredis.Cmd, 0, len(batch))
		for _, i := range batch {
			cmds = append(cmds, pipe.Do(ctx, "ARROW.SEGMENT.GROUPSUM", arrowSegmentKey(m.prefix(), i),
				p.Filter, p.Value, p.Group, p.Price, lo, hi))
		}
		if _, err := pipe.Exec(ctx); err != nil {
			if err.Error() == "ERR Arrow segment fixed-point budget exceeded" || automaticSegmentDenied(ctx, err) {
				return nil, false, nil
			}
			return nil, true, arrowHashReadError(ctx, "ARROW.SEGMENT.GROUPSUM", err)
		}
		for i, cmd := range cmds {
			out, err := cmd.Slice()
			if err != nil || len(out) != 2 || out[0] != int64(p.Pages[batch[i]].Rows) {
				return nil, true, invalid
			}
			part, ok := out[1].([]any)
			if !ok {
				return nil, true, invalid
			}
			var emitted int64
			for _, raw := range part {
				row, ok := raw.([]any)
				if !ok || len(row) != 4 {
					return nil, true, invalid
				}
				key := nullValue(group.Type)
				if row[0] != nil {
					n, ok := row[0].(int64)
					if !ok {
						return nil, true, invalid
					}
					key = intValue(group.Type, n)
				}
				n, nOK := row[1].(int64)
				nn, nnOK := row[2].(int64)
				if !nOK || !nnOK || nn < 0 || n < 1 || n < nn || n > int64(p.Pages[batch[i]].Rows)-emitted || (nn == 0) != (row[3] == nil) {
					return nil, true, invalid
				}
				emitted += n
				keyString := rowKey([]Value{key})
				g := groups[keyString]
				if g == nil {
					g = &managedArrowGroup{key: key}
					groups[keyString] = g
				}
				g.count += n
				g.valid += nn
				if nn > 0 {
					text, ok := row[3].(string)
					var partial big.Int
					if _, valid := partial.SetString(text, 10); !ok || !valid || len(text) > 40 {
						return nil, true, invalid
					}
					g.sum.Add(&g.sum, &partial)
				}
			}
		}
		if len(groups) > 4096 {
			return nil, false, nil
		}
	}
	if err := snapshotOf(ctx).pin.valid(ctx); err != nil {
		return nil, true, err
	}
	if mtr, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		mtr.managedSegmentPages.Add(int64(len(selected)))
		mtr.managedSegmentSkipped.Add(int64(len(p.Pages) - len(selected)))
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]aggGroup, 0, len(keys))
	env := e.newEnv(ctx, m.types(), params)
	for _, k := range keys {
		g := groups[k]
		results := make(map[*Func]Value, len(aggs))
		for _, f := range aggs {
			if f.Name == "COUNT" {
				results[f] = intValue(typeInt64, g.count)
				continue
			}
			typ, err := inferType(f, m.types(), nil)
			if err != nil {
				return nil, true, err
			}
			acc := newAccumulator(f)
			if g.valid > 0 {
				acc.count = g.valid
				acc.sum.add(decimalValue(&g.sum, 38, p.PriceScale))
			}
			v, err := acc.result(env, typ)
			if err != nil {
				return nil, true, err
			}
			results[f] = v
		}
		out = append(out, aggGroup{rep: map[string]Value{group.Name: g.key}, results: results})
	}
	return out, true, nil
}
