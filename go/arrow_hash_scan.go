// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
)

// OptionStringScanTransport selects the row payload transport for managed SQL reads.
const OptionStringScanTransport = "adbc.redis.scan_transport"

// OptionStringArrowScanMetrics reports completed data-plane work for the latest SELECT.
const OptionStringArrowScanMetrics = "adbc.redis.arrow_scan_metrics"

const (
	arrowHashScanRows         = 256
	arrowHashPipelinePages    = 8
	arrowHashScanFields       = 512
	arrowHashScanRequestBytes = 1 << 20
	arrowHashScanReplyBytes   = 8 << 20
)

type arrowHashScanKey struct{}

type arrowHashScanMetricsKey struct{}

type arrowHashScanMetrics struct {
	projectedPages, fullPages, rows, ipcBytes atomic.Int64
	requestNanos, decodeNanos, wireBatches    atomic.Int64
	columnarPages                             atomic.Int64
}

func (m *arrowHashScanMetrics) json() string {
	if m == nil {
		return "{}"
	}
	b, _ := json.Marshal(map[string]int64{
		"hmget_pages": m.projectedPages.Load(), "hgetall_pages": m.fullPages.Load(),
		"rows": m.rows.Load(), "ipc_bytes": m.ipcBytes.Load(),
		"request_ns": m.requestNanos.Load(), "decode_ns": m.decodeNanos.Load(),
		"wire_batches": m.wireBatches.Load(), "columnar_pages": m.columnarPages.Load(),
	})
	return string(b)
}

func (s *store) arrowHashConnection(ctx context.Context, keys []string) *connectionImpl {
	conn, _ := ctx.Value(arrowHashScanKey{}).(*connectionImpl)
	if conn == nil {
		return nil
	}
	scope := snapshotOf(ctx)
	if scope == nil || scope.store != s || scope.pin == nil || scope.write || scope.maintenance {
		return nil
	}
	for _, key := range keys {
		if key != "" && snapshotRowPrefix(key) == "" {
			return nil
		}
	}
	return conn
}

