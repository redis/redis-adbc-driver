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
	arrowHashScanFields       = 512
	arrowHashScanRequestBytes = 1 << 20
	arrowHashScanReplyBytes   = 8 << 20
)

type arrowHashScanKey struct{}

type arrowHashScanMetricsKey struct{}

type arrowHashScanMetrics struct {
	projectedPages, fullPages, rows, ipcBytes atomic.Int64
	requestNanos, decodeNanos                 atomic.Int64
}

func (m *arrowHashScanMetrics) json() string {
	if m == nil {
		return "{}"
	}
	b, _ := json.Marshal(map[string]int64{
		"hmget_pages": m.projectedPages.Load(), "hgetall_pages": m.fullPages.Load(),
		"rows": m.rows.Load(), "ipc_bytes": m.ipcBytes.Load(),
		"request_ns": m.requestNanos.Load(), "decode_ns": m.decodeNanos.Load(),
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

func (c *connectionImpl) fetchArrowHashValues(ctx context.Context, keys, fields []string) ([][]any, error) {
	if len(fields) == 0 || len(fields) > arrowHashScanFields {
		return nil, errorf(adbc.StatusInvalidArgument, "ARROW.HMGET requires 1 to %d fields", arrowHashScanFields)
	}
	var packed []byte
	for _, field := range fields {
		if len(field) > 65535 || len(packed)+2+len(field) >= arrowHashScanRequestBytes {
			return nil, errorf(adbc.StatusInvalidArgument, "ARROW.HMGET field list exceeds its request budget")
		}
		packed = binary.BigEndian.AppendUint16(packed, uint16(len(field)))
		packed = append(packed, field...)
	}
	out := make([][]any, len(keys))
	for start := 0; start < len(keys); {
		end, size, count := start, len(packed), 0
		for end < len(keys) && count < arrowHashScanRows && size+len(keys[end]) <= arrowHashScanRequestBytes {
			if keys[end] != "" {
				size += len(keys[end])
				count++
			}
			end++
		}
		if start == end {
			return nil, errorf(adbc.StatusInvalidArgument, "ARROW.HMGET key exceeds its request budget")
		}
		if count != 0 {
			if err := c.fetchArrowHashPage(ctx, string(packed), keys[start:end], len(fields), out[start:end]); err != nil {
				return nil, err
			}
		}
		start = end
	}
	return out, nil
}

func (c *connectionImpl) fetchArrowHashPage(ctx context.Context, packed string, keys []string, fields int, out [][]any) error {
	if err := cancelled(ctx); err != nil {
		return err
	}
	args := make([]string, 2, len(keys)+2)
	args[0], args[1] = "ARROW.HMGET", packed
	positions := make([]int, 0, len(keys))
	for i, key := range keys {
		if key != "" {
			args = append(args, key)
			positions = append(positions, i)
		}
	}
	if len(positions) == 0 {
		return nil
	}
	payload, err := c.requestArrowHashPage(ctx, args)
	if err != nil {
		if ctxErr := cancelled(ctx); ctxErr != nil {
			return ctxErr
		}
		if native, ok := err.(arrowSearchServerError); ok {
			switch {
			case native.Error() == "ERR Arrow HASH read exceeds reply budget" && len(positions) > 1:
				mid := positions[len(positions)/2]
				if err := c.fetchArrowHashPage(ctx, packed, keys[:mid], fields, out[:mid]); err != nil {
					return err
				}
				return c.fetchArrowHashPage(ctx, packed, keys[mid:], fields, out[mid:])
			case strings.HasPrefix(native.Error(), "ERR unknown command"):
				return errorf(adbc.StatusNotImplemented, "Arrow scan transport requires the Apache Arrow Redis module with ARROW.HMGET")
			case strings.HasPrefix(native.Error(), "NOPERM "):
				return errorf(adbc.StatusUnauthorized, "ARROW.HMGET: %v", native)
			}
		}
		var status adbc.Error
		if errors.As(err, &status) {
			return status
		}
		return errorf(adbc.StatusIO, "ARROW.HMGET failed: %v", err)
	}
	start := time.Now()
	if err := decodeArrowHashPage(payload, keys, positions, fields, out); err != nil {
		return err
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.projectedPages.Add(1)
		metrics.rows.Add(int64(len(positions)))
		metrics.ipcBytes.Add(int64(len(payload)))
		metrics.decodeNanos.Add(int64(time.Since(start)))
	}
	if d, _ := ctx.Value(diagnosticsContextKey{}).(*executionDiagnostics); d != nil {
		d.arrowHashPages.Add(1)
		d.arrowHashRows.Add(int64(len(positions)))
	}
	return cancelled(ctx)
}

func (c *connectionImpl) requestArrowHashPage(ctx context.Context, args []string) ([]byte, error) {
	start := time.Now()
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		defer func() { metrics.requestNanos.Add(int64(time.Since(start))) }()
	}
	wire, err := c.leaseArrowSearch(ctx)
	if err != nil {
		return nil, err
	}
	payload, err := wire.requestIPC(ctx, args, arrowHashScanReplyBytes)
	_, completeErrorReply := err.(arrowSearchServerError)
	c.arrowSearchPool.release(wire, err == nil || completeErrorReply)
	return payload, err
}

func decodeArrowHashPage(payload []byte, keys []string, positions []int, fields int, out [][]any) error {
	invalid := func() error { return errorf(adbc.StatusInvalidData, "invalid ARROW.HMGET IPC page") }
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
	columns := make([]*array.Binary, fields)
	for i := range columns {
		columns[i] = record.Column(i + 1).(*array.Binary)
	}
	for row, pos := range positions {
		if keyColumn.IsNull(row) || !bytes.Equal(keyColumn.Value(row), []byte(keys[pos])) {
			return invalid()
		}
		values := make([]any, fields)
		for i, column := range columns {
			if !column.IsNull(row) {
				values[i] = string(column.Value(row))
			}
		}
		out[pos] = values
	}
	if reader.Next() || reader.Err() != nil || wire.Len() != 0 {
		return invalid()
	}
	return nil
}

// readFullArrowHashes preserves the application's atomic whole-HASH images.
// Each command has one key, so Redis Software can route unrelated live keys
// independently. Callers retain their existing identity and predicate checks.
func (c *connectionImpl) readFullArrowHashes(ctx context.Context, keys []string, external bool) ([]aggRow, error) {
	out := make([]aggRow, len(keys))
	for i, key := range keys {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		payload, err := c.requestArrowHashPage(ctx, []string{"ARROW.HGETALL", key})
		if err != nil {
			if ctxErr := cancelled(ctx); ctxErr != nil {
				return nil, ctxErr
			}
			if native, ok := err.(arrowSearchServerError); ok {
				switch {
				case external && strings.HasPrefix(native.Error(), "WRONGTYPE "):
					continue
				case strings.HasPrefix(native.Error(), "ERR unknown command"):
					return nil, errorf(adbc.StatusNotImplemented, "Arrow scan transport requires the Apache Arrow Redis module with ARROW.HGETALL")
				case strings.HasPrefix(native.Error(), "NOPERM "):
					return nil, errorf(adbc.StatusUnauthorized, "ARROW.HGETALL: %v", native)
				}
			}
			return nil, errorf(adbc.StatusIO, "ARROW.HGETALL failed: %v", err)
		}
		start := time.Now()
		row, err := decodeFullArrowHash(payload)
		if err != nil {
			return nil, err
		}
		if external && row != nil {
			row[keyField] = key
		}
		out[i] = row
		if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
			metrics.fullPages.Add(1)
			metrics.ipcBytes.Add(int64(len(payload)))
			metrics.decodeNanos.Add(int64(time.Since(start)))
			if row != nil {
				metrics.rows.Add(1)
			}
		}
		if d, _ := ctx.Value(diagnosticsContextKey{}).(*executionDiagnostics); d != nil {
			d.arrowHashPages.Add(1)
			if row != nil {
				d.arrowHashRows.Add(1)
			}
		}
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
