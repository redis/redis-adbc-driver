// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

// This cursor reads complete columns from an already-published single generation.
// Segment positions are never treated as row IDs. Overlays and partial coverage
// stay on authoritative HASH scans, as do bounded/ordered/partitioned sources.
type segmentProjectDisabledKey struct{}

type segmentProjectScan struct {
	fallback     func() (*streamReader, error)
	conn         *connectionImpl
	fields       []string
	types        []arrow.DataType
	pages        []arrowSegmentBounds
	page, offset int
	started      bool
}

type segmentProjectPlan struct {
	Fields []string `json:"fields"`
	Offset int      `json:"offset"`
	Rows   int      `json:"rows"`
}

// Existing pages are sorted by their first numeric field, NULLs first.
// Default scans promise insertion order, so only an explicit matching SQL
// ORDER BY can use this representation without inventing row identities.
func (e *executor) newSegmentProjectReader(ctx context.Context, plan *selectPlan, req scanRequest, params []Value, so *streamOpts) *streamReader {
	m := plan.meta
	if ctx.Value(segmentProjectDisabledKey{}) != nil || m == nil || !managedSegmentReadsAllowed(ctx) || !arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_PROJECT") ||
		!e.scalarCohortSource(ctx, m) || m.SnapshotOverlay || len(m.SnapshotSegments) != 0 ||
		m.SnapshotArrow == nil || m.SnapshotArrow.Data != snapshotDataID(m.prefix()) ||
		req.ties != nil || req.late != nil || req.visibility != nil || req.ranges != nil || req.limit != nil || plan.sel.Where != nil || plan.sel.Limit != nil || plan.sel.Offset != nil || plan.sel.LimitExpr != nil || plan.sel.OffsetExpr != nil ||
		len(plan.extraNeed) != 0 || len(plan.outerAggs) != 0 || plan.distinct || so.distinct || plan.windowed() || len(plan.order) != 1 {
		return nil
	}
	order := plan.order[0]
	ref, ok := order.expr.(*ColumnRef)
	if !ok || ref.Outer != 0 || ref.item != "" || order.desc {
		return nil
	}
	first, ok := m.column(ref.Name)
	if !ok || tieBound(first.Type) != 0 || first.field() != m.SnapshotArrow.Filter || first.Nullable && !order.nullsFirst {
		return nil
	}
	direct, ok := e.store.client.(*directRedisClient)
	if !ok || !direct.segmentProject {
		return nil
	}
	p := m.SnapshotArrow
	if _, err := p.allPages(*m.SnapshotRows); err != nil {
		return nil
	}
	scan := &segmentProjectScan{conn: e.store.arrowHashConnection(ctx, nil), pages: append([]arrowSegmentBounds(nil), p.Pages...)}
	if scan.conn == nil {
		return nil
	}
	need := map[string]bool{ref.Name: true}
	for _, item := range plan.items {
		columnRefs(item.expr, need)
	}
	sctx, cancel := context.WithCancelCause(ctx)
	it := &scanIter{store: e.store, meta: m, need: need, env: e.newEnv(sctx, m.types(), params)}
	it.projection = newScanProjection(it, plan.items)
	if it.projection == nil || len(it.projection.rowID) != 0 || len(it.projection.key) != 0 {
		cancel(nil)
		return nil
	}
	for _, c := range it.projection.columns {
		if c.column.MissingThrough != 0 || c.column.Encoding != "" {
			cancel(nil)
			return nil
		}
		var dt arrow.DataType = arrow.PrimitiveTypes.Int64
		switch kind := c.column.Type.Kind; {
		case kind == KindString:
			if !p.Strings[c.field] || c.column.Type.Fixed || c.column.Type.Collation != "" {
				cancel(nil)
				return nil
			}
			dt = &arrow.DictionaryType{IndexType: arrow.PrimitiveTypes.Int32, ValueType: arrow.BinaryTypes.String}
		case kind.isInteger() || kind == KindDate || kind == KindDecimal:
			scale, found := p.columnScale(c.field)
			if !found || scale != c.column.Type.Scale {
				cancel(nil)
				return nil
			}
			if kind == KindDecimal {
				dt = &arrow.Decimal128Type{Precision: c.column.Type.Precision, Scale: scale}
			}
		default:
			cancel(nil)
			return nil
		}
		scan.fields = append(scan.fields, c.field)
		scan.types = append(scan.types, dt)
	}
	if len(scan.fields) == 0 || len(scan.fields) > arrowManagedSegmentWideColumns {
		cancel(nil)
		return nil
	}
	cols := so.cols
	if cols == nil {
		cols = plan.columns()
	}
	r := &streamReader{ctx: sctx, cancel: cancel, exec: e, cache: e.cache, items: plan.items, it: it,
		env: it.env, zone: e.zone(), cols: cols, schema: resultSchema(cols), mem: so.mem, batchRows: so.batchRows, batchBytes: so.batchBytes, left: -1,
		arrow: &scanArrow{scratch: make([]Value, len(cols))}, segmentProject: scan}
	r.refs.Store(1)
	return r
}

