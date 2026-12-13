// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

func (e *executor) bindCompactPrefixArms(sel *SelectStmt) [2]*CTE {
	var arms [2]*CTE
	if len(sel.With) != 0 || sel.Where != nil || len(sel.Joins) != 1 ||
		sel.Joins[0].Kind != "FULL" || sel.FromLateral || sel.Joins[0].Lateral {
		return arms
	}
	for side, table := range [2]*TableName{sel.From, sel.Joins[0].Table} {
		if table == nil || table.Schema != "" || table.Catalog != "" {
			return [2]*CTE{}
		}
		def, _ := e.lookupCTE(table.Name)
		if def == nil || !e.cteAllowsFacts(def) {
			return [2]*CTE{}
		}
		arms[side] = def
	}
	if arms[0] == arms[1] {
		return [2]*CTE{}
	}
	return arms
}

func (r *compactWindowGroupResult) keyAt(row, slot int) Value {
	key := r.groups[row].key
	i := r.layout.output[slot]
	if key.null(i) {
		return nullValue(r.layout.keys[i].Type)
	}
	return intValue(r.layout.keys[i].Type, key.values[i])
}

// Each arm's sums retain that arm's exact input, partitioning and order.
// FULL join fanout can ask for the same prefix repeatedly, so remember a
// partition's completed values and map each original ordinal to its slot.
type compactArmReader struct {
	source *compactWindowGroupResult
	order  compactWindowPartitions
	slots  []int
	prefix [][]Value
	rows   int64
	wide   int64
}

func newCompactArmReader(ctx context.Context, arm *compactWindowGroupResult) (*compactArmReader, error) {
	order, err := arm.layout.partitions(ctx, arm.groups)
	if err != nil {
		return nil, err
	}
	return &compactArmReader{
		source: arm, order: order, slots: make([]int, len(arm.groups)),
		prefix: make([][]Value, len(order.starts)-1),
	}, nil
}

func (r *compactArmReader) sum(ctx context.Context, row int) (Value, error) {
	part := r.order.membership[row]
	values := r.prefix[part]
	if values == nil {
		group := r.source
		positions := r.order.positions[r.order.starts[part]:r.order.starts[part+1]]
		if err := group.layout.sortPartition(ctx, positions, group.groups); err != nil {
			return Value{}, err
		}
		values = make([]Value, len(positions))
		var running compactFixedCoefficient
		for i, row := range positions {
			if err := fixedJoinCheckpoint(ctx, i); err != nil {
				return Value{}, err
			}
			r.slots[row] = i
			running.merge(&group.groups[row].sum)
			if running.wide != nil {
				r.wide++
			}
			values[i] = running.value(group.layout.result)
		}
		r.prefix[part] = values
		r.rows += int64(len(values))
	}
	return values[r.slots[row]], nil
}
