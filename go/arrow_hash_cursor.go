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

const arrowCursorRows = 256

type arrowHashCursor struct {
	conn                  *connectionImpl
	directory, prefix     string
	index, query          string
	after, stop, expected int64
	begun, done           bool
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

func (c *arrowHashCursor) page(ctx context.Context, cmd, packed, plan string) (batch arrow.RecordBatch, count int, err error) {
	var last int64
	var more bool
	request := arrowHashRequest{args: []string{
		cmd, c.directory, c.prefix, c.index, c.query,
		strconv.FormatInt(c.after, 10), strconv.FormatInt(c.stop, 10), packed, plan,
	}}
	replies, err := c.conn.requestArrowHashBatch(ctx, []arrowHashRequest{request}, func(_ int, r io.Reader) error {
		var header [12]byte
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return err
		}
		last = int64(binary.BigEndian.Uint64(header[:8]))
		flags := binary.BigEndian.Uint32(header[8:])
		more = flags&(1<<31) != 0
		count = int(flags & ((1 << 31) - 1))
		if count > arrowCursorRows || more && count == 0 || last > c.stop || last < c.after || count != 0 && last == c.after {
			return errorf(adbc.StatusInvalidData, "invalid Arrow HASH cursor position")
		}
		if count == 0 {
			return nil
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
	c.after = last
	c.done = !more || last == c.stop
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
	prev := c.after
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
	for i := range keys {
		key := string(column.Value(i))
		suffix, ok := strings.CutPrefix(key, c.prefix)
		id, err := strconv.ParseInt(suffix, 10, 64)
		if column.IsNull(i) || !ok || err != nil || id <= prev || id > c.after || strconv.FormatInt(id, 10) != suffix {
			return nil, nil, errorf(adbc.StatusInvalidData, "invalid Arrow HASH cursor row identity")
		}
		keys[i], positions[i], prev = key, i, id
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
