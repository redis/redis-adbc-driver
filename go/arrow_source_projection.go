// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"bytes"
	"context"
	"io"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

const arrowSourceProjectionCommand = "ARROW.HMGET.PRESENT"

// readArrowSourceInputs retains the source image's presence bit even when
// every requested field is absent. The existing full-HASH reader handles
// keys without a proven common tag and complete native refusals.
func (r *unmanagedProjectionRead) readArrowSourceInputs(ctx context.Context, c *connectionImpl, keys []string) ([]unmanagedProjectionInput, error) {
	direct, _ := c.store.client.(*directRedisClient)
	if direct == nil || !direct.hashPresent || c.store.standardArrowProfile || len(r.fields) == 0 ||
		!arrowProfileOptimization(ctx, "REDIS_ADBC_ARROW_SOURCE_PROJECTION") {
		return r.nativeInputs(ctx, keys)
	}
	packed, err := packArrowHashFields(r.fields)
	if err != nil {
		return r.nativeInputs(ctx, keys)
	}
	out := make([]unmanagedProjectionInput, len(keys))
	for start := 0; start < len(keys); {
		tag := sourceInsertHashTag(keys[start])
		end, size := start+1, len(packed)+len(keys[start])
		for end < len(keys) && end-start < 128 && size+len(keys[end]) <= arrowHashScanRequestBytes &&
			sourceInsertHashTag(keys[end]) == tag {
			size += len(keys[end])
			end++
		}
		// Coalesce consecutive ineligible keys into the normal pipeline. A
		// different tag for each row should not create one socket exchange per row.
		if tag == "" || end-start == 1 {
			for end < len(keys) && end-start < 128 && size+len(keys[end]) <= arrowHashScanRequestBytes {
				next := sourceInsertHashTag(keys[end])
				if next != "" && end+1 < len(keys) && sourceInsertHashTag(keys[end+1]) == next {
					break
				}
				size += len(keys[end])
				end++
			}
			tag = ""
		}
		window := keys[start:end]
		if tag != "" && len(window) > 1 {
			req := arrowHashRequest{args: append([]string{arrowSourceProjectionCommand, packed}, window...)}
			var present int
			replies, err := c.requestArrowHashBatch(ctx, []arrowHashRequest{req}, func(_ int, payload io.Reader) error {
				var decodeErr error
				present, decodeErr = decodeArrowSourceProjection(payload, window, len(r.fields), out[start:end])
				return decodeErr
			})
			if err != nil {
				return nil, arrowHashReadError(ctx, arrowSourceProjectionCommand, err)
			}
			reply := replies[0]
			if reply.err == nil {
				recordArrowHashMetrics(ctx, true, present, reply.bytes, reply.decode)
				start = end
				continue
			}
			if !arrowSourceProjectionRefusal(reply.err) {
				return nil, arrowHashReadError(ctx, arrowSourceProjectionCommand, reply.err)
			}
		}
		fallback, err := r.nativeInputs(ctx, window)
		if err != nil {
			return nil, err
		}
		copy(out[start:end], fallback)
		start = end
	}
	return out, cancelled(ctx)
}

func arrowSourceProjectionRefusal(err error) bool {
	native, ok := err.(arrowSearchServerError)
	if !ok {
		return false
	}
	message := native.Error()
	return optionalArrowComputeRefusal(native) || strings.HasPrefix(message, "WRONGTYPE ") ||
		strings.HasPrefix(message, "CROSSSLOT ") ||
		message == "ERR Arrow HASH read exceeds request budget" ||
		message == "ERR Arrow HASH read exceeds reply budget" ||
		message == "ERR Arrow HASH array value limit exceeded"
}

func decodeArrowSourceProjection(payload io.Reader, keys []string, fields int, out []unmanagedProjectionInput) (int, error) {
	invalid := func() (int, error) {
		return 0, errorf(adbc.StatusInvalidData, "invalid ARROW.HMGET.PRESENT IPC page")
	}
	wire, reader, err := readHashScanIPC(payload)
	if err != nil {
		return invalid()
	}
	defer reader.Release()
	schema := reader.Schema()
	if schema.NumFields() != fields+2 ||
		!sourceProjectionColumn(schema.Field(0), "__key", arrow.BinaryTypes.Binary, false) ||
		!sourceProjectionColumn(schema.Field(1), "__present", arrow.FixedWidthTypes.Boolean, false) {
		return invalid()
	}
	for i := 0; i < fields; i++ {
		if !sourceProjectionColumn(schema.Field(i+2), strconv.Itoa(i), arrow.BinaryTypes.Binary, true) {
			return invalid()
		}
	}
	if !reader.Next() || reader.RecordBatch().NumRows() != int64(len(keys)) {
		return invalid()
	}
	record := reader.RecordBatch()
	keyColumn := record.Column(0).(*array.Binary)
	presentColumn := record.Column(1).(*array.Boolean)
	columns := make([]*array.Binary, fields)
	for i := range columns {
		columns[i] = record.Column(i + 2).(*array.Binary)
	}
	var present int
	for i, key := range keys {
		if keyColumn.IsNull(i) || presentColumn.IsNull(i) || !bytes.Equal(keyColumn.Value(i), []byte(key)) {
			return invalid()
		}
		if !presentColumn.Value(i) {
			for _, column := range columns {
				if !column.IsNull(i) {
					return invalid()
				}
			}
			continue
		}
		values := make([]any, fields)
		for j, column := range columns {
			if !column.IsNull(i) {
				values[j] = string(column.Value(i))
			}
		}
		out[i].values = values
		present++
	}
	if reader.Next() || reader.Err() != nil || !wire.complete() {
		return invalid()
	}
	return present, nil
}

func sourceProjectionColumn(f arrow.Field, name string, typ arrow.DataType, nullable bool) bool {
	return f.Name == name && f.Nullable == nullable && arrow.TypeEqual(f.Type, typ)
}
