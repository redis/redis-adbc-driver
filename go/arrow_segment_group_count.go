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

const arrowSegmentGroupCountCommand = "ARROW.SEGMENT.GROUPCOUNT"
const arrowSegmentGroupCountPages = 8
const arrowSegmentGroupCountPipeline = 4

func bindArrowGroupCountLike(meta *tableMeta, filters []Expr) (field, op, pattern string, ok bool) {
	if len(filters) != 1 {
		return "", "", "", false
	}
	col, op, pattern, ok := bindArrowSegmentLike(meta, filters[0])
	return col.field(), op, pattern, ok
}

func bindArrowSegmentLike(meta *tableMeta, expr Expr) (columnMeta, string, string, bool) {
	op := "like"
	if not, negated := expr.(*Unary); negated && not.Op == "NOT" {
		expr, op = not.X, "not_like"
	}
	fn, match := expr.(*Func)
	if !match || fn.Name != "LIKE" || len(fn.Args) != 2 {
		return columnMeta{}, "", "", false
	}
	col, match := arrowFixedColumn(meta, fn.Args[0])
	if !match || col.Type.Kind != KindString || col.Type.Fixed || col.Type.Collation != "" {
		return columnMeta{}, "", "", false
	}
	pat, match := fn.Args[1].(*Literal)
	if !match || pat.V.Null || pat.V.T.Kind != KindString || len(pat.V.S) > 128 ||
		strings.ContainsAny(pat.V.S, "_\\") {
		return columnMeta{}, "", "", false
	}
	for i := range len(pat.V.S) {
		if pat.V.S[i] > 127 {
			return columnMeta{}, "", "", false
		}
	}
	return col, op, pat.V.S, true
}

func (e *executor) readArrowProjectedLeftCounts(ctx context.Context, meta *tableMeta, key, value columnMeta, filters []Expr) (map[int64]int64, bool, error) {
	field, op, pattern, supported := bindArrowGroupCountLike(meta, filters)
	if !supported || !arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_GROUP_COUNT") {
		return nil, false, nil
	}
	return e.readArrowProjectedGroupCounts(ctx, meta, key, value, field, op, pattern, true)
}

func (e *executor) readArrowProjectedGroupCounts(ctx context.Context, meta *tableMeta, key, value columnMeta,
	field, op, pattern string, leftJoin bool,
) (map[int64]int64, bool, error) {
	direct, ok := e.store.client.(*directRedisClient)
	if !ok || !direct.segmentGroupCount || !managedSegmentReadsAllowed(ctx) {
		return nil, false, nil
	}
	projection := meta.SnapshotArrow
	if projection == nil || meta.SnapshotOverlay || len(meta.SnapshotSegments) != 0 ||
		projection.Data != snapshotDataID(meta.prefix()) {
		return nil, false, nil
	}
	keyScale, hasKey := projection.columnScale(key.field())
	_, hasValue := projection.columnScale(value.field())
	if !projection.Strings[field] || !hasKey || keyScale != 0 ||
		(!hasValue && !projection.Strings[value.field()]) {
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
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	counts := make(map[int64]int64)
	for start := 0; start < len(pages); {
		if err := pin.valid(ctx); err != nil {
			return nil, true, err
		}
		var requests []arrowHashRequest
		var inputRows []int
		for len(requests) < arrowSegmentGroupCountPipeline && start < len(pages) {
			end := min(start+arrowSegmentGroupCountPages, len(pages))
			args := []string{arrowSegmentGroupCountCommand, key.field(), value.field(), field, op, pattern}
			var n int
			for _, page := range pages[start:end] {
				args = append(args, arrowSegmentKey(meta.prefix(), page))
				n += projection.Pages[page].Rows
			}
			requests = append(requests, arrowHashRequest{args: args})
			inputRows = append(inputRows, n)
			start = end
		}
		replies, err := wire.requestArrowHashBatch(ctx, requests, func(i int, body io.Reader) error {
			return mergeArrowGroupCountReply(ctx, body, counts, inputRows[i])
		})
		if err != nil {
			return nil, true, arrowHashReadError(ctx, arrowSegmentGroupCountCommand, err)
		}
		refused := false
		for _, reply := range replies {
			if reply.err != nil {
				message := reply.err.Error()
				if message == "ERR Arrow segment group count unavailable" || message == "ERR Arrow segment worker queue is full" ||
					automaticSegmentDenied(ctx, reply.err) || !leftJoin && strings.HasPrefix(message, "ERR unknown command") {
					refused = true
					continue
				}
				return nil, true, arrowHashReadError(ctx, arrowSegmentGroupCountCommand, reply.err)
			}
			if metrics != nil {
				metrics.ipcBytes.Add(int64(reply.bytes))
				metrics.decodeNanos.Add(reply.decode.Nanoseconds())
			}
		}
		if refused {
			return nil, false, nil
		}
	}
	if err := pin.valid(ctx); err != nil {
		return nil, true, err
	}
	if metrics != nil {
		if leftJoin {
			metrics.managedLeftCountPages.Add(int64(len(pages)))
		} else {
			metrics.projectedSnowflakeKeyPages.Add(int64(len(pages)))
		}
		metrics.managedSegmentPages.Add(int64(len(pages)))
	}
	return counts, true, nil
}

func mergeArrowGroupCountReply(ctx context.Context, body io.Reader, counts map[int64]int64, maxRows int) error {
	batch, err := readArrowComputePage(body)
	if err != nil {
		return err
	}
	defer batch.Release()
	bad := errorf(adbc.StatusInvalidData, "invalid Arrow segment group count response")
	if batch.NumCols() != 2 || batch.NumRows() > int64(maxRows) ||
		batch.Schema().Field(0).Name != "key" || batch.Schema().Field(1).Name != "count" {
		return bad
	}
	keys, keyOK := batch.Column(0).(*array.Int64)
	ns, countOK := batch.Column(1).(*array.Int64)
	if !keyOK || !countOK || keys.NullN() != 0 || ns.NullN() != 0 {
		return bad
	}
	seen := make(map[int64]struct{}, keys.Len())
	remaining := int64(maxRows)
	for i := range keys.Len() {
		if i%arrowManagedSegmentRows == 0 {
			if err := cancelled(ctx); err != nil {
				return err
			}
		}
		k, n := keys.Value(i), ns.Value(i)
		if _, duplicate := seen[k]; duplicate || n <= 0 || n > remaining {
			return bad
		}
		seen[k] = struct{}{}
		remaining -= n
		counts[k] += n
	}
	return nil
}
