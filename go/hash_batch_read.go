// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"strings"
	"sync/atomic"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

const (
	hashReadBatchRows     = 128
	hashBatchFields       = 128
	hashBatchRequestBytes = 64 << 10
	hashBatchReplyBytes   = 256 << 10
)

// The response has a conservative RESP framing allowance per cell/row. One
// temporary HMGET row can exceed the target; it is not returned or retained.
// A confirmed zero-row response selects the original one-row reader, preserving
// existing oversized-value semantics without accumulating a batch of such rows.
// All keys are explicit, canonical, same-slot physical managed row keys. The
// caller retains the statement pin and owns visibility/row-ID/tombstone checks.
const hashBatchReadLua = snapshotRowLayoutLua + `
if #KEYS<1 or #KEYS>128 or #ARGV<1 or #ARGV>128 then return redis.error_reply('invalid HASH read batch size') end
local request=256
for _,field in ipairs(ARGV) do request=request+#field+32 end
for _,key in ipairs(KEYS) do
 if not snapshot_row_key(key) then return redis.error_reply('invalid HASH read batch key') end
 request=request+#key+32
end
if request>65536 then return redis.error_reply('HASH read batch request exceeds budget') end
local function checked(...)
 local reply=redis.pcall(...)
 if type(reply)=='table' and reply.err then error('HASH read batch native command failed: '..reply.err) end
 return reply
end
local rows,bytes={},64
for _,key in ipairs(KEYS) do
 local row=checked('HMGET',key,unpack(ARGV))
 local size=32+#ARGV*32
 for _,v in ipairs(row) do if v~=false then size=size+#v end end
 if bytes+size>262144 then break end
 rows[#rows+1]=row;bytes=bytes+size
end
return {#rows,rows}
`

var hashBatchRead = newReadOnlyRedisFunction(hashBatchReadLua)

// hashBatchFlexMeasurement lets the opt-in measurement test admit Flex mode
// (docs/sdlc/changes/flex-hash-batch-measure). Nothing else sets it: Flex
// mode keeps the per-row HMGET reader.
var hashBatchFlexMeasurement atomic.Bool

func (s *store) hashBatchEligible(ctx context.Context, keys, fields []string) bool {
	scope := snapshotOf(ctx)
	if s.hashBatchReadsDisabled || !s.snapshots || s.flexEnabled() && !hashBatchFlexMeasurement.Load() || scope == nil || scope.store != s || scope.pin == nil || scope.write || scope.maintenance || len(keys) < 8 || len(fields) == 0 || len(fields) > hashBatchFields {
		return false
	}
	bytes := 256
	for _, field := range fields {
		bytes += len(field) + 32
	}
	if bytes > hashBatchRequestBytes/2 {
		return false
	}
	for _, key := range keys {
		if key == "" {
			continue
		}
		// Canonical escaping forbids a different first hash tag in the schema.
		// Therefore every admitted key is in the same {meta} Cluster slot.
		if snapshotRowPrefix(key) == "" || len(key)+bytes+32 > hashBatchRequestBytes {
			return false
		}
	}
	return true
}

func (s *store) legacyHashValues(ctx context.Context, keys, fields []string) ([][]any, error) {
	cmds, err := s.fetchHashCommands(ctx, keys, fields)
	if err != nil {
		return nil, err
	}
	return hashCommandValues(cmds)
}

// hashCommandValues returns each queued HMGET's reply. A nil command (an
// empty key) has no reply.
func hashCommandValues(cmds []*goredis.SliceCmd) ([][]any, error) {
	values := make([][]any, len(cmds))
	for i, cmd := range cmds {
		if cmd == nil {
			continue
		}
		var err error
		values[i], err = cmd.Result()
		if err != nil {
			return nil, wrapRedis(err, "failed to read rows")
		}
	}
	return values, nil
}

type hashReadBatch struct {
	positions []int
	cmd       *goredis.Cmd
}

