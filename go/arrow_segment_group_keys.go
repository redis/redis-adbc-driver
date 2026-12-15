// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"io"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/array"
)

const arrowSegmentGroupKeysCommand = "ARROW.SEGMENT.GROUPKEYS"
const arrowSegmentGroupKeysMaxRows = 32 * 1024

// Scalar IN and NOT IN depend only on the distinct values and on whether
// the RHS contains NULL. The module returns NULL as an ordinary group key.
func (e *executor) projectedMembershipRows(ctx context.Context, sq *Subquery) ([][]Value, bool, error) {
	if sq.Kind != SubqueryIn || sq.rowCompare || !arrowProfileOptimization(ctx, "REDIS_ARROW_FILTERED_MEMBERSHIP") ||
		e.store == nil || !managedSegmentReadsAllowed(ctx) {
		return nil, false, nil
	}
	direct, directOK := e.store.client.(*directRedisClient)
	plan := sq.plan
	sel, meta := plan.sel, plan.meta
	if !directOK || !direct.segmentGroupKeys || sel == nil || !isSimpleView(plan) || len(plan.items) != 1 ||
		plan.setop != nil || plan.noRows || plan.grouping != nil || len(plan.order) != 0 || len(plan.outerAggs) != 0 ||
		sel.From == nil || sel.FromColumns != nil || sel.FromLateral || len(sel.With) != 0 ||
		sel.LimitExpr != nil || sel.OffsetExpr != nil || !e.scalarCohortSource(ctx, meta) ||
		meta.SnapshotOverlay || len(meta.SnapshotSegments) != 0 || *meta.SnapshotRows > arrowSegmentGroupKeysMaxRows {
		return nil, false, nil
	}
	projection := meta.SnapshotArrow
	if projection == nil || projection.Data != snapshotDataID(meta.prefix()) {
		return nil, false, nil
	}
	key, keyOK := arrowFixedColumn(meta, plan.items[0].expr)
	filter, op, pattern, filterOK := bindArrowSegmentLike(meta, sel.Where)
	scale, projected := projection.columnScale(key.field())
	if !keyOK || !key.Type.Kind.isInteger() || key.Type != plan.items[0].typ ||
		!filterOK || !projection.Strings[filter.field()] || !projected || scale != 0 {
		return nil, false, nil
	}
	pages, err := projection.allPages(*meta.SnapshotRows)
	if err != nil {
		return nil, true, err
	}
	if len(pages) == 0 || len(pages) > arrowSegmentGroupCountPages {
		return nil, false, nil
	}
	wire := e.store.arrowHashConnection(ctx, nil)
	if wire == nil {
		return nil, false, nil
	}
	pin := snapshotOf(ctx).pin
	if err := pin.valid(ctx); err != nil {
		return nil, true, err
	}
	args := []string{arrowSegmentGroupKeysCommand, key.field(), filter.field(), op, pattern}
	for _, page := range pages {
		args = append(args, arrowSegmentKey(meta.prefix(), page))
	}
	var rows [][]Value
	replies, err := wire.requestArrowHashBatch(ctx, []arrowHashRequest{{args: args}}, func(_ int, body io.Reader) error {
		batch, err := readArrowComputePage(body)
		if err != nil {
			return err
		}
		defer batch.Release()
		invalid := errorf(adbc.StatusInvalidData, "invalid Arrow segment group keys response")
		if batch.NumCols() != 1 || batch.NumRows() > *meta.SnapshotRows ||
			batch.Schema().Field(0).Name != "key" {
			return invalid
		}
		keys, ok := batch.Column(0).(*array.Int64)
		if !ok || keys.NullN() > 1 {
			return invalid
		}
		rows = make([][]Value, keys.Len())
		for i := range keys.Len() {
			value := nullValue(key.Type)
			if !keys.IsNull(i) {
				value = intValue(key.Type, keys.Value(i))
			}
			rows[i] = []Value{value}
		}
		return nil
	})
	if err != nil {
		return nil, true, arrowHashReadError(ctx, arrowSegmentGroupKeysCommand, err)
	}
	reply := replies[0]
	if reply.err != nil {
		message := reply.err.Error()
		if automaticSegmentDenied(ctx, reply.err) || message == "ERR Arrow segment group keys unavailable" ||
			message == "ERR Arrow segment worker queue is full" || strings.HasPrefix(message, "ERR unknown command") {
			return nil, false, nil
		}
		return nil, true, arrowHashReadError(ctx, arrowSegmentGroupKeysCommand, reply.err)
	}
	if err := pin.valid(ctx); err != nil {
		return nil, true, err
	}
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.segmentFilteredMembershipPages.Add(int64(len(pages)))
		m.segmentFilteredMembershipKeys.Add(int64(len(rows)))
		m.managedSegmentPages.Add(int64(len(pages)))
		m.ipcBytes.Add(int64(reply.bytes))
		m.decodeNanos.Add(reply.decode.Nanoseconds())
	}
	return rows, true, nil
}
