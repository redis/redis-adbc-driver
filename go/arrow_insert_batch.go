// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
)

const arrowInsertLimitsCommand = "ARROW.HINSERT.LIMITS"
const maxArrowInsertBatchRows = 8192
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

// Negotiate before any write. Old modules or an ACL-hidden optional capability
// retain 128; transport failures/malformed replies stop instead of guessing.
// The declared destination key routes this read to the write's owning shard.
func (s *store) arrowInsertLimits(ctx context.Context, meta *tableMeta, key string, fields int, advertised bool) (int, int, error) {
	rows := s.requestedArrowInsertRows()
	if rows <= packedHashRows || !advertised {
		return min(rows, packedHashRows), packedHashRequestBytes, nil
	}
	route, err := unmanagedRowContext(ctx, meta, []string{key})
	if err != nil {
		return 0, 0, err
	}
	reply, err := once(route, s.redis(route), arrowInsertLimitsCommand, key).Slice()
	if err != nil {
		if arrowInsertLimitsRefused(err) {
			return min(rows, packedHashRows), packedHashRequestBytes, nil
		}
		return 0, 0, wrapRedis(transportContextError(ctx, err), "failed to read Arrow insert limits")
	}
	if len(reply) != 4 {
		return 0, 0, errorf(adbc.StatusIO, "invalid Arrow insert limits reply")
	}
	version, vok := reply[0].(int64)
	limit, lok := reply[1].(int64)
	bytes, bok := reply[2].(int64)
	cells, cok := reply[3].(int64)
	if fields < 1 || fields > packedHashFields || !vok || !lok || !bok || !cok || cells < 16384 || cells > 65536 || version != 1 || limit < 128 || limit > maxArrowInsertBatchRows || bytes < 1 || bytes > packedHashRequestBytes {
		return 0, 0, errorf(adbc.StatusIO, "invalid Arrow insert limits reply")
	}
	return min(rows, int(limit), int(cells)/fields), int(bytes), nil
}

func arrowInsertLimitsRefused(err error) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	if !ok {
		return false
	}
	text := strings.ToLower(native.Error())
	return strings.HasPrefix(text, "err unknown command 'arrow.hinsert.limits'") ||
		strings.HasPrefix(text, "noperm ") && strings.HasSuffix(text, "'arrow.hinsert.limits' command")
}
