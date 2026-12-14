// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"

	"github.com/apache/arrow-adbc/go/adbc"
)

const liveInsertBatchRows = 128
const liveInsertBatchBytes = 1 << 20
const liveInsertBatchFieldArgs = 2048

// The registry and rows are declared keys. There is no interleaving between
// comparing the registration and creating rows in this shard command.
const liveInsertBatchLua = `
if #KEYS<2 or #KEYS>129 or #ARGV<5 then return redis.error_reply('ERR invalid live INSERT batch') end
if redis.call('HGET',KEYS[1],ARGV[1])~=ARGV[2] then return {0,'changed',''} end
local starts,stops,at={},{},3
for i=2,#KEYS do
 local n=tonumber(ARGV[at])
 if not n or n<2 or n>2048 or n%2~=0 then return redis.error_reply('ERR invalid live INSERT fields') end
 starts[i]=at+1
 stops[i]=at+n
 at=at+n+1
end
if at~=#ARGV+1 then return redis.error_reply('ERR invalid live INSERT length') end
for i=2,#KEYS do
 local exists=redis.pcall('EXISTS',KEYS[i])
 if type(exists)=='table' then return {i-2,'error',exists.err} end
 if exists~=0 then return {i-2,'collision',''} end
 local inserted=redis.pcall('HSET',KEYS[i],unpack(ARGV,starts[i],stops[i]))
 if type(inserted)=='table' then return {i-2,'error',inserted.err} end
end
return {#KEYS-1,'ok',''}
`

var liveInsertBatch = newRedisFunction(liveInsertBatchLua)

// A definite routing or command ACL refusal can use the single-key writer.
// An uncertain reply stops the statement before it sends additional rows.
func (s *store) writeLiveInsertBatches(ctx context.Context, meta *tableMeta, rows [][]Value, ki int) (int64, error) {
	if !s.liveExecution || s.flexEnabled() || len(rows) < 2 {
		return 0, nil
	}
	ref := liveRefOf(meta)
	registry := ref.registry()
	raw, err := s.liveIdentity(ctx, meta)
	if err != nil {
		return 0, err
	}
	var written int64
	for start := 0; start < len(rows); {
		if err := cancelled(ctx); err != nil {
			return written, err
		}
		keys := []string{registry}
		args := []any{meta.Name, raw}
		size := rowCallSize(args) + len(registry)
		for _, row := range rows[start:min(len(rows), start+liveInsertBatchRows)] {
			key := row[ki].S
			fields := keyRowInsertFields(meta, ki, row)
			rowBytes := functionArgBytes(fields) + len(key) + 32*(len(fields)+3)
			if len(fields) > liveInsertBatchFieldArgs || size+rowBytes > liveInsertBatchBytes {
				break
			}
			keys = append(keys, key)
			args = append(args, len(fields))
			args = append(args, fields...)
			size += rowBytes
		}
		if len(keys) < 2 {
			return written, nil
		}
		reply, err := liveInsertBatch.Run(ctx, s.client, keys, args...).Slice()
		if err != nil {
			if redisCrossSlotRefusal(err) || liveFCALLRefused(err) {
				return written, nil
			}
			return written, wrapRedis(transportContextError(ctx, err), "live INSERT batch failed; source writes may be partially applied")
		}
		if len(reply) != 3 {
			return written, errorf(adbc.StatusIO, "invalid live INSERT batch reply")
		}
		count, ok := reply[0].(int64)
		if !ok || count < 0 || count >= int64(len(keys)) {
			return written, errorf(adbc.StatusIO, "invalid live INSERT batch row count")
		}
		switch reply[1] {
		case "ok":
			if count == int64(len(keys)-1) {
				start += int(count)
				written += count
				continue
			}
		case "collision":
			if count < int64(len(keys)-1) {
				return written + count, stateErrorf(stateUnique, "__key %q already exists", keys[count+1])
			}
		case "changed":
			if count == 0 {
				return written, s.checkLiveIdentity(ctx, meta)
			}
		case "error":
			if message, ok := reply[2].(string); ok && count < int64(len(keys)-1) {
				return written + count, wrapRedis(errors.New(message), "failed to insert adopted row")
			}
		}
		return written, errorf(adbc.StatusIO, "invalid live INSERT batch result")
	}
	return written, s.checkKeys(ctx, meta, true)
}
