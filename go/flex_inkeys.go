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
	return s.flexInkeysSizes(ctx, keys, flexInkeysUnreadable)
}

// flexInkeysSizes measures keys as flexInkeysMisses describes and calls
// uncertain for each HASH that may be over flexInkeysHashBytes; an error from
// it ends the check. Live reads (liveCandidates) keep such a key as a candidate
// instead, since they check the full predicate on every fetched row.
func (s *store) flexInkeysSizes(ctx context.Context, keys []string, uncertain func(key string) error) error {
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
			return errorf(adbc.StatusIO, "Flex HASH size check did not finish")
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
				return wrapRedis(err, "Flex HASH size check failed")
			}
			state, ok := int64(-1), len(reply) > 0
			if ok {
				state, ok = reply[0].(int64)
			}
			switch {
			case ok && state == 0 && len(reply) == 1:
				continue
			case ok && state == 2 && len(reply) == 1:
				if err := uncertain(pending[i].key); err != nil {
					return err
				}
				continue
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
			return errorf(adbc.StatusIO, "invalid Flex HASH size reply")
		}
		// Every reply was direct; an outer error is still unaccounted reply loss.
		if execErr != nil {
			return wrapRedis(execErr, "Flex HASH size check failed")
		}
		pending = next
	}
	return nil
}

func flexInkeysUnreadable(key string) error {
	return errorf(adbc.StatusNotImplemented, "Flex mode cannot read unmanaged source HASH %.256q: it may be over 8 MiB, and Search on Flex FT.SEARCH INKEYS can miss such HASHes; the read would omit it", key)
}

// flexKeyRowSizeLua refuses a keyRowUpdateLua change (same KEYS and ARGV, with
// n already read) that would grow KEYS[1]'s flexHashBytes bound to
// flexInkeysHashBytes or more: -2. A change that doesn't grow the bound can't
// take a HASH over the limit, and is allowed without measuring. Otherwise the
// unchanged fields are measured, as flexHashSizeLua does, within a budget of
// 8,192 units (one per HSCAN page and per field); a HASH too wide to measure
// within it is refused too: -3. The literals are flexInkeysHashBytes and
// flexKeyRowSizeBudget. Fields that HSCAN repeats only raise the bound, and a
// field both set and deleted ends up deleted, as in keyRowUpdateApply.
const flexKeyRowSizeLua = `local changed, grow, bytes = {}, 0, 32
for i = 2 + 2 * n, #ARGV do changed[ARGV[i]] = false end
for i = 2, 2 * n, 2 do
  if changed[ARGV[i]] ~= false then changed[ARGV[i]] = ARGV[i + 1] end
end
local kept = redis.call('HLEN', KEYS[1])
for field, value in pairs(changed) do
  if redis.call('HEXISTS', KEYS[1], field) == 1 then
    kept = kept - 1
    grow = grow - 24 - #field - redis.call('HSTRLEN', KEYS[1], field)
  end
  if value then
    bytes = bytes + 24 + #field + #value
    grow = grow + 24 + #field + #value
  end
end
if grow > 0 then
  bytes = bytes + 24 * kept
  local cursor, budget = '0', 8192
  while bytes < 8388608 do
    if budget <= 0 then return -3 end
    local page = redis.call('HSCAN', KEYS[1], cursor, 'COUNT', 128, 'NOVALUES')
    cursor = page[1]
    budget = budget - 1 - #page[2]
    for _, field in ipairs(page[2]) do
      if changed[field] == nil then bytes = bytes + #field + redis.call('HSTRLEN', KEYS[1], field) end
    end
    if cursor == '0' then break end
  end
  if bytes >= 8388608 then return -2 end
end
`

// flexKeyRowSizeBudget is flexKeyRowSizeLua's work budget. Unlike a read, an
// update can't resume its measurement in a later call and stay atomic.
const flexKeyRowSizeBudget = 8192

// flexKeyRowUpdateLua is keyRowUpdateLua with flexKeyRowSizeLua's refusals.
// Flex unmanaged UPDATE writes each row with it: Search on Flex INKEYS could
// miss a HASH that the write took to 8 MiB or more, and Flex reads would then
// fail on it (#796).
const flexKeyRowUpdateLua = keyRowUpdateHead + flexKeyRowSizeLua + keyRowUpdateApply

var flexKeyRowUpdateScript = newRedisFunction(flexKeyRowUpdateLua)

// flexKeyRowCheckLua runs flexKeyRowSizeLua without writing: 1 when the change
// is allowed, and 0 when KEYS[1] isn't a HASH, which the update itself handles.
const flexKeyRowCheckLua = `
if redis.call('TYPE', KEYS[1]).ok ~= 'hash' then return 0 end
local n = tonumber(ARGV[1])
` + flexKeyRowSizeLua + `return 1
`

var flexKeyRowCheckScript = newReadOnlyRedisFunction(flexKeyRowCheckLua)

// checkFlexKeyRowSizes refuses, before anything is written, an unmanaged
// UPDATE that would grow a source HASH to flexInkeysHashBytes or more.
// flexKeyRowUpdateScript checks each row again when it writes it. Only direct
// replies allow a change.
func (s *store) checkFlexKeyRowSizes(ctx context.Context, changes []rowChange) error {
	for start := 0; start < len(changes); start += pipelineChunk {
		chunk := changes[start:min(start+pipelineChunk, len(changes))]
		pipe := s.redis(ctx).Pipeline()
		commands := make([]*goredis.Cmd, len(chunk))
		for i, ch := range chunk {
			args := append(flexKeyRowCheckScript.Args(1), ch.key)
			commands[i] = goredis.NewCmd(ctx, append(args, keyRowArgs(ch)...)...)
			_ = pipe.Process(ctx, onceCmd{commands[i]})
		}
		_, execErr := pipe.Exec(ctx)
		for i, command := range commands {
			reply, err := command.Result()
			if err != nil {
				return wrapRedis(err, "Flex unmanaged UPDATE size check failed")
			}
			if n, ok := reply.(int64); !ok || n != 0 && n != 1 {
				return flexKeyRowSizeError(chunk[i].key, n, false)
			}
		}
		if execErr != nil {
			return wrapRedis(execErr, "Flex unmanaged UPDATE size check failed")
		}
	}
	return nil
}

// flexKeyRowSizeError is the error for a flexKeyRowSizeLua refusal or an
// unexpected reply. written says that earlier rows of the UPDATE may already
// have been changed.
func flexKeyRowSizeError(key string, code int64, written bool) error {
	suffix := ""
	if written {
		suffix = "; earlier row changes may have applied"
	}
	switch code {
	case -2:
		return errorf(adbc.StatusInvalidArgument, "unmanaged UPDATE would grow HASH %.256q to 8 MiB or more; Search on Flex FT.SEARCH INKEYS can miss such HASHes, so Flex reads could not return it%s", key, suffix)
	case -3:
		return errorf(adbc.StatusNotImplemented, "Flex mode cannot check whether unmanaged UPDATE would grow HASH %.256q to 8 MiB: it has more fields than one atomic check measures (about 8,000), and Search on Flex FT.SEARCH INKEYS can miss HASHes of 8 MiB or more%s", key, suffix)
	}
	return errorf(adbc.StatusIO, "invalid Flex unmanaged UPDATE size reply%s", suffix)
}
