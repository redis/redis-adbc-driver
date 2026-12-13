// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

type windowRadixEntry struct {
	key uint64
	row int
}

// The shared window allocation allowance covers two scratch slices of at
// most 16 bytes per input row. Cap scratch at 8 MiB for one partition.
const (
	windowRadixMinRows = 1024
	windowRadixMaxRows = 262144
)

func (ws *windowSet) sortRadixPartition(ctx context.Context, start, end int) (bool, error) {
	rows := ws.perm[start:end]
	if ws.no != 1 || len(rows) < windowRadixMinRows || len(rows) > windowRadixMaxRows {
		return false, nil
	}
	var domain Kind
	nonNull := 0
	for i, row := range rows {
		if i&1023 == 0 {
			if err := cancelled(ctx); err != nil {
				return false, err
			}
		}
		v := ws.okeys[row]
		if v.Null {
			continue
		}
		kind := v.T.Kind
		if v.T.Alias == "uuid" || (!kind.isInteger() && kind != KindDate) {
			return false, nil
		}
		if kind.isInteger() {
			kind = KindInt64
		}
		if nonNull != 0 && kind != domain {
			return false, nil
		}
		domain = kind
		nonNull++
	}
	if nonNull == 0 {
		return false, nil
	}

	order := ws.order[0]
	mask := uint64(1) << 63
	if order.desc {
		mask = ^mask
	}
	entries := make([]windowRadixEntry, len(rows))
	values, nulls := entries[:nonNull], entries[nonNull:]
	valueAt, nullAt := 0, 0
	var varying uint64
	for i, row := range rows {
		if i&1023 == 0 {
			if err := cancelled(ctx); err != nil {
				return false, err
			}
		}
		v := ws.okeys[row]
		if v.Null {
			nulls[nullAt].row = row
			nullAt++
			continue
		}
		key := uint64(v.I) ^ mask
		values[valueAt] = windowRadixEntry{key: key, row: row}
		varying |= key ^ values[0].key
		valueAt++
	}

	if varying != 0 {
		var err error
		values, err = radixWindowEntries(ctx, values, varying)
		if err != nil {
			return false, err
		}
	}

	// Partition construction visits source rows in order. Both the NULL
	// bucket and each radix pass preserve that order for ties.
	if order.nullFirst(Value{}) {
		if err := copyWindowRadixRows(ctx, rows[:len(nulls)], nulls); err != nil {
			return false, err
		}
		return true, copyWindowRadixRows(ctx, rows[len(nulls):], values)
	}
	if err := copyWindowRadixRows(ctx, rows[:nonNull], values); err != nil {
		return false, err
	}
	return true, copyWindowRadixRows(ctx, rows[nonNull:], nulls)
}

func radixWindowEntries(ctx context.Context, values []windowRadixEntry, varying uint64) ([]windowRadixEntry, error) {
	scratch := make([]windowRadixEntry, len(values))
	for shift := uint(0); shift < 64; shift += 8 {
		if byte(varying>>shift) == 0 {
			continue
		}
		var offsets [256]int
		for i, value := range values {
			if i&1023 == 0 {
				if err := sortCheckpoint(ctx); err != nil {
					return nil, err
				}
			}
			offsets[byte(value.key>>shift)]++
		}
		start := 0
		for k, count := range offsets {
			offsets[k] = start
			start += count
		}
		for i, value := range values {
			if i&1023 == 0 {
				if err := sortCheckpoint(ctx); err != nil {
					return nil, err
				}
			}
			key := byte(value.key >> shift)
			scratch[offsets[key]] = value
			offsets[key]++
		}
		values, scratch = scratch, values
	}
	return values, nil
}

func copyWindowRadixRows(ctx context.Context, rows []int, entries []windowRadixEntry) error {
	for i, entry := range entries {
		if i&1023 == 0 {
			if err := cancelled(ctx); err != nil {
				return err
			}
		}
		rows[i] = entry.row
	}
	return nil
}
