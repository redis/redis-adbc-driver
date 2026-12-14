// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

type rollupInternKey [8]uint32
type rollupInternCell struct {
	text   string
	number int64
	null   bool
}
type rollupKeyInterner struct {
	types  []ColType
	values []map[rollupInternCell]uint32
	limit  int
}

func newRollupKeyInterner(types []ColType) *rollupKeyInterner {
	if len(types) > 8 || !arrowReadOptimizationEnabled("REDIS_ROLLUP_INTERNED_KEYS") {
		return nil
	}
	p := &rollupKeyInterner{types: types, values: make([]map[rollupInternCell]uint32, len(types)), limit: 65536}
	for i, typ := range types {
		if typ.Alias != "" || typ.Collation != "" || !(typ.Kind.isInteger() || typ.Kind == KindBool || typ.Kind == KindDate || typ.Kind == KindString || typ.Kind == KindBinary) {
			return nil
		}
		p.values[i] = map[rollupInternCell]uint32{}
	}
	return p
}

func (p *rollupKeyInterner) key(values []Value) (rollupInternKey, bool) {
	var out rollupInternKey
	if len(values) != len(p.types) {
		return out, false
	}
	for i, value := range values {
		cell := rollupInternCell{null: value.Null}
		if !value.Null {
			typ := p.types[i]
			if value.T != typ {
				return out, false
			}
			if typ.Kind == KindString || typ.Kind == KindBinary {
				cell.text = value.S
				if typ.Fixed {
					cell.text = trimPadding(cell.text)
				}
			} else {
				cell.number = value.I
			}
		}
		id := p.values[i][cell]
		if id == 0 {
			if len(p.values[i]) >= p.limit {
				return out, false
			}
			id = uint32(len(p.values[i]) + 1)
			p.values[i][cell] = id
		}
		out[i] = id
	}
	return out, true
}

func (k rollupInternKey) prefix(length int) rollupInternKey {
	clear(k[length:])
	return k
}

// Native leaf groups contain exact SQL keys but no local dictionary IDs.
// Assign IDs using the same interner as raw rows before merging any prefix.
// If any key is unsupported, the ordinary finisher ignores all assigned IDs.
func internNativeRollupGroups(ctx context.Context, gp *groupingPlan, groups []*rollupGroup) bool {
	if len(groups) == 0 || len(groups) > 64*1024 {
		return false
	}
	types := make([]ColType, len(gp.slots))
	for i, slot := range gp.slots {
		types[i] = slot.typ
	}
	interner := newRollupKeyInterner(types)
	if interner == nil {
		return false
	}
	for _, group := range groups {
		if cancelled(ctx) != nil {
			return false
		}
		key, ok := interner.key(group.keys)
		if !ok {
			return false
		}
		group.interned = key
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.rollupNativeInternedGroups.Add(int64(len(groups)))
	}
	return true
}
