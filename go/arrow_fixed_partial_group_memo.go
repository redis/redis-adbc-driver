// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"strings"

	"github.com/apache/arrow-go/v18/arrow/array"
)

const (
	arrowPartialGroupMemoColumns = 8
	arrowPartialGroupMemoEntries = 4096
	arrowPartialGroupMemoBytes   = 2 << 20
	arrowPartialGroupMemoTuple   = 1024
)

// Index one fully validated tuple per integer key. The index is only a hint
// because SQL can group different descriptions under the same integer key.
// On a miss the exact typed merge still establishes the representative.
type arrowFixedPartialGroupMemo[T any] struct {
	keySlot int
	entries map[string]arrowFixedPartialGroupTuple[T]
	bytes   int
	hits    int64
}

type arrowFixedPartialGroupTuple[T any] struct {
	group   T
	payload string
	ends    [arrowPartialGroupMemoColumns]uint16
	nulls   uint8
}

func (b arrowFixedBinding) partialGroupMemo() *arrowFixedPartialGroupMemo[[]*accumulator] {
	return newArrowFixedPartialGroupMemo[[]*accumulator](b)
}

func newArrowFixedPartialGroupMemo[T any](b arrowFixedBinding) *arrowFixedPartialGroupMemo[T] {
	if !b.memoPartialGroups || len(b.groups) < 4 || len(b.groups) > arrowPartialGroupMemoColumns {
		return nil
	}
	keySlot, hasText := -1, false
	for i, group := range b.groups {
		if keySlot < 0 && group.Type.Kind.isInteger() {
			keySlot = i
		}
		hasText = hasText || group.Type.Kind == KindString
	}
	if keySlot < 0 || !hasText {
		return nil
	}
	return &arrowFixedPartialGroupMemo[T]{keySlot: keySlot, entries: make(map[string]arrowFixedPartialGroupTuple[T])}
}

func (m *arrowFixedPartialGroupMemo[T]) lookup(columns []*array.Binary, row int) (T, bool) {
	var missing T
	anchor := columns[m.keySlot]
	if anchor.IsNull(row) {
		return missing, false
	}
	tuple, ok := m.entries[string(anchor.Value(row))]
	if !ok {
		return missing, false
	}
	start := uint16(0)
	for i, column := range columns {
		end := tuple.ends[i]
		null := column.IsNull(row)
		if null != (tuple.nulls&(1<<i) != 0) || !null && string(column.Value(row)) != tuple.payload[start:end] {
			return missing, false
		}
		start = end
	}
	m.hits++
	return tuple.group, true
}

func (m *arrowFixedPartialGroupMemo[T]) remember(columns []*array.Binary, row int, group T) {
	anchor := columns[m.keySlot]
	if anchor.IsNull(row) || len(m.entries) >= arrowPartialGroupMemoEntries {
		return
	}
	key := anchor.Value(row)
	// Canonical integer encodings never need more than 20 bytes. Longer
	// representations remain eligible for the existing typed merge alone.
	if len(key) == 0 || len(key) > 20 {
		return
	}
	if _, exists := m.entries[string(key)]; exists {
		return
	}
	tuple := arrowFixedPartialGroupTuple[T]{group: group}
	var size int
	for i, column := range columns {
		if column.IsNull(row) {
			tuple.nulls |= 1 << i
		} else {
			size += len(column.Value(row))
		}
		if size > arrowPartialGroupMemoTuple || m.bytes+size+len(key) > arrowPartialGroupMemoBytes {
			return
		}
		tuple.ends[i] = uint16(size)
	}
	// Own these bytes so a prepared wave can release its Arrow batch.
	var payload strings.Builder
	payload.Grow(size)
	for _, column := range columns {
		if !column.IsNull(row) {
			payload.Write(column.Value(row))
		}
	}
	tuple.payload = payload.String()
	m.entries[string(key)] = tuple
	m.bytes += size + len(key)
}
