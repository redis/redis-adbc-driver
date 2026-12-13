// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

// Correlated witness joins can consume a text group and signed key operands
// in place. Each typed key records NULLs separately from zero and empty text.
type arrowWitnessCountKey struct {
	label   string
	numbers [3]int64
	nulls   uint8
}

type arrowWitnessCountRow struct {
	key   arrowWitnessCountKey
	count int64
}

type arrowWitnessCountGroups struct {
	bound     arrowFixedBinding
	positions map[arrowWitnessCountKey]int
	labels    map[string]string
	rows      []arrowWitnessCountRow
}

func (g *arrowWitnessCountGroups) init(bound arrowFixedBinding) bool {
	if len(bound.types) != 1 || len(bound.groups) < 2 || len(bound.groups) > 4 {
		return false
	}
	label := bound.groups[0].Type
	if label.Kind != KindString || label.Alias != "" || label.Fixed || label.Collation != "" {
		return false
	}
	for _, col := range bound.groups[1:] {
		if !col.Type.Kind.isInteger() || col.Type.Alias != "" {
			return false
		}
	}
	g.bound = bound
	g.positions = make(map[arrowWitnessCountKey]int)
	g.labels = make(map[string]string)
	return true
}

func (g *arrowWitnessCountGroups) read(batch arrow.RecordBatch, inputRows int) error {
	columns, err := g.bound.partialColumns(batch, inputRows)
	if err != nil {
		return err
	}
	keys, counts, values := columns.keys, columns.counts, columns.values
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow witness count partial")
	remaining := int64(inputRows)
	overBudget := false
	for row := range int(batch.NumRows()) {
		n := counts[0].Value(row)
		if counts[0].IsNull(row) || !values[0].IsNull(row) || n <= 0 || n > remaining {
			return invalid
		}
		remaining -= n
		var k arrowWitnessCountKey
		for i, key := range keys {
			if key.IsNull(row) {
				k.nulls |= 1 << i
				continue
			}
			if i == 0 {
				raw := key.Value(row)
				if label, found := g.labels[string(raw)]; found {
					k.label = label
				} else if !overBudget {
					k.label = string(raw)
					g.labels[k.label] = k.label
				}
				continue
			}
			v, err := decodeStored(string(key.Value(row)), g.bound.groups[i].Type)
			if err != nil {
				return invalid
			}
			k.numbers[i-1] = v.I
		}
		if overBudget {
			continue
		}
		if i, found := g.positions[k]; found {
			if g.rows[i].count > math.MaxInt64-n {
				return invalid
			}
			g.rows[i].count += n
			continue
		}
		if len(g.rows) >= max(arrowFixedGroupLimit, g.bound.groupLimit) {
			overBudget = true
			continue
		}
		g.positions[k] = len(g.rows)
		g.rows = append(g.rows, arrowWitnessCountRow{k, n})
	}
	if overBudget {
		return errArrowFixedBudget
	}
	return nil
}

func (g *arrowWitnessCountGroups) valueAt(k arrowWitnessCountKey, column int) Value {
	t := g.bound.groups[column].Type
	if k.nulls&(1<<column) != 0 {
		return nullValue(t)
	}
	if column == 0 {
		return Value{T: t, S: k.label}
	}
	return intValue(t, k.numbers[column-1])
}

func (g *arrowWitnessCountGroups) value(row int, name string) Value {
	for col, group := range g.bound.groups {
		if group.Name == name {
			return g.valueAt(g.rows[row].key, col)
		}
	}
	return Value{}
}

func (g *arrowWitnessCountGroups) materialize(agg *Func) []aggGroup {
	states := make([]aggGroup, 0, len(g.rows))
	for _, row := range g.rows {
		rep := make(map[string]Value, len(g.bound.groups))
		for i, col := range g.bound.groups {
			rep[col.Name] = g.valueAt(row.key, i)
		}
		states = append(states, aggGroup{rep: rep, results: map[*Func]Value{agg: intValue(typeInt64, row.count)}})
	}
	return states
}

func (g *arrowWitnessCountGroups) finish(ctx context.Context, env *evalEnv, residual Expr, agg *Func) ([]aggGroup, int64, error) {
	type label struct {
		text string
		null bool
	}
	// The witness input row exists only during evaluation. Collect output
	// representatives once per surviving label in first-seen order.
	rowValues := make(map[string]Value, len(g.bound.groups))
	positions := make(map[label]int)
	final := make([]aggGroup, 0)
	var represented int64
	for _, row := range g.rows {
		if err := cancelled(ctx); err != nil {
			return nil, 0, err
		}
		if represented > math.MaxInt64-row.count {
			return nil, 0, errorf(adbc.StatusInvalidData, "invalid Arrow witness outer multiplicity")
		}
		represented += row.count
		for i, col := range g.bound.groups[1:] {
			rowValues[col.Name] = g.valueAt(row.key, i+1)
		}
		env.row = rowValues
		selected, err := env.eval(residual)
		if err != nil {
			return nil, 0, invalidArg(err)
		}
		if matches, valid := truthy(selected); !valid || !matches {
			continue
		}
		k := label{row.key.label, row.key.nulls&1 != 0}
		if i, found := positions[k]; found {
			results := final[i].results
			results[agg] = intValue(typeInt64, results[agg].I+row.count)
			continue
		}
		positions[k] = len(final)
		group := g.bound.groups[0].Name
		final = append(final, aggGroup{
			rep:     map[string]Value{group: g.valueAt(row.key, 0)},
			results: map[*Func]Value{agg: intValue(typeInt64, row.count)},
		})
	}
	return final, represented, nil
}
