// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

const (
	arrowCursorRows    = 256
	arrowCandidateRows = 1024
)

type arrowHashCursor struct {
	conn                  *connectionImpl
	directory, prefix     string
	index, query          string
	after, stop, expected int64
	begun, done           bool
	window, consumed      []byte
	windowEnd             bool
	handle                string
}

func (e *executor) openArrowHashCursor(ctx context.Context, it *scanIter, req scanRequest) *arrowHashCursor {
	if os.Getenv("REDIS_ARROW_SHARD_CURSOR") != "1" || !e.arrowFilterAvailable(ctx) ||
		it.directKeys != nil || req.late != nil || req.visibility != nil || req.ties != nil ||
		req.limit != nil || len(req.sortBy) != 0 || req.flexCandidates != nil ||
		len(it.meta.SnapshotSegments) != 0 || it.meta.SnapshotRows == nil ||
		snapshotOwns(ctx, it.meta.prefix()) || len(it.meta.PendingCleanup) != 0 {
		return nil
	}
	scope := snapshotOf(ctx)
	if scope == nil || scope.pin == nil || !ramKeyTagMirrored(it.meta) {
		return nil
	}
	data := snapshotDataID(it.meta.prefix())
	if data == "" {
		return nil
	}
	c := &arrowHashCursor{
		conn: e.store.arrowHashConnection(ctx, nil), prefix: it.meta.prefix(),
		directory: snapshotMembers(data), expected: *it.meta.SnapshotRows,
	}
	if c.conn == nil {
		return nil
	}
	switch {
	case it.candidates != nil && req.ranges == nil:
		if !strings.Contains(req.where.query, "ismissing(@") || len(req.where.query) > 64*1024 {
			return nil
		}
		c.index, c.query = it.meta.index(), req.where.query
	case it.delta != nil && req.where.query == "*":
	default:
		return nil
	}
	if req.ranges != nil {
		if req.ranges.lo < 1 || req.ranges.hi < req.ranges.lo {
			return nil
		}
		c.after = req.ranges.lo - 1
		if req.ranges.hi < exactDoubleLimit {
			c.stop = req.ranges.hi
		}
	}
	if c.stop == 0 {
		n, err := e.store.rowSequence(ctx, it.meta)
		if err != nil || n <= 0 || n >= exactDoubleLimit {
			return nil
		}
		c.stop = n
	}
	if c.after >= c.stop {
		return nil
	}
	return c
}

func (c *arrowHashCursor) verify(ctx context.Context, s *store) error {
	rows, err := s.redis(ctx).ZCard(ctx, c.directory).Result()
	if err != nil {
		return wrapRedis(err, "failed snapshot directory verification")
	}
	if rows != c.expected {
		return errorf(adbc.StatusIO, "published snapshot row directory changed")
	}
	return nil
}

func (c *arrowHashCursor) refill(ctx context.Context) error {
	var window []byte
	request := arrowHashRequest{args: []string{
		"ARROW.HASHCANDIDATES", c.directory, c.prefix, c.index, c.query,
		strconv.FormatInt(c.after, 10), strconv.FormatInt(c.stop, 10),
	}}
	replies, err := c.conn.requestArrowHashBatch(ctx, []arrowHashRequest{request}, func(_ int, r io.Reader) error {
		var readErr error
		window, readErr = io.ReadAll(io.LimitReader(r, 2+8*arrowCandidateRows))
		return readErr
	})
	if err != nil {
		return err
	}
	if err := replies[0].err; err != nil {
		return err
	}
	if len(window) == 0 || len(window) > 1+8*arrowCandidateRows || (len(window)-1)%8 != 0 {
		return errorf(adbc.StatusInvalidData, "invalid Arrow candidate window")
	}
	kind := window[0]
	if c.index == "" && kind != 0 || c.index != "" && kind != 1 && kind != 2 {
		return errorf(adbc.StatusInvalidData, "invalid Arrow candidate source")
	}
	window = window[1:]
	last := c.after
	for offset := 0; offset < len(window); offset += 8 {
		id := int64(binary.BigEndian.Uint64(window[offset:]))
		if id <= last || id > c.stop {
			return errorf(adbc.StatusInvalidData, "invalid Arrow candidate row identity")
		}
		last = id
	}
	c.window = window
	c.windowEnd = len(window) < 8*arrowCandidateRows || last == c.stop
	c.done = len(window) == 0
	if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		m.shardCandidateWindows.Add(1)
		m.shardCandidateBytes.Add(int64(len(window) + 1))
		if kind == 1 {
			m.shardCandidateSearchSync.Add(1)
		}
		if kind == 2 {
			m.shardCandidateSearchAsync.Add(1)
		}
	}
	return nil
}