func readSegmentProject(payload io.Reader, fields []string, types []arrow.DataType, rows int) (arrow.RecordBatch, error) {
	bad := func() (arrow.RecordBatch, error) {
		return nil, errorf(adbc.StatusInvalidData, "invalid Arrow segment projection IPC")
	}
	wire, reader, err := readHashScanIPC(payload)
	if err != nil {
		return bad()
	}
	defer reader.Release()
	schema := reader.Schema()
	if schema.NumFields() != len(fields) || len(types) != len(fields) {
		return bad()
	}
	for i, name := range fields {
		f := schema.Field(i)
		if f.Name != name || !f.Nullable || !arrow.TypeEqual(f.Type, types[i]) {
			return bad()
		}
	}
	if !reader.Next() || reader.RecordBatch().NumRows() != int64(rows) {
		return bad()
	}
	record := reader.RecordBatch()
	record.Retain()
	if reader.Next() || reader.Err() != nil || !wire.complete() {
		record.Release()
		return bad()
	}
	return record, nil
}

func (r *streamReader) fillSegmentProject() (bool, error) {
	scan := r.segmentProject
	if scan == nil {
		return false, nil
	}
	for !r.exhausted && len(r.arrow.ready) == 0 {
		if err := cancelled(r.ctx); err != nil {
			return true, err
		}
		if err := r.exec.store.checkReads(r.ctx, r.cache.loaded); err != nil {
			return true, err
		}
		if scan.page == len(scan.pages) {
			r.exhausted = true
			r.it.close(r.ctx)
			break
		}
		rows := min(4096, scan.pages[scan.page].Rows-scan.offset)
		plan, err := json.Marshal(segmentProjectPlan{scan.fields, scan.offset, rows})
		if err != nil {
			return true, err
		}
		req := arrowHashRequest{args: []string{"ARROW.SEGMENT.PROJECT", arrowSegmentKey(r.it.meta.prefix(), scan.page), string(plan)}}
		var record arrow.RecordBatch
		replies, err := scan.conn.requestArrowHashBatch(r.ctx, []arrowHashRequest{req}, func(_ int, payload io.Reader) error {
			var err error
			record, err = readSegmentProject(payload, scan.fields, scan.types, rows)
			return err
		})
		if err != nil {
			if record != nil {
				record.Release()
			}
			return true, arrowHashReadError(r.ctx, req.args[0], err)
		}
		if err := replies[0].err; err != nil {
			if !scan.started {
				if native, ok := err.(arrowSearchServerError); ok && (strings.HasPrefix(native.Error(), "NOPERM ") || strings.HasPrefix(native.Error(), "ERR unknown command")) {
					next, err := scan.fallback()
					if err != nil {
						return true, err
					}
					if next.arrow == nil || next.it.projection == nil {
						next.closeLocked()
						return true, arrowHashReadError(r.ctx, req.args[0], replies[0].err)
					}
					// No rows/buffers have been consumed. Transfer the fully
					// initialized ordinary iterator, keep this reader's context
					// and cancellation chain, and dispose of the empty shell.
					r.it = next.it
					next.it = nil
					r.segmentProject = nil
					r.fallbackCancel = next.cancel
					return false, nil
				}
			}
			return true, arrowHashReadError(r.ctx, req.args[0], err)
		}
		scan.started = true
		err = r.appendSegmentProject(record)
		record.Release()
		if err != nil {
			return true, err
		}
		if m, _ := r.ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
			m.segmentProjectPages.Add(1)
			m.segmentProjectRows.Add(int64(rows))
			m.ipcBytes.Add(int64(replies[0].bytes))
		}
		if r.left == 0 {
			r.exhausted = true
			r.it.close(r.ctx)
		}
		scan.offset += rows
		if scan.offset == scan.pages[scan.page].Rows {
			scan.page++
			scan.offset = 0
		}
	}
	if r.exhausted && r.arrow.rows > 0 {
		r.arrow.ready = append(r.arrow.ready, r.arrow.builder.NewRecordBatch())
		r.arrow.rows, r.arrow.bytes = 0, 0
	}
	return true, nil
}

func (r *streamReader) appendSegmentProject(record arrow.RecordBatch) error {
	for row := 0; row < int(record.NumRows()); row++ {
		if err := cancelled(r.ctx); err != nil {
			return err
		}
		for i, c := range r.it.projection.columns {
			v, err := valueAt(record.Column(i), row)
			if err != nil {
				return errorf(adbc.StatusInvalidData, "invalid segment column %s: %v", strconv.Quote(c.field), err)
			}
			// Stored Int64 date/integer cells use the existing SQL Value.I
			// representation. Retag exact metadata types before normal output fit.
			v.T = c.column.Type
			for _, out := range c.outputs {
				r.arrow.scratch[out] = v
			}
		}
		if err := r.appendDecodedArrow(); err != nil {
			return err
		}
	}
	return nil
}
