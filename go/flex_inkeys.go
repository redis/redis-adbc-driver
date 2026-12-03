// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"strconv"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// flexInkeysHashBytes is the HASH size above which Search on Flex can miss a
// document in FT.SEARCH INKEYS (#796). The size is the HASH's serialized form:
// a type byte and field count, then a length prefix and the bytes of each field
// name and value, plus 8 bytes and a prefix per field when fields have TTLs.
// The write that takes a HASH over 8 MiB leaves a document that queries without
// INKEYS still return, but that INKEYS never matches. A later write while the
// HASH stays over the limit makes INKEYS match it again, and Search keeps the
// earlier document as a duplicate. So a HASH that INKEYS misses this way is over
// the limit when it is read. Measured on Redis Software 8.2.6 with Search 8.8.8.
const flexInkeysHashBytes = 8 << 20

// flexHashBytes bounds a HASH's serialized size from above: its field names and
// values, plus 24 bytes per field and 32 per HASH. Length prefixes (at most 5
// bytes for each name and each value) and TTL metadata (8 bytes, and at most 9
// per field) fit within those allowances.
func flexHashBytes(fields, bytes int) int { return 32 + 24*fields + bytes }

// flexHashSizeLua bounds KEYS[1]'s size as flexHashBytes does, without
// returning values. ARGV is the HSCAN cursor ('0' starts), the bytes counted so
// far, the limit and a work budget for this call: one unit per HSCAN page and
// per field. The reply is {0} when the key is not a HASH, {2} once the bound
// reaches the limit, and otherwise {1, cursor, bytes}: cursor '0' when every
// field was counted. HSCAN may repeat a field, which only raises the bound.
const flexHashSizeLua = `
if redis.call('TYPE', KEYS[1]).ok ~= 'hash' then return {0} end
local cursor, bytes, limit, budget = ARGV[1], tonumber(ARGV[2]), tonumber(ARGV[3]), tonumber(ARGV[4])
if cursor == '0' then bytes = 32 + 24 * redis.call('HLEN', KEYS[1]) end
while bytes < limit and budget > 0 do
  local page = redis.call('HSCAN', KEYS[1], cursor, 'COUNT', 128, 'NOVALUES')
  cursor = page[1]
  budget = budget - 1 - #page[2]
  for _, field in ipairs(page[2]) do
    bytes = bytes + #field + redis.call('HSTRLEN', KEYS[1], field)
  end
  if cursor == '0' then break end
end
if bytes >= limit then return {2} end
return {1, cursor, bytes}
`

var flexHashSizeScript = newReadOnlyRedisFunction(flexHashSizeLua)

// flexHashSizeBudget is the work budget of one flexHashSizeLua call.
const flexHashSizeBudget = 1024

// flexHashSizeRounds bounds the calls for one key. A HASH under the limit has
// fewer than 350,000 fields, so its size is known in a few hundred calls.
const flexHashSizeRounds = 1 << 16

// flexInkeysMisses checks the keys a singleton INKEYS count reported as not
// members of an index. A key that is no longer a HASH, or a HASH that is
// certainly under flexInkeysHashBytes, is a true non-member. A HASH that may be
// over the limit fails the read, because Search on Flex could have missed it.
// Only direct, complete replies decide: any error, including a refusal inside a
// pipeline, fails the read rather than omitting a key.
func (s *store) flexInkeysMisses(ctx context.Context, keys []string) error {
	type probe struct {
		key, cursor string
		bytes       int64
	}
	pending := make([]probe, len(keys))
	for i, key := range keys {
		pending[i] = probe{key: key, cursor: "0"}
	}
	for round := 0; len(pending) > 0; round++ {
		if err := cancelled(ctx); err != nil {
			return err
		}
		if round >= flexHashSizeRounds {
			return errorf(adbc.StatusIO, "Flex unmanaged HASH size check did not finish")
		}
		pipe := s.redis(ctx).Pipeline()
		commands := make([]*goredis.Cmd, len(pending))
		for i, p := range pending {
			args := append(flexHashSizeScript.Args(1), p.key, p.cursor, p.bytes, flexInkeysHashBytes, flexHashSizeBudget)
			commands[i] = goredis.NewCmd(ctx, args...)
			_ = pipe.Process(ctx, onceCmd{commands[i]})
		}
		_, execErr := pipe.Exec(ctx)
		var next []probe
		for i, command := range commands {
			reply, err := command.Slice()
			if err != nil {
				return wrapRedis(err, "Flex unmanaged HASH size check failed")
			}
			state, ok := int64(-1), len(reply) > 0
			if ok {
				state, ok = reply[0].(int64)
			}
			switch {
			case ok && state == 0 && len(reply) == 1:
				continue
			case ok && state == 2 && len(reply) == 1:
				return flexInkeysUnreadable(pending[i].key)
			case ok && state == 1 && len(reply) == 3:
				cursor, cursorOK := reply[1].(string)
				bytes, bytesOK := reply[2].(int64)
				if _, err := strconv.ParseUint(cursor, 10, 64); cursorOK && bytesOK && err == nil && bytes >= pending[i].bytes && bytes < flexInkeysHashBytes {
					if cursor != "0" {
						next = append(next, probe{key: pending[i].key, cursor: cursor, bytes: bytes})
					}
					continue
				}
			}
			return errorf(adbc.StatusIO, "invalid Flex unmanaged HASH size reply")
		}
		// Every reply was direct; an outer error is still unaccounted reply loss.
		if execErr != nil {
			return wrapRedis(execErr, "Flex unmanaged HASH size check failed")
		}
		pending = next
	}
	return nil
}

func flexInkeysUnreadable(key string) error {
	return errorf(adbc.StatusNotImplemented, "Flex mode cannot read unmanaged source HASH %.256q: it may be over 8 MiB, and Search on Flex FT.SEARCH INKEYS can miss such HASHes; the read would omit it", key)
}