func (c *arrowHashCursor) page(ctx context.Context, cmd, packed, plan string) (batch arrow.RecordBatch, count int, err error) {
	if len(c.window) == 0 {
		if err := c.refill(ctx); err != nil || c.done {
			return nil, 0, err
		}
	}
	candidates := min(len(c.window)/8, arrowCursorRows)
	request := arrowHashRequest{args: []string{
		cmd, c.directory, c.prefix, string(c.window[:8*candidates]), packed, plan,
	}}
	replies, err := c.conn.requestArrowHashBatch(ctx, []arrowHashRequest{request}, func(_ int, r io.Reader) error {
		var header [4]byte
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return err
		}
		count = int(binary.BigEndian.Uint32(header[:]))
		if count < 1 || count > candidates {
			return errorf(adbc.StatusInvalidData, "invalid Arrow HASH cursor count")
		}
		var e error
		batch, e = readArrowComputePage(r)
		return e
	})
	if err == nil {
		err = replies[0].err
	}
	if err != nil {
		if batch != nil {
			batch.Release()
		}
		return nil, 0, err
	}
	c.begun = true
	if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		m.shardCursorPages.Add(1)
		m.shardCursorRows.Add(int64(count))
		if c.index != "" {
			m.shardCursorSearchPages.Add(1)
		}
		if cmd == "ARROW.HASHAGGREGATE.PAGE" {
			m.shardCursorAggregatePages.Add(1)
		}
		m.ipcBytes.Add(int64(replies[0].bytes))
		m.decodeNanos.Add(int64(replies[0].decode))
	}
	c.consumed = c.window[:count*8]
	c.after = int64(binary.BigEndian.Uint64(c.consumed[(count-1)*8:]))
	c.window = c.window[count*8:]
	c.done = c.windowEnd && len(c.window) == 0
	return batch, count, nil
}