func (s *store) fetchHashValues(ctx context.Context, keys, fields []string) ([][]any, error) {
	if conn := s.arrowHashConnection(ctx, keys); conn != nil {
		if window, _ := ctx.Value(arrowHashWindowKey{}).(*arrowHashWindow); window != nil {
			return window.fetch(ctx, conn, keys, fields)
		}
		return conn.fetchArrowHashValues(ctx, keys, fields)
	}
	if !s.hashBatchEligible(ctx, keys, fields) {
		return s.legacyHashValues(ctx, keys, fields)
	}
	out := make([][]any, len(keys))
	started := false
	pending := make([]int, 0, len(keys))
	for i, key := range keys {
		if key != "" {
			pending = append(pending, i)
		}
	}
	for len(pending) > 0 {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		pipe := s.redis(ctx).Pipeline()
		var batches []hashReadBatch
		for start := 0; start < len(pending); {
			bytes := 256
			for _, field := range fields {
				bytes += len(field) + 32
			}
			end := start
			// Bound expected reply size as well as keys and request bytes; the
			// server's actual reply budget remains decisive for variable values.
			rows := min(hashReadBatchRows, max(1, hashBatchReplyBytes/(64*len(fields))))
			for end < len(pending) && end-start < rows && bytes+len(keys[pending[end]])+32 <= hashBatchRequestBytes {
				bytes += len(keys[pending[end]]) + 32
				end++
			}
			args := hashBatchRead.Args(end - start)
			for _, pos := range pending[start:end] {
				args = append(args, keys[pos])
			}
			for _, field := range fields {
				args = append(args, field)
			}
			cmd := goredis.NewCmd(ctx, args...)
			cmd.SetFirstKeyPos(3)
			_ = pipe.Process(ctx, onceCmd{cmd})
			batches = append(batches, hashReadBatch{positions: pending[start:end], cmd: cmd})
			start = end
		}
		_, err := pipe.Exec(ctx)
		if err != nil {
			// Only definite top-level ACL refusals of every invocation may use
			// native per-key selectors. Successful/uncertain mixed outcomes abort.
			refused := !started && nativeBatchPermission(err)
			for _, b := range batches {
				refused = refused && nativeBatchPermission(b.cmd.Err())
			}
			if refused {
				return s.legacyHashValues(ctx, keys, fields)
			}
			return nil, wrapRedis(transportContextError(ctx, err), "HASH read batch failed; read was not replayed")
		}
		started = true
		next := make([]int, 0)
		for _, b := range batches {
			v, err := b.cmd.Slice()
			if err != nil {
				return nil, wrapRedis(err, "HASH read batch failed; read was not replayed")
			}
			if len(v) != 2 {
				return nil, errorf(adbc.StatusIO, "invalid HASH batch reply")
			}
			n, ok := v[0].(int64)
			rows, rowsOK := v[1].([]any)
			if !ok || !rowsOK || n < 0 || n > int64(len(b.positions)) || len(rows) != int(n) {
				return nil, errorf(adbc.StatusIO, "invalid HASH batch reply shape")
			}
			replyBytes := 64
			for i, raw := range rows {
				row, ok := raw.([]any)
				if !ok || len(row) != len(fields) {
					return nil, errorf(adbc.StatusIO, "invalid HASH batch row width")
				}
				replyBytes += 32 + 32*len(fields)
				for _, value := range row {
					if value != nil {
						text, ok := value.(string)
						if !ok {
							return nil, errorf(adbc.StatusIO, "invalid HASH batch field type")
						}
						replyBytes += len(text)
					}
				}
				if replyBytes > hashBatchReplyBytes {
					return nil, errorf(adbc.StatusIO, "HASH batch reply exceeds budget")
				}
				out[b.positions[i]] = row
			}
			if n == 0 {
				// Confirmed oversized first row, never a timeout/Nil/error reply.
				one, err := s.legacyHashValues(ctx, []string{keys[b.positions[0]]}, fields)
				if err != nil {
					return nil, err
				}
				out[b.positions[0]] = one[0]
				n = 1
			}
			next = append(next, b.positions[int(n):]...)
		}
		pending = next
	}
	return out, nil
}

func nativeBatchPermission(err error) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	return ok && strings.HasPrefix(native.Error(), "NOPERM ")
}
