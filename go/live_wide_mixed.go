// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// Only the watched application key and the private scratch HASH are involved.
// Copy and set an expiry together so a lost reply cannot leave an unlimited
// scratch lifetime. The source key and its index are untouched by this step.
const liveWideMixedStageLua = `
if redis.call('TYPE', KEYS[1]).ok ~= 'hash' then return 0 end
local now = redis.call('TIME')
local deadline = tonumber(now[1]) * 1000 + math.floor(tonumber(now[2]) / 1000) + 120000
if not redis.acl_check_cmd('PEXPIREAT', KEYS[2], deadline) then
  return redis.error_reply('NOPERM live UPDATE requires PEXPIREAT on its scratch key')
end
if redis.call('COPY', KEYS[1], KEYS[2]) ~= 1 then return -1 end
redis.call('PEXPIREAT', KEYS[2], deadline)
return 1
`

// Check source-field permissions even though publication uses RENAME.
// PEXPIRETIME is read on the watched source before staging. Passing its
// decimal representation back avoids rounding large deadlines in Lua.
const liveWideMixedPublishLua = `
if redis.call('TYPE', KEYS[1]).ok ~= 'hash' then return 0 end
if redis.call('TYPE', KEYS[2]).ok ~= 'hash' then return -1 end
if not redis.acl_check_cmd('HSET', KEYS[1], ARGV[2], '') or
   not redis.acl_check_cmd('HDEL', KEYS[1], ARGV[3]) or
   not redis.acl_check_cmd('RENAME', KEYS[2], KEYS[1]) then
  return redis.error_reply('NOPERM live UPDATE requires HSET, HDEL and RENAME on the source')
end
local persistent = ARGV[1] == '-1'
if persistent and not redis.acl_check_cmd('PERSIST', KEYS[1]) or
   not persistent and not redis.acl_check_cmd('PEXPIREAT', KEYS[1], ARGV[1]) then
  return redis.error_reply('NOPERM live UPDATE cannot restore the source expiration')
end
redis.call('RENAME', KEYS[2], KEYS[1])
if persistent then redis.call('PERSIST', KEYS[1])
else redis.call('PEXPIREAT', KEYS[1], ARGV[1]) end
return 1
`

var liveWideMixedStage = newRedisFunction(liveWideMixedStageLua)
var liveWideMixedPublish = newRedisFunction(liveWideMixedPublishLua)

// Only the native argument-admission refusal proves that the original
// function never ran (MOD-22441). Runtime Lua OOM and wrapped transport
// failures do not authorize a retry of the row mutation.
func liveLuaArgsRefused(err error, function string) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	return ok && native.Error() == "ERR Error running script "+function+": keys and arguments would exceed Lua memory limit"
}

// Prepare both changes on a private, same-slot HASH. Redis transactions do
// not undo a successful HDEL when a native HSET fails, so only publish the
// scratch copy after both mutations have acknowledged. No wide value enters
// Lua. A single watched RENAME publishes the HASH and preserves unmapped
// fields and their expirations; the same function restores the key expiry.
func (s *store) updateLiveWideMixedHash(ctx context.Context, meta *tableMeta, ch rowChange) error {
	key := ch.key
	stage := "adbc:{" + liveScratchTags()[liveRedisSlot(key)] + "}:live:wide:" + snapshotID()
	client := s.redis(ctx)
	err := watchRedis(ctx, s.client, func(tx redisWatchTx) error {
		expiry, err := once(ctx, client, "PEXPIRETIME", key).Int64()
		if err != nil {
			return err
		}
		if expiry == -2 {
			return stateErrorf("40001", "live row disappeared during UPDATE")
		}
		n, err := liveWideMixedStage.Run(ctx, client, []string{key, stage}).Int64()
		if err != nil {
			return err
		}
		if n == 0 {
			return stateErrorf("40001", "live row disappeared or changed type during UPDATE")
		}
		if n != 1 {
			return errorf(adbc.StatusIO, "could not prepare the live UPDATE scratch HASH")
		}
		published := false
		defer func() {
			if !published {
				clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
				defer cancel()
				_ = once(clean, client, "UNLINK", stage).Err() // the scratch expiry also covers lost replies
			}
		}()

		if err := once(ctx, client, append([]any{"HSET", stage}, ch.set...)...).Err(); err != nil {
			return err
		}
		if err := once(ctx, client, appendRedisStrings([]any{"HDEL", stage}, ch.del)...).Err(); err != nil {
			return err
		}
		if err := s.checkLiveIdentity(ctx, meta); err != nil {
			return err
		}
		var commit *goredis.Cmd
		if _, err := tx.TxPipelined(ctx, func(pipe goredis.Pipeliner) error {
			commit = liveWideMixedPublish.Run(ctx, pipe, []string{key, stage}, expiry, ch.set[0], ch.del[0])
			return nil
		}); err != nil {
			return err
		}
		n, err = commit.Int64()
		if err != nil {
			return err
		}
		if n == 0 {
			return stateErrorf("40001", "live row disappeared or changed type during UPDATE")
		}
		if n != 1 {
			return errorf(adbc.StatusIO, "could not publish the live UPDATE scratch HASH")
		}
		published = true
		return nil
	}, key)
	if err == goredis.TxFailedErr {
		return stateErrorf("40001", "live UPDATE key %q changed concurrently; earlier row changes may have applied", key)
	}
	return wrapRedis(err, "live UPDATE failed; source writes may be partially applied")
}

// Use printable tags for all slots, including application keys with binary
// bytes, no tag, or an empty first tag. Keep the scratch name short and out
// of the application's key prefix.
var liveScratchTags = sync.OnceValue(func() [16384]string {
	var tags [16384]string
	remaining := len(tags)
	for i := uint64(0); remaining > 0; i++ {
		tag := strconv.FormatUint(i, 10)
		slot := liveRedisSlot(tag)
		if tags[slot] == "" {
			tags[slot] = tag
			remaining--
		}
	}
	return tags
})

func liveRedisSlot(key string) uint16 {
	if tag := sourceInsertHashTag(key); tag != "" {
		key = tag
	}
	// Redis Cluster uses CRC16/XMODEM, reduced to 14 bits.
	var crc uint16
	for i := 0; i < len(key); i++ {
		crc ^= uint16(key[i]) << 8
		for j := 0; j < 8; j++ {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return crc & 0x3fff
}
