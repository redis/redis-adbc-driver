// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

// The managed aggregate decoded this authoritative row and checked its
// residual. A rejected row contributes neither an input nor a match receipt.
var errHashResidualRejected = errors.New("row rejected by bound aggregate residual")

// Snapshot discovery has already selected the newest physical version. Unlike
// live unmanaged HASH reads, a vanished winning row is corruption, not omission.
// Tombstones and exact row identities are checked before positional projection.
func (it *scanIter) nextSnapshotHashValues(ctx context.Context, logical, physical []string) ([]string, []map[string]Value, error) {
	fields := append(append([]string(nil), it.fetch...), snapshotDeletedField)
	if conn := it.store.arrowHashConnection(ctx, physical); conn != nil && it.projection.consumeArrowHash != nil {
		if kept, handled, err := it.arrowTypedProjection(ctx, conn, logical, physical); handled {
			return kept, nil, err
		}
		return it.nextArrowHashValues(ctx, conn, logical, physical, fields, true)
	}
	values, err := it.store.fetchRowSlices(ctx, physical, fields, wideFetchChunk)
	if err != nil {
		return nil, nil, err
	}
	return it.consumeSnapshotHashValues(ctx, logical, values)
}

func (it *scanIter) consumeSnapshotHashValues(ctx context.Context, logical []string, values [][]any) ([]string, []map[string]Value, error) {
	// This outer page is driver-owned. Drop each consumed row promptly while
	// lookahead fetches the next page; never mutate the command's reply slice.
	defer clear(values)
	if it.diagnostics != nil {
		it.diagnostics.processed.Add(int64(len(values)))
	}
	kept := make([]string, 0, len(logical))
	for i, row := range values {
		values[i] = nil
		if err := cancelled(it.env.ctx); err != nil {
			return nil, nil, err
		}
		if row == nil || row[0] != strings.TrimPrefix(logical[i], it.meta.prefix()) {
			return nil, nil, errorf(adbc.StatusIO, "snapshot directory references a missing or invalid row")
		}
		if row[len(row)-1] == "1" {
			continue
		}
		if err := it.projection.consumeHash(row[:len(row)-1]); err != nil {
			if err == errHashResidualRejected {
				continue
			}
			return nil, nil, err
		}
		kept = append(kept, logical[i])
	}
	if it.diagnostics != nil {
		it.diagnostics.matched.Add(int64(len(kept)))
	}
	return kept, nil, nil
}

// fetchRowSlices retains each command's owned reply slice for one cursor page.
// It skips vanished rows before projection; callers never retain these replies
// in Arrow records. The generic path still materializes aggRow maps.
func (s *store) fetchRowSlices(ctx context.Context, keys []string, fields []string, chunk int) ([][]any, error) {
	fields = append([]string{rowIDField}, fields...)
	if s.arrowHashConnection(ctx, keys) != nil {
		chunk = max(chunk, arrowHashPipelinePages*arrowHashScanRows)
	}
	out := make([][]any, len(keys))
	for start := 0; start < len(keys); start += chunk {
		end := min(start+chunk, len(keys))
		values, err := s.fetchHashValues(ctx, keys[start:end], fields)
		if err != nil {
			return nil, err
		}
		for i, vals := range values {
			if vals == nil {
				continue
			}
			if len(vals) != len(fields) {
				return nil, errorf(adbc.StatusInternal, "unexpected HMGET row width %d", len(vals))
			}
			if vals[0] == nil {
				continue // row vanished
			}
			out[start+i] = vals
		}
	}
	return out, nil
}

// nextHashValues mirrors keep's cancellation and diagnostics, bypassing raw
// row maps only while the simple projection owns an active Arrow/scalar callback.
func (it *scanIter) nextHashValues(ctx context.Context, keys []string) ([]string, []map[string]Value, error) {
	if conn := it.store.arrowHashConnection(ctx, keys); conn != nil && it.projection.consumeArrowHash != nil {
		return it.nextArrowHashValues(ctx, conn, keys, keys, it.fetch, false)
	}
	chunk := pipelineChunk
	if it.hashFetch {
		chunk = wideFetchChunk
	}
	values, err := it.store.fetchRowSlices(ctx, keys, it.fetch, chunk)
	if err != nil {
		return nil, nil, err
	}
	return it.consumeHashValues(keys, values)
}

