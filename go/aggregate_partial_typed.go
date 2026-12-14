// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/big"
	"strconv"
)

// Partial states keep exact, unrounded sums. The existing external merge owns
// final SQL result conversion; only flushes cross its string encoding boundary.
type typedPartialValue struct {
	n     int64
	sum   big.Int
	scale int32
	best  Value
}

func (a *typedPartialValue) add(v Value, f *Func) {
	if v.Null {
		return
	}
	a.n++
	if f.Name != "SUM" && f.Name != "AVG" {
		if a.n == 1 {
			a.best = v
		} else if cmp, _ := compareValues(v, a.best); f.Name == "MIN" && cmp < 0 || f.Name == "MAX" && cmp > 0 {
			a.best = v
		}
		return
	}
	var integer big.Int
	x, scale := &integer, int32(0)
	if v.T.Kind == KindDecimal {
		x, scale = v.D, v.T.Scale
	} else {
		integer.SetInt64(v.I)
	}
	if scale > a.scale {
		a.sum.Mul(&a.sum, pow10(scale-a.scale))
		a.scale = scale
	}
	if scale < a.scale {
		integer.Mul(x, pow10(a.scale-scale))
		x = &integer
	}
	a.sum.Add(&a.sum, x)
}

type typedPartialGroup struct {
	rep    []Value
	count  int64
	values []typedPartialValue
}

type typedPartialGroups struct {
	plan     *tupleAggregatePlan
	env      *evalEnv
	groups   map[string]*typedPartialGroup
	order    []string
	limit    int
	bytes    int
	maxBytes int
	// A single reusable evaluation row replaces a map allocation per input.
	row    map[string]Value
	inputs *partialExpressions
	// Group values live only until rowKey copies their encoding. Keep scratch
	// local to this combiner: plans can be shared by concurrent partitions.
	groupValues []Value
}

func newTypedPartialGroups(p *tupleAggregatePlan, env *evalEnv, limit int) *typedPartialGroups {
	return &typedPartialGroups{plan: p, env: env, groups: map[string]*typedPartialGroup{},
		limit: max(1, limit), maxBytes: spillBufferBytes, row: make(map[string]Value, len(p.cols)), inputs: compilePartialExpressions(p, env.types),
		groupValues: make([]Value, 0, len(p.groupExprs))}
}

func partialValueBytes(v Value) int {
	n := 160 + len(v.S)
	if v.D != nil {
		n += len(v.D.Bits()) * 8
	}
	return n
}

func (c *typedPartialGroups) add(ctx context.Context, vals []Value, visit func(spillTuple) error) error {
	if err := cancelled(ctx); err != nil {
		return err
	}
	p := c.plan
	for i, col := range p.cols {
		c.row[col.Name] = vals[i]
	}
	c.env.row = c.row
	keys, err := p.groupValuesInto(c.env, c.groupValues[:0])
	c.groupValues = keys
	if err != nil {
		clear(c.groupValues)
		c.groupValues = c.groupValues[:0]
		return err
	}
	key := rowKey(keys)
	// Neither the encoded key nor group state borrows these slots. Release
	// strings/decimals/records before flush can evaluate another representative.
	clear(c.groupValues)
	c.groupValues = c.groupValues[:0]
	g := c.groups[key]
	if g == nil {
		if len(c.groups) >= c.limit || c.bytes >= c.maxBytes {
			if err := c.flush(ctx, visit); err != nil {
				return err
			}
			c.env.row = c.row
		}
		g = &typedPartialGroup{rep: append([]Value(nil), vals...), values: make([]typedPartialValue, len(p.functions))}
		c.groups[key] = g
		c.order = append(c.order, key)
		c.bytes += 64 + len(key) + len(g.values)*256
		for _, v := range vals {
			c.bytes += partialValueBytes(v)
		}
	}
	g.count++
	c.inputs.nextRow()
	for i, f := range p.functions {
		if f.Star {
			continue
		}
		var v Value
		if p.args[i] >= 0 {
			v = vals[p.args[i]]
		} else if c.inputs.roots[i] >= 0 {
			v, err = c.inputs.value(c.inputs.roots[i], vals)
			if err != nil {
				return invalidArg(err)
			}
		} else {
			v, err = c.env.eval(p.argExprs[i])
			if err != nil {
				return invalidArg(err)
			}
		}
		a := &g.values[i]
		before := len(a.sum.Bits())*8 + partialValueBytes(a.best)
		a.add(v, f)
		c.bytes += len(a.sum.Bits())*8 + partialValueBytes(a.best) - before
	}
	// One oversized input may exceed the byte target, but is never retained
	// alongside another group. State is bounded by input width plus this target.
	if c.bytes >= c.maxBytes {
		return c.flush(ctx, visit)
	}
	return nil
}

