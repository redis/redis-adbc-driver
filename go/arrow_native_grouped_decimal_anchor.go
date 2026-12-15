// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
)

const nativeGroupedDecimalAnchorOption = "REDIS_ARROW_NATIVE_GROUPED_DECIMAL_ANCHOR"
const nativeGroupedDecimalAnchorSpillLimit = 64

type nativeGroupedDecimalGroupIndex struct {
	columns []columnMeta
	anchor  int
	direct  map[nativeTypedSumKey]int
	rows    map[string]int
	scratch []Value

	anchorLookups  int64
	spillBuckets   int64
	rowKeyFallback bool
}

type nativeGroupedDecimalGroupKey struct {
	anchor nativeTypedSumKey
	row    string
	typed  bool
}

func newNativeGroupedDecimalGroupIndex(ctx context.Context, bound arrowFixedBinding) nativeGroupedDecimalGroupIndex {
	index := nativeGroupedDecimalGroupIndex{columns: bound.groups}
	if bound.memoPartialGroups && arrowProfileOptimization(ctx, nativeGroupedDecimalAnchorOption) {
		anchor := -1
		names := make(map[string]bool, len(bound.groups))
		for i, col := range bound.groups {
			typ := col.Type
			if names[col.Name] || typ.Alias != "" ||
				!typ.Kind.isInteger() && typ.Kind != KindDecimal && !plainScanText(typ) {
				return index
			}
			names[col.Name] = true
			if anchor < 0 && typ.Kind.isInteger() {
				anchor = i
			}
		}
		if anchor >= 0 {
			index.anchor = anchor
			index.direct = make(map[nativeTypedSumKey]int)
			index.scratch = make([]Value, len(bound.groups))
		}
	}
	return index
}

// The fixed decoder supplies the same bound SQL type and decimal scale for
// every value in a column. These comparisons match rowKey for those types.
func sameNativeGroupedDecimalKey(columns []columnMeta, rep map[string]Value, values []Value) bool {
	for i, col := range columns {
		a, b := rep[col.Name], values[i]
		if a.Null != b.Null {
			return false
		}
		if a.Null {
			continue
		}
		switch col.Type.Kind {
		case KindString:
			if a.S != b.S {
				return false
			}
		case KindDecimal:
			if a.D.Cmp(b.D) != 0 {
				return false
			}
		default:
			if a.I != b.I {
				return false
			}
		}
	}
	return true
}

func (idx *nativeGroupedDecimalGroupIndex) representativeKey(rep map[string]Value) string {
	for i, col := range idx.columns {
		idx.scratch[i] = rep[col.Name]
	}
	return rowKey(idx.scratch)
}

func (idx *nativeGroupedDecimalGroupIndex) useRowKeys(groups []nativeGroupedDecimalSumGroup) {
	idx.direct = nil
	idx.rows = make(map[string]int, len(groups))
	idx.rowKeyFallback = true
	for i, group := range groups {
		idx.rows[idx.representativeKey(group.rep)] = i
	}
}

func (idx *nativeGroupedDecimalGroupIndex) find(values []Value, groups []nativeGroupedDecimalSumGroup) (nativeGroupedDecimalGroupKey, int, bool) {
	if idx.direct != nil {
		anchor := values[idx.anchor]
		key := nativeTypedSumKey{null: anchor.Null}
		if !anchor.Null {
			key.key = anchor.I
		}
		id, found := idx.direct[key]
		if !found || id >= 0 && sameNativeGroupedDecimalKey(idx.columns, groups[id].rep, values) {
			idx.anchorLookups++
			return nativeGroupedDecimalGroupKey{anchor: key, typed: true}, id, found
		}
		// A different tuple under the same anchor keeps its own group.
		// Each spill keeps the original key and ordinal, and further lookups
		// in that bucket take the established serialized path.
		if id >= 0 {
			if len(idx.rows)+2 > nativeGroupedDecimalAnchorSpillLimit {
				idx.useRowKeys(groups)
			} else {
				idx.add(nativeGroupedDecimalGroupKey{row: idx.representativeKey(groups[id].rep)}, id)
				idx.direct[key] = -1
				idx.spillBuckets++
			}
		}
	}
	key := nativeGroupedDecimalGroupKey{row: rowKey(values)}
	id, found := idx.rows[key.row]
	if !found && idx.direct != nil && len(idx.rows) >= nativeGroupedDecimalAnchorSpillLimit {
		idx.useRowKeys(groups)
	}
	return key, id, found
}

func (idx *nativeGroupedDecimalGroupIndex) add(key nativeGroupedDecimalGroupKey, id int) {
	if key.typed {
		idx.direct[key.anchor] = id
		return
	}
	if idx.rows == nil {
		idx.rows = make(map[string]int)
	}
	idx.rows[key.row] = id
}