func (it *scanIter) consumeHashValues(keys []string, values [][]any) ([]string, []map[string]Value, error) {
	defer clear(values)
	if it.diagnostics != nil {
		it.diagnostics.processed.Add(int64(len(values)))
	}
	kept := make([]string, 0, len(keys))
	for i, row := range values {
		values[i] = nil
		if row == nil {
			continue
		}
		if err := cancelled(it.env.ctx); err != nil {
			return nil, nil, err
		}
		if err := it.projection.consumeHash(row); err != nil {
			if err == errHashResidualRejected {
				continue
			}
			return nil, nil, err
		}
		kept = append(kept, keys[i])
	}
	if it.diagnostics != nil {
		it.diagnostics.matched.Add(int64(len(kept)))
	}
	return kept, nil, nil
}

// Consume the binary Arrow columns through snapshot identity checks and SQL
// projection or reduction. The IPC record stays owned by fetchArrowHashPages.
func (it *scanIter) nextArrowHashValues(ctx context.Context, conn *connectionImpl, keys, physical, fields []string, snapshot bool) ([]string, []map[string]Value, error) {
	kept := make([]string, 0, len(keys))
	fields = append([]string{rowIDField}, fields...)
	err := conn.fetchArrowHashPages(ctx, physical, fields, func(record arrow.RecordBatch, positions []int) error {
		var err error
		kept, err = it.consumeArrowHashPage(ctx, keys, record, positions, snapshot, kept)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	if it.diagnostics != nil {
		it.diagnostics.processed.Add(int64(len(keys)))
		it.diagnostics.matched.Add(int64(len(kept)))
	}
	return kept, nil, nil
}

// The caller owns the IPC record through this call. Scratch SQL values and
// output Arrow buffers never borrow its binary storage beyond consumption.
func (it *scanIter) consumeArrowHashPage(ctx context.Context, keys []string, record arrow.RecordBatch, positions []int, snapshot bool, kept []string) ([]string, error) {
	columns := make([]*array.Binary, 0, int(record.NumCols())-1)
	numbers := make([]*array.Int64, 0, cap(columns))
	for i := 1; i < int(record.NumCols()); i++ {
		binary, _ := record.Column(i).(*array.Binary)
		columns = append(columns, binary)
		numbers = append(numbers, nil)
		if i+1 < int(record.NumCols()) {
			if typed, ok := record.Column(i + 1).(*array.Int64); ok {
				numbers[len(numbers)-1] = typed
				i++
			}
		}
	}
	input := hashProjectionRow{columns: columns, numbers: numbers}
	if snapshot {
		input.columns = columns[:len(columns)-1]
		input.numbers = numbers[:len(numbers)-1]
	}
	for row, pos := range positions {
		if err := cancelled(it.env.ctx); err != nil {
			return kept, err
		}
		key := keys[pos]
		if snapshot {
			if columns[0].IsNull(row) || string(columns[0].Value(row)) != strings.TrimPrefix(key, it.meta.prefix()) {
				return kept, errorf(adbc.StatusIO, "snapshot directory references a missing or invalid row")
			}
			deleted := columns[len(columns)-1]
			if !deleted.IsNull(row) && string(deleted.Value(row)) == "1" {
				continue
			}
		} else if columns[0].IsNull(row) {
			continue
		}
		input.index = row
		if err := it.projection.consumeArrowHash(input); err != nil {
			if err == errHashResidualRejected {
				continue
			}
			return kept, err
		}
		kept = append(kept, key)
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.columnarPages.Add(1)
	}
	return kept, nil
}