func (c *typedPartialGroups) flush(ctx context.Context, visit func(spillTuple) error) error {
	for _, key := range c.order {
		if err := cancelled(ctx); err != nil {
			return err
		}
		g := c.groups[key]
		// Retain the established representative/key encoding and merge format.
		// All expressions have already been evaluated in their original order.
		row, err := c.plan.tuple(c.env, g.rep, 1)
		if err != nil {
			return err
		}
		row.count = g.count
		offset := len(c.plan.cols)
		for i, f := range c.plan.functions {
			if f.Star {
				continue
			}
			a := &g.values[i]
			row.raw[offset] = strconv.FormatInt(a.n, 10)
			switch {
			case c.plan.decimalSum(i):
				row.raw[offset+1] = decimalPartial(&a.sum, a.scale)
			case f.Name == "SUM" || f.Name == "AVG":
				row.raw[offset+1] = a.sum.String()
			case a.n > 0:
				row.raw[offset+1] = encodeStored(a.best)
			}
			offset += 2
		}
		if err := visit(row); err != nil {
			return err
		}
		delete(c.groups, key)
	}
	clear(c.order)
	c.order = c.order[:0]
	c.bytes = 0
	return nil
}

// Prefer an existing positional scan, retaining whole-page fallback when its
// proof does not apply. HASH commands, snapshots and visibility are unchanged.
func (e *executor) scanTypedPartialGroups(ctx context.Context, req scanRequest, params []Value, p *tupleAggregatePlan, env *evalEnv, visit func(spillTuple) error) error {
	c := newTypedPartialGroups(p, env, flexPartitionGroups)
	defer c.inputs.close()
	items := make([]planItem, len(p.cols))
	for i, col := range p.cols {
		items[i] = planItem{expr: &ColumnRef{Name: col.Name}}
	}
	emit := func(row spillTuple) error {
		if e.aggregateMetrics != nil {
			e.aggregateMetrics.tuples.Add(1)
			for i, col := range p.cols {
				if !row.null[i] {
					e.aggregateMetrics.valueBytes.Add(int64(len(col.field()) + len(row.raw[i])))
				}
			}
		}
		return visit(row)
	}
	consume := func(vals []Value) error {
		return c.add(ctx, vals, emit)
	}
	// Keep managed residuals on the established page path: binding a predicate
	// could change decode/error order. Parallel expression errors still retain
	// partitionedAggregate's deterministic serial replay.
	handled, err := e.scanAggregateProjection(ctx, req, params, items, consume)
	if err != nil {
		return err
	}
	if !handled {
		vals := make([]Value, len(p.cols))
		err = e.scanPages(ctx, req, params, func(rows []map[string]Value) error {
			for _, row := range rows {
				for i, col := range p.cols {
					v, ok := row[col.Name]
					if !ok {
						v = nullValue(col.Type)
					}
					vals[i] = v
				}
				if err := consume(vals); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err != nil {
		return err
	}
	return c.flush(ctx, emit)
}
