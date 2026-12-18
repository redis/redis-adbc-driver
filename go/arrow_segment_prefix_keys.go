// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"math/bits"
	"slices"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
)

const arrowSegmentPrefixKeysCommand = "ARROW.SEGMENT.PREFIXKEYS"
const arrowSegmentPrefixKeysOption = "REDIS_ARROW_SEGMENT_PREFIX_KEYS"
const arrowSegmentPrefixKeysTerms = 512
const arrowSegmentPrefixKeysPages = 4
const arrowSegmentPrefixKeysMaxRows = 32 * 1024

type arrowSegmentPrefixKeysPlan struct {
	Field    string   `json:"prefix_field"`
	Prefixes []string `json:"prefixes"`
}

func bindArrowSegmentPrefixKeys(meta *tableMeta, item planItem, filter Expr) (arrowSegmentPrefixKeysPlan, bool) {
	var out arrowSegmentPrefixKeysPlan
	projected, ok := item.expr.(*Func)
	if !ok || projected.quotedCase || projected.JSON != nil || !plainScanText(item.typ) || meta.SnapshotArrow == nil {
		return out, false
	}
	var terms [arrowSegmentPrefixKeysTerms]Expr
	spec, ok := scanPrefixListWithBuffer(filter, meta.types(), terms[:])
	if !ok || spec.hasNull || spec.length < 1 || spec.length > 16 || !exprEqual(item.expr, spec.expression) {
		return out, false
	}
	column, ok := arrowFixedColumn(meta, spec.column)
	if !ok || column.Encoding != "" || !meta.SnapshotArrow.Strings[column.field()] {
		return out, false
	}
	out.Field = column.field()
	if len(out.Field) < 1 || len(out.Field) > 128 {
		return arrowSegmentPrefixKeysPlan{}, false
	}
	out.Prefixes = make([]string, 0, len(spec.values))
	for prefix := range spec.values {
		if len(prefix) != spec.length {
			return arrowSegmentPrefixKeysPlan{}, false
		}
		for i := range len(prefix) {
			if prefix[i] > 127 {
				return arrowSegmentPrefixKeysPlan{}, false
			}
		}
		out.Prefixes = append(out.Prefixes, prefix)
	}
	slices.Sort(out.Prefixes)
	return out, len(out.Prefixes) != 0
}

// Read the complete declared frame before making any of its bits visible.
// The row count matches the verified manifest for exactly this wave.
func mergeArrowSegmentPrefixKeysReply(in io.Reader, present []byte, prefixes, rows int) error {
	invalid := errorf(adbc.StatusInvalidData, "invalid Arrow segment prefix keys reply")
	var payload [4 + (arrowSegmentPrefixKeysTerms+7)/8]byte
	frame := payload[:4+len(present)]
	if _, err := io.ReadFull(in, frame); err != nil || uint32(rows) != binary.BigEndian.Uint32(frame[:4]) {
		return invalid
	}
	var extra [1]byte
	if n, err := in.Read(extra[:]); n != 0 || err != io.EOF {
		return invalid
	}
	mask := frame[4:]
	if tail := prefixes % 8; tail != 0 && mask[len(mask)-1]>>tail != 0 {
		return invalid
	}
	n := 0
	for _, b := range mask {
		n += bits.OnesCount8(b)
	}
	if n > rows {
		return invalid
	}
	for i, b := range mask {
		present[i] |= b
	}
	return nil
}

