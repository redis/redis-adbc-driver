// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strings"
	"sync"
)

const (
	arrowDimensionReuseMaxEntries = 6
	arrowDimensionReuseMaxRows    = 16 * 1024
	arrowDimensionReuseEntryBytes = 1 << 20
	arrowDimensionReuseTotalBytes = 4 << 20
)

// Complete unmodified scan pages belong to one statement and snapshot pin.
type arrowDimensionMemo struct {
	mu    sync.Mutex
	pages []*arrowDimensionRead
	bytes int
}

type arrowDimensionRead struct {
	pin   *snapshotPin
	table *tableMeta
	where Expr
	query string
	pages []*colStore
	rows  int
	bytes int
}

func (e *executor) arrowDimensionRead(ctx context.Context, base, view *tableMeta, where Expr, wp wherePlan, size int, params []Value) *arrowDimensionRead {
	if os.Getenv("REDIS_ARROW_REUSE_STREAMED_DIMENSIONS") != "1" || e.cache == nil || len(params) != 0 || e.outer != nil ||
		wp.keys != nil || wp.starRange || size > 8 || base.SnapshotOverlay || len(base.SnapshotSegments) != 0 ||
		!e.scalarCohortSource(ctx, base) || *base.SnapshotRows > 128*1024 {
		return nil
	}
	if where == nil {
		if *base.SnapshotRows > 4096 {
			return nil
		}
	} else {
		copied, ok := pushableCopy(where, func(c *ColumnRef) (Expr, bool) {
			_, known := view.column(c.Name)
			return c, known && c.Outer == 0
		})
		if !ok {
			return nil
		}
		types := view.types()
		folded, ok := earlyEmptyFoldPredicate(e.newEnv(ctx, types, nil), copied)
		if !ok || !snowflakePurePredicate(folded, types) {
			return nil
		}
	}
	return &arrowDimensionRead{pin: snapshotOf(ctx).pin, table: base, where: where, query: wp.query}
}

func (m *arrowDimensionMemo) find(read *arrowDimensionRead, schema *colStore) (previous *arrowDimensionRead, canCapture bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, previous := range m.pages {
		if previous.pin != read.pin || !sameSemiTable(previous.table, read.table) ||
			previous.query != read.query || !exprEqual(previous.where, read.where) {
			continue
		}
		cols := previous.pages[0].cols
		if len(cols) != len(schema.cols) {
			continue
		}
		match := true
		for i, col := range cols {
			match = match && col.name == schema.cols[i].name && col.t == schema.cols[i].t
		}
		if match {
			return previous, false
		}
	}
	return nil, len(m.pages) < arrowDimensionReuseMaxEntries && m.bytes < arrowDimensionReuseTotalBytes
}

func (m *arrowDimensionMemo) save(read *arrowDimensionRead) {
	if len(read.pages) == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.pages) < arrowDimensionReuseMaxEntries && read.bytes <= arrowDimensionReuseTotalBytes-m.bytes {
		m.pages = append(m.pages, read)
		m.bytes += read.bytes
	}
}

func (r *arrowDimensionRead) capture(page *colStore) bool {
	if page.n > arrowDimensionReuseMaxRows-r.rows {
		return false
	}
	bytes := 256 + 320*len(page.cols)
	for i := range page.cols {
		c := &page.cols[i]
		bytes += 8 * (cap(c.ints) + cap(c.floats) + cap(c.null) + cap(c.absent))
		switch c.kind {
		case colInts, colFloats:
		case colStrings:
			bytes += 16 * cap(c.strs)
			for _, s := range c.strs {
				if len(s) > arrowDimensionReuseEntryBytes-bytes {
					return false
				}
				bytes += len(s)
			}
		case colDecimals:
			bytes += 8 * cap(c.decs)
			for _, d := range c.decs {
				if d != nil {
					bytes += 40 + 8*cap(d.Bits())
				}
			}
		default:
			return false
		}
	}
	if bytes > arrowDimensionReuseEntryBytes-r.bytes {
		return false
	}
	// A decoded string may be a slice of a larger wire buffer.
	for i := range page.cols {
		for j, value := range page.cols[i].strs {
			page.cols[i].strs[j] = strings.Clone(value)
		}
	}
	r.pages = append(r.pages, page)
	r.rows += page.n
	r.bytes += bytes
	return true
}

func (r *arrowDimensionRead) replay(ctx context.Context, keep func(*colStore) error) error {
	if err := r.pin.valid(ctx); err != nil {
		return err
	}
	for _, page := range r.pages {
		if err := keep(page); err != nil {
			return err
		}
	}
	return r.pin.valid(ctx)
}
