// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
)

// A pure projection over a two-way FULL JOIN can read its completed arms by
// ordinal. The join and prefix window still see every matching and padded row.
type fullJoinProjection struct {
	source *positionalFullJoinSource
	fields []fullProjectionField
}

type fullProjectionColumn struct {
	side, slot int
	typ        ColType
}

type fullProjectionField struct {
	first, fallback fullProjectionColumn // fallback has slot -1 for a direct column
}

func bindFullJoinProjection(plan *selectPlan) (*fullJoinProjection, bool) {
	if plan.meta == nil {
		return nil, false
	}
	jp, sel := plan.meta.join, plan.sel
	if jp == nil || sel.Where != nil || sel.Limit != nil || sel.Offset != nil ||
		plan.aggregate || plan.distinct || plan.windowed() || plan.grouping != nil || plan.having != nil ||
		plan.setop != nil || plan.noRows || len(plan.order) != 0 || len(plan.outerAggs) != 0 || len(plan.extraNeed) != 0 {
		return nil, false
	}
	source := bindPositionalFullJoin(jp, true)
	if source == nil {
		return nil, false
	}
	p := &fullJoinProjection{source: source, fields: make([]fullProjectionField, len(plan.items))}
	columns := make(map[string]fullProjectionColumn)
	for side, input := range source.sides {
		for slot, name := range input.names {
			if col, ok := plan.meta.column(name); ok {
				columns[name] = fullProjectionColumn{side: side, slot: slot, typ: col.Type}
			}
		}
	}
	column := func(expr Expr) (fullProjectionColumn, bool) {
		name, direct := orderedPrefixColumn(expr)
		c, found := columns[name]
		return c, direct && found
	}
	for i, item := range plan.items {
		field := fullProjectionField{fallback: fullProjectionColumn{slot: -1}}
		col, ok := column(item.expr)
		if !ok {
			choose, isCase := item.expr.(*Case)
			if !isCase || choose.Operand != nil || len(choose.Whens) != 1 {
				return nil, false
			}
			when := choose.Whens[0]
			test, isNull := when.When.(*IsNull)
			if !isNull || !test.Not {
				return nil, false
			}
			key, testsKey := column(test.X)
			col, ok = column(when.Then)
			other, hasOther := column(choose.Else)
			if !testsKey || !ok || !hasOther || key != col || !p.sameKey(col, other) {
				return nil, false
			}
			field.fallback = other
		}
		if col.typ != item.typ || !orderedPrefixType(col.typ, true) {
			return nil, false
		}
		field.first = col
		p.fields[i] = field
	}
	return p, true
}

func (p *fullJoinProjection) sameKey(left, right fullProjectionColumn) bool {
	if left.side != 0 || right.side != 1 || left.typ != right.typ || !orderedPrefixType(left.typ, false) {
		return false
	}
	for i, col := range p.source.keys[0] {
		if col.slot == left.slot && p.source.keys[1][i].slot == right.slot {
			return true
		}
	}
	return false
}

type fullJoinOrdinals struct {
	sides  [2]positionalRelation
	arms   [2]*compactArmReader
	fields []fullProjectionField
	pairs  []positionalJoinPair
}

func (j *fullJoinOrdinals) value(pair, slot int) Value {
	field := j.fields[slot]
	v := j.column(j.pairs[pair], field.first)
	if v.Null && field.fallback.slot >= 0 {
		return j.column(j.pairs[pair], field.fallback)
	}
	return v
}

func fullProjectionRow(pair positionalJoinPair, side int) int {
	if side == 0 {
		return pair.left
	}
	return pair.right
}

func (j *fullJoinOrdinals) column(pair positionalJoinPair, col fullProjectionColumn) Value {
	row := fullProjectionRow(pair, col.side)
	if row < 0 {
		return nullValue(col.typ)
	}
	input := j.sides[col.side]
	if input.compact != nil {
		return input.compact.keyAt(row, col.slot)
	}
	return input.rows[row][col.slot]
}

// Only SELECT fields can read a measure. Partition and sort keys use value.
func (j *fullJoinOrdinals) projectedValue(ctx context.Context, pair, slot int) (Value, error) {
	col := j.fields[slot].first
	arm := j.arms[col.side]
	if arm != nil && arm.source.layout.output[col.slot] == 2 {
		row := fullProjectionRow(j.pairs[pair], col.side)
		if row < 0 {
			return nullValue(col.typ), nil
		}
		return arm.sum(ctx, row)
	}
	return j.value(pair, slot), nil
}

func (p *fullJoinProjection) ordinals(ctx context.Context) (*fullJoinOrdinals, error) {
	j := &fullJoinOrdinals{fields: p.fields, sides: p.source.sides}
	// Validate the projected physical columns before exposing any output.
	// Padding is typed by the bound layout, while the shared pair builder
	// checks the comparison keys and NULL matching.
	var columns [2][]fullProjectionColumn
	for _, field := range p.fields {
		col := field.first
		columns[col.side] = append(columns[col.side], col)
		if col = field.fallback; col.slot >= 0 {
			columns[col.side] = append(columns[col.side], col)
		}
	}
	for side, input := range j.sides {
		if input.compact != nil {
			reader, err := newCompactArmReader(ctx, input.compact)
			if err != nil {
				return nil, err
			}
			j.arms[side] = reader
			continue
		}
		for i, row := range input.rows {
			if err := fixedJoinCheckpoint(ctx, i); err != nil {
				return nil, err
			}
			for _, col := range columns[side] {
				if !prefixOrderedValue(row, col.slot, col.typ) {
					return nil, nil
				}
			}
		}
	}
	pairs, err := p.source.pairs(ctx)
	if err != nil || pairs == nil {
		return nil, err
	}
	j.pairs = pairs
	return j, nil
}