// fetchArrowHashValues adapts the columnar reply for SQL operators still using
// row-oriented inputs. Simple snapshot projections can consume it directly.
func (c *connectionImpl) fetchArrowHashValues(ctx context.Context, keys, fields []string) ([][]any, error) {
	out := make([][]any, len(keys))
	err := c.fetchArrowHashPages(ctx, keys, fields, func(record arrow.RecordBatch, positions []int) error {
		materializeArrowHashRows(record, positions, out)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func packArrowHashFields(fields []string) (string, error) {
	if len(fields) == 0 || len(fields) > arrowHashScanFields {
		return "", errorf(adbc.StatusInvalidArgument, "ARROW.HMGET requires 1 to %d fields", arrowHashScanFields)
	}
	var packed []byte
	for _, field := range fields {
		if len(field) > 65535 || len(packed)+2+len(field) >= arrowHashScanRequestBytes {
			return "", errorf(adbc.StatusInvalidArgument, "ARROW.HMGET field list exceeds its request budget")
		}
		packed = binary.BigEndian.AppendUint16(packed, uint16(len(field)))
		packed = append(packed, field...)
	}
	return string(packed), nil
}

type arrowHashRequest struct {
	args      []string
	positions []int
}

func projectedArrowHashRequest(packed string, keys []string, positions []int) arrowHashRequest {
	args := make([]string, 2, len(positions)+2)
	args[0], args[1] = "ARROW.HMGET", packed
	for _, i := range positions {
		args = append(args, keys[i])
	}
	return arrowHashRequest{args: args, positions: positions}
}

func (c *connectionImpl) fetchArrowHashPages(ctx context.Context, keys, fields []string, consume func(arrow.RecordBatch, []int) error) error {
	packed, err := packArrowHashFields(fields)
	if err != nil {
		return err
	}
	requests := make([]arrowHashRequest, 0, arrowHashPipelinePages)
	batchBytes := 0
	for start := 0; start < len(keys); {
		end, size := start, len(packed)
		positions := make([]int, 0, min(arrowHashScanRows, len(keys)-start))
		for end < len(keys) && len(positions) < arrowHashScanRows && size+len(keys[end]) <= arrowHashScanRequestBytes {
			if keys[end] != "" {
				size += len(keys[end])
				positions = append(positions, end)
			}
			end++
		}
		if start == end {
			return errorf(adbc.StatusInvalidArgument, "ARROW.HMGET key exceeds its request budget")
		}
		if len(positions) != 0 {
			if len(requests) == cap(requests) || len(requests) > 0 && batchBytes+size > arrowHashScanRequestBytes {
				if err := c.consumeArrowHashRequests(ctx, packed, keys, len(fields), requests, consume); err != nil {
					return err
				}
				clear(requests)
				requests, batchBytes = requests[:0], 0
			}
			requests = append(requests, projectedArrowHashRequest(packed, keys, positions))
			batchBytes += size
		}
		start = end
	}
	return c.consumeArrowHashRequests(ctx, packed, keys, len(fields), requests, consume)
}

func (c *connectionImpl) consumeArrowHashRequests(ctx context.Context, packed string, keys []string, fields int, requests []arrowHashRequest, consume func(arrow.RecordBatch, []int) error) error {
	replies, err := c.requestArrowHashBatch(ctx, requests)
	if err != nil {
		return arrowHashReadError(ctx, "ARROW.HMGET", err)
	}
	for i, reply := range replies {
		positions := requests[i].positions
		if reply.err != nil {
			if reply.err.Error() == "ERR Arrow HASH read exceeds reply budget" && len(positions) > 1 {
				// The socket has already been drained. Split only the command
				// that Redis explicitly refused and preserve input row order.
				mid := len(positions) / 2
				halves := []arrowHashRequest{
					projectedArrowHashRequest(packed, keys, positions[:mid]),
					projectedArrowHashRequest(packed, keys, positions[mid:]),
				}
				if err := c.consumeArrowHashRequests(ctx, packed, keys, fields, halves, consume); err != nil {
					return err
				}
				continue
			}
			return arrowHashReadError(ctx, "ARROW.HMGET", reply.err)
		}
		start := time.Now()
		record, err := readArrowHashPage(reply.payload, keys, positions, fields)
		if err != nil {
			return err
		}
		recordArrowHashMetrics(ctx, true, len(positions), len(reply.payload), time.Since(start))
		err = consume(record, positions)
		record.Release()
		if err != nil {
			return err
		}
		replies[i].payload = nil
	}
	return cancelled(ctx)
}

type arrowHashReply struct {
	payload []byte
	err     error // a complete Redis error reply, which does not desynchronize RESP
}

func (c *connectionImpl) requestArrowHashBatch(ctx context.Context, requests []arrowHashRequest) ([]arrowHashReply, error) {
	if len(requests) == 0 {
		return nil, nil
	}
	start := time.Now()
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if metrics != nil {
		defer func() { metrics.requestNanos.Add(int64(time.Since(start))) }()
	}
	wire, err := c.leaseArrowSearch(ctx)
	if err != nil {
		return nil, err
	}
	reusable := false
	defer func() { c.arrowSearchPool.release(wire, reusable) }()
	commands := make([][]string, len(requests))
	for i, req := range requests {
		commands[i] = req.args
	}
	if err := wire.sendDirect(ctx, commands); err != nil {
		return nil, err
	}
	if metrics != nil {
		metrics.wireBatches.Add(1)
	}
	replies := make([]arrowHashReply, len(requests))
	for i, req := range requests {
		payload, err := wire.readIPC(req.args[0], arrowHashScanReplyBytes)
		if _, complete := err.(arrowSearchServerError); err != nil && !complete {
			return nil, err
		}
		replies[i] = arrowHashReply{payload: payload, err: err}
	}
	reusable = true
	return replies, nil
}

func arrowHashReadError(ctx context.Context, command string, err error) error {
	if ctxErr := cancelled(ctx); ctxErr != nil {
		return ctxErr
	}
	if native, ok := err.(arrowSearchServerError); ok {
		switch {
		case strings.HasPrefix(native.Error(), "ERR unknown command"):
			return errorf(adbc.StatusNotImplemented, "Arrow scan transport requires the Apache Arrow Redis module with %s", command)
		case strings.HasPrefix(native.Error(), "NOPERM "):
			return errorf(adbc.StatusUnauthorized, "%s: %v", command, native)
		}
	}
	var status adbc.Error
	if errors.As(err, &status) {
		return status
	}
	return errorf(adbc.StatusIO, "%s failed: %v", command, err)
}

func recordArrowHashMetrics(ctx context.Context, projected bool, rows, size int, elapsed time.Duration) {
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		if projected {
			metrics.projectedPages.Add(1)
		} else {
			metrics.fullPages.Add(1)
		}
		metrics.rows.Add(int64(rows))
		metrics.ipcBytes.Add(int64(size))
		metrics.decodeNanos.Add(int64(elapsed))
	}
	if d, _ := ctx.Value(diagnosticsContextKey{}).(*executionDiagnostics); d != nil {
		d.arrowHashPages.Add(1)
		d.arrowHashRows.Add(int64(rows))
	}
}

func decodeArrowHashPage(payload []byte, keys []string, positions []int, fields int, out [][]any) error {
	record, err := readArrowHashPage(payload, keys, positions, fields)
	if err != nil {
		return err
	}
	defer record.Release()
	materializeArrowHashRows(record, positions, out)
	return nil
}

func readArrowHashPage(payload []byte, keys []string, positions []int, fields int) (arrow.RecordBatch, error) {
	invalid := func() (arrow.RecordBatch, error) {
		return nil, errorf(adbc.StatusInvalidData, "invalid ARROW.HMGET IPC page")
	}
	wire, reader, err := readHashScanIPC(payload)
	if err != nil {
		return invalid()
	}
	defer reader.Release()
	schema := reader.Schema()
	if schema.NumFields() != fields+1 || schema.Field(0).Name != "__key" || schema.Field(0).Nullable {
		return invalid()
	}
	for i, field := range schema.Fields() {
		if !arrow.TypeEqual(field.Type, arrow.BinaryTypes.Binary) ||
			i > 0 && (field.Name != strconv.Itoa(i-1) || !field.Nullable) {
			return invalid()
		}
	}
	if !reader.Next() || reader.RecordBatch().NumRows() != int64(len(positions)) {
		return invalid()
	}
	record := reader.RecordBatch()
	keyColumn := record.Column(0).(*array.Binary)
	for row, pos := range positions {
		if keyColumn.IsNull(row) || string(keyColumn.Value(row)) != keys[pos] {
			return invalid()
		}
	}
	record.Retain()
	if reader.Next() || reader.Err() != nil || wire.Len() != 0 {
		record.Release()
		return invalid()
	}
	return record, nil
}

func materializeArrowHashRows(record arrow.RecordBatch, positions []int, out [][]any) {
	columns := make([]*array.Binary, int(record.NumCols())-1)
	for i := range columns {
		columns[i] = record.Column(i + 1).(*array.Binary)
	}
	for row, pos := range positions {
		values := make([]any, len(columns))
		for i, column := range columns {
			if !column.IsNull(row) {
				values[i] = string(column.Value(row))
			}
		}
		out[pos] = values
	}
}

// Each command retains the atomic whole-HASH image and uses one key so
// Redis Software can route unrelated live keys independently.
func (c *connectionImpl) readFullArrowHashes(ctx context.Context, keys []string, external bool) ([]aggRow, error) {
	out := make([]aggRow, len(keys))
	for start := 0; start < len(keys); {
		end, size := start, 0
		requests := make([]arrowHashRequest, 0, min(len(keys)-start, arrowHashPipelinePages))
		for end < len(keys) && len(requests) < cap(requests) && (end == start || size+len(keys[end]) <= arrowHashScanRequestBytes) {
			key := keys[end]
			requests = append(requests, arrowHashRequest{args: []string{"ARROW.HGETALL", key}})
			size += len(key)
			end++
		}
		replies, err := c.requestArrowHashBatch(ctx, requests)
		if err != nil {
			return nil, arrowHashReadError(ctx, "ARROW.HGETALL", err)
		}
		for offset, reply := range replies {
			if reply.err != nil {
				if external && strings.HasPrefix(reply.err.Error(), "WRONGTYPE ") {
					continue
				}
				return nil, arrowHashReadError(ctx, "ARROW.HGETALL", reply.err)
			}
			started := time.Now()
			row, err := decodeFullArrowHash(reply.payload)
			if err != nil {
				return nil, err
			}
			rows := 0
			if row != nil {
				rows = 1
				if external {
					row[keyField] = keys[start+offset]
				}
			}
			out[start+offset] = row
			recordArrowHashMetrics(ctx, false, rows, len(reply.payload), time.Since(started))
		}
		start = end
	}
	return out, cancelled(ctx)
}

func decodeFullArrowHash(payload []byte) (aggRow, error) {
	invalid := func() error { return errorf(adbc.StatusInvalidData, "invalid ARROW.HGETALL IPC page") }
	wire, reader, err := readHashScanIPC(payload)
	if err != nil {
		return nil, invalid()
	}
	defer reader.Release()
	schema := reader.Schema()
	if schema.NumFields() != 2 ||
		schema.Field(0).Name != "field" || schema.Field(1).Name != "value" {
		return nil, invalid()
	}
	for _, field := range schema.Fields() {
		if field.Nullable || !arrow.TypeEqual(field.Type, arrow.BinaryTypes.Binary) {
			return nil, invalid()
		}
	}
	if !reader.Next() {
		return nil, invalid()
	}
	record := reader.RecordBatch()
	fields, values := record.Column(0).(*array.Binary), record.Column(1).(*array.Binary)
	var row aggRow
	if fields.Len() > 0 {
		row = make(aggRow, fields.Len())
	}
	for i := range fields.Len() {
		if fields.IsNull(i) || values.IsNull(i) {
			return nil, invalid()
		}
		field := string(fields.Value(i))
		if _, repeated := row[field]; repeated {
			return nil, invalid()
		}
		row[field] = string(values.Value(i))
	}
	if reader.Next() || reader.Err() != nil || wire.Len() != 0 {
		return nil, invalid()
	}
	return row, nil
}

func readHashScanIPC(payload []byte) (*bytes.Reader, *ipc.Reader, error) {
	end := []byte{0xff, 0xff, 0xff, 0xff, 0, 0, 0, 0}
	if len(payload) > arrowHashScanReplyBytes || !bytes.HasSuffix(payload, end) {
		return nil, nil, errorf(adbc.StatusInvalidData, "incomplete Arrow HASH read IPC stream")
	}
	wire := bytes.NewReader(payload)
	reader, err := ipc.NewReader(wire, ipc.WithMetadataSizeLimit(arrowHashScanReplyBytes),
		ipc.WithBodySizeLimit(arrowHashScanReplyBytes))
	return wire, reader, err
}