func (c *arrowHashCursor) filter(ctx context.Context, it *scanIter) ([]string, []map[string]Value, error) {
	if c.done {
		if err := c.verify(ctx, it.store); err != nil {
			return nil, nil, err
		}
		return nil, nil, io.EOF
	}
	scan := it.hashFilter
	plan := scan.plan
	if c.handle != "" {
		plan = c.handle
	} else if !c.begun && scan.membership && len(plan) >= 1024 && os.Getenv("REDIS_ARROW_FILTER_PLAN_HANDLES") == "1" {
		var nonce [16]byte
		if _, err := rand.Read(nonce[:]); err == nil {
			c.handle = "@" + hex.EncodeToString(nonce[:])
			plan = c.handle + ":" + plan
		}
	}
	batch, count, err := c.page(ctx, "ARROW.HASHFILTER.PAGE", scan.packed, plan)
	if err != nil && c.handle != "" && err.Error() == "ERR Arrow filter plan handle missing" {
		c.handle = ""
		batch, count, err = c.page(ctx, "ARROW.HASHFILTER.PAGE", scan.packed, scan.plan)
	}
	if err != nil {
		return nil, nil, err
	}
	if count == 0 {
		return nil, nil, nil
	}
	defer batch.Release()
	if batch.NumCols() != int64(len(scan.fields)+1) || batch.NumRows() > int64(count) {
		return nil, nil, errorf(adbc.StatusInvalidData, "invalid Arrow HASH cursor projection")
	}
	for i := 0; i < int(batch.NumCols()); i++ {
		field := batch.Schema().Field(i)
		name := "__key"
		if i > 0 {
			name = strconv.Itoa(i - 1)
		}
		if !arrow.TypeEqual(field.Type, arrow.BinaryTypes.Binary) || field.Name != name || field.Nullable != (i != 0) {
			return nil, nil, errorf(adbc.StatusInvalidData, "invalid Arrow HASH cursor field")
		}
	}
	column := batch.Column(0).(*array.Binary)
	keys := make([]string, column.Len())
	positions := make([]int, column.Len())
	values := make([][]any, column.Len())
	candidate := 0
	for i := range keys {
		key := string(column.Value(i))
		suffix, ok := strings.CutPrefix(key, c.prefix)
		id, err := strconv.ParseInt(suffix, 10, 64)
		for candidate < len(c.consumed) && int64(binary.BigEndian.Uint64(c.consumed[candidate:])) < id {
			candidate += 8
		}
		if column.IsNull(i) || !ok || err != nil || strconv.FormatInt(id, 10) != suffix ||
			candidate >= len(c.consumed) || int64(binary.BigEndian.Uint64(c.consumed[candidate:])) != id {
			return nil, nil, errorf(adbc.StatusInvalidData, "invalid Arrow HASH cursor row identity")
		}
		keys[i], positions[i] = key, i
		candidate += 8
	}
	materializeArrowHashRows(batch, positions, values)
	for i, row := range values {
		id, _ := replyString(row, 0)
		if id != strings.TrimPrefix(keys[i], c.prefix) {
			return nil, nil, errorf(adbc.StatusInvalidData, "invalid Arrow HASH cursor stored row identity")
		}
	}
	if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		m.computePages.Add(1)
		m.computeHashFilterPages.Add(1)
		if scan.antiBitmap {
			m.segmentSemiHashFilteredRows.Add(int64(count - len(keys)))
		}
		if scan.bitmap {
			m.computeBitmapPages.Add(1)
		}
		m.computeInputs.Add(int64(count))
		m.computeRows.Add(int64(len(keys)))
		if scan.membership {
			m.computeSemiJoinPages.Add(1)
		}
	}
	return it.keepReplies(keys, scan.fields, values)
}

func arrowCursorUnavailable(err error) bool {
	var native arrowSearchServerError
	if !errors.As(err, &native) {
		return false
	}
	return strings.HasPrefix(native.Error(), "ERR unknown command") ||
		native.Error() == "ERR invalid Arrow HASH cursor source" ||
		strings.Contains(native.Error(), "blocking")
}

// Aggregate consumers use the input count to validate and merge partial state.
func (c *arrowHashCursor) aggregate(ctx context.Context, it *scanIter, fields []string, plan arrowComputePlan, visit func(arrow.RecordBatch, []string) error) (bool, error) {
	packed, err := packArrowHashFields(append([]string{rowIDField, snapshotDeletedField}, fields...))
	if err != nil {
		return true, err
	}
	spec, err := json.Marshal(plan)
	if err != nil {
		return true, err
	}
	if len(spec)+len(packed) > arrowHashScanRequestBytes/4 {
		return false, nil
	}
	var rows [arrowCursorRows]string
	for !c.done {
		batch, count, err := c.page(ctx, "ARROW.HASHAGGREGATE.PAGE", packed, string(spec))
		if err != nil {
			if err.Error() == "ERR Arrow HASH aggregate value exceeds fixed-point budget" {
				return true, errArrowFixedBudget
			}
			if !c.begun && arrowCursorUnavailable(err) {
				return false, nil
			}
			return true, arrowHashReadError(ctx, "ARROW.HASHAGGREGATE.PAGE", err)
		}
		if count == 0 {
			break
		}
		err = visit(batch, rows[:count])
		output := batch.NumRows()
		batch.Release()
		if err != nil {
			return true, err
		}
		if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
			m.computePages.Add(1)
			m.computeFixedPages.Add(1)
			m.computeReductionPages.Add(1)
			m.computeInputs.Add(int64(count))
			m.computeRows.Add(output)
			if len(plan.Aggregate.Groups) > 0 {
				m.computeGroupedPages.Add(1)
			}
			if len(plan.Lookups) > 0 {
				m.computeJoinPages.Add(1)
			}
		}
	}
	return true, c.verify(ctx, it.store)
}
