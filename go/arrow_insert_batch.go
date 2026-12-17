// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/apache/arrow-adbc/go/adbc"
)

const arrowInsertLimitsCommand = "ARROW.LIMITS"
const maxArrowInsertBatchRows = 16384
const fastestArrowInsertBatchRows = 4096 // Two-host Software 4x QPF throughput/latency evidence: benchmarks/insert-batches.

func parseArrowInsertBatchRows(value string) (int, error) {
	if value == "auto" {
		return 0, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > maxArrowInsertBatchRows {
		return 0, errorf(adbc.StatusInvalidArgument, "%s must be auto or 1 through %d", OptionStringArrowInsertBatchRows, maxArrowInsertBatchRows)
	}
	return n, nil
}

func arrowInsertBatchRowsName(rows int) string {
	if rows == 0 {
		return "auto"
	}
	return strconv.Itoa(rows)
}

func (s *store) requestedArrowInsertRows() int {
	if s.arrowInsertBatchRows > 0 {
		return s.arrowInsertBatchRows
	}
	if s.standardArrowProfile {
		return packedHashRows
	}
	return fastestArrowInsertBatchRows
}

// Discover on the owning shard before each request, including small batches.
// Discovery is required: refusals and uncertain replies stop without guessing.
func (s *store) arrowInsertLimits(ctx context.Context, meta *tableMeta, key string, fields int) (int, int, error) {
	if fields < 1 || fields > packedHashFields {
		return 0, 0, errorf(adbc.StatusInvalidArgument, "invalid Arrow insert field count")
	}
	route, err := unmanagedRowContext(ctx, meta, []string{key})
	if err != nil {
		return 0, 0, err
	}
	reply, err := once(route, s.redis(route), arrowInsertLimitsCommand, key).Text()
	if err != nil {
		return 0, 0, wrapRedis(transportContextError(ctx, err), "failed to read Arrow insert limits")
	}
	var limits struct {
		Version int64 `json:"version"`
		Rows    int64 `json:"hash-insert-max-rows"`
		Bytes   int64 `json:"bulk-request-max-bytes"`
		Values  int64 `json:"bulk-max-array-values"`
	}
	if len(reply) > 64<<10 || json.Unmarshal([]byte(reply), &limits) != nil || limits.Version != 1 ||
		limits.Rows < 128 || limits.Rows > maxArrowInsertBatchRows || limits.Bytes < 1024 || limits.Bytes > 64<<20 ||
		limits.Values < 1 || limits.Values > 16777216 {
		return 0, 0, errorf(adbc.StatusIO, "invalid Arrow insert limits metadata")
	}
	rows := min(s.requestedArrowInsertRows(), int(limits.Rows), int(limits.Values)/fields)
	if rows == 0 {
		return 0, 0, errorf(adbc.StatusInvalidArgument, "Arrow array value budget cannot fit a source row")
	}
	if d, _ := ctx.Value(diagnosticsContextKey{}).(*executionDiagnostics); d != nil {
		d.recordArrowModuleLimits(reply)
	}
	return rows, int(limits.Bytes), nil
}