// A distinct branch with a single same-prefix literal predicate can read
// the exact matching keys from the projected segments. The other set
// operand, type coercion and duplicate rules stay in the normal executor.
func (e *executor) segmentPrefixKeyRows(ctx context.Context, plan *selectPlan, params []Value) ([][]Value, bool, error) {
	if !arrowProfileOptimization(ctx, arrowSegmentPrefixKeysOption) || len(params) != 0 || e.store == nil || e.gpuRequested ||
		!e.store.arrowFeatureAvailable(arrowFeatureSegments) || !managedSegmentReadsAllowed(ctx) {
		return nil, false, nil
	}
	direct, ok := e.store.client.(*directRedisClient)
	sel, meta := plan.sel, plan.meta
	if !ok || !direct.segmentPrefixKeys || sel == nil || !isSimpleView(plan) || len(plan.items) != 1 ||
		plan.qualify != nil || sel.From == nil || sel.FromSelect != nil || sel.FromFunc != nil ||
		len(sel.FromGroup) != 0 || sel.FromColumns != nil || sel.FromLateral || len(sel.With) != 0 ||
		sel.LimitExpr != nil || sel.OffsetExpr != nil || !e.scalarCohortSource(ctx, meta) ||
		meta.SnapshotOverlay || len(meta.SnapshotSegments) != 0 || *meta.SnapshotRows > arrowSegmentPrefixKeysMaxRows {
		return nil, false, nil
	}
	projection := meta.SnapshotArrow
	if projection == nil || projection.Data != snapshotDataID(meta.prefix()) {
		return nil, false, nil
	}
	spec, ok := bindArrowSegmentPrefixKeys(meta, plan.items[0], sel.Where)
	if !ok {
		return nil, false, nil
	}
	payload, err := json.Marshal(spec)
	if err != nil || len(payload) > 16<<10 {
		return nil, false, nil
	}
	pages, err := projection.allPages(*meta.SnapshotRows)
	if err != nil {
		return nil, true, err
	}
	wire := e.store.arrowHashConnection(ctx, nil)
	if wire == nil {
		return nil, false, nil
	}
	pin := snapshotOf(ctx).pin
	present := make([]byte, (len(spec.Prefixes)+7)/8)
	program := string(payload)
	var replyBytes int64
	for start := 0; start < len(pages); {
		if err := pin.valid(ctx); err != nil {
			return nil, true, err
		}
		var requests [4]arrowHashRequest
		var rows [len(requests)]int
		n := 0
		for n < len(requests) && start < len(pages) {
			end := min(start+arrowSegmentPrefixKeysPages, len(pages))
			args := make([]string, 0, 2+end-start)
			args = append(args, arrowSegmentPrefixKeysCommand, program)
			for _, page := range pages[start:end] {
				args = append(args, arrowSegmentKey(meta.prefix(), page))
				rows[n] += projection.Pages[page].Rows
			}
			requests[n] = arrowHashRequest{args: args, discardAfterServerError: true, renewReadDeadline: n > 0}
			n++
			start = end
		}
		replies, err := wire.requestArrowHashBatch(ctx, requests[:n], func(i int, in io.Reader) error {
			return mergeArrowSegmentPrefixKeysReply(in, present, len(spec.Prefixes), rows[i])
		})
		if err != nil {
			if ctx.Err() == nil && (automaticSegmentDenied(ctx, err) || err.Error() == "ERR Arrow segment prefix aggregate unavailable" ||
				err.Error() == "ERR Arrow segment worker queue is full" || strings.HasPrefix(err.Error(), "ERR unknown command")) {
				return nil, false, nil
			}
			return nil, true, arrowHashReadError(ctx, arrowSegmentPrefixKeysCommand, err)
		}
		for _, reply := range replies {
			replyBytes += int64(reply.bytes)
		}
	}
	if err := pin.valid(ctx); err != nil {
		return nil, true, err
	}
	var rows [][]Value
	for i, prefix := range spec.Prefixes {
		if present[i/8]&(1<<(i%8)) != 0 {
			rows = append(rows, []Value{{T: plan.items[0].typ, S: prefix}})
		}
	}
	e.diagnostics.setPhase("managed_arrow_segment_prefix_keys")
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.segmentPrefixKeyPlans.Add(1)
		m.segmentPrefixKeyPages.Add(int64(len(pages)))
		m.segmentPrefixKeyRows.Add(*meta.SnapshotRows)
		m.segmentPrefixKeyMatches.Add(int64(len(rows)))
		m.segmentPrefixKeyReplyBytes.Add(replyBytes)
		m.managedSegmentPages.Add(int64(len(pages)))
	}
	return rows, true, nil
}
