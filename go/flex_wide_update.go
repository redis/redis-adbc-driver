// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// One read-only page measures unchanged fields without bringing their
// values into Lua or the client. Set and deleted fields are excluded here.
const flexWideHashPageLua = `
local changed={}
for i=2,#ARGV do changed[ARGV[i]]=true end
local page=redis.call('HSCAN',KEYS[1],ARGV[1],'COUNT',128,'NOVALUES')
local bytes=0
for _,field in ipairs(page[2]) do
  if not changed[field] then
    bytes=bytes+24+#field+redis.call('HSTRLEN',KEYS[1],field)
  end
end
return {page[1],bytes}
`

var flexWideHashPage = newReadOnlyRedisFunction(flexWideHashPageLua)

// Bound foreground work even if HSCAN returns many empty or repeated pages.
// The 8 MiB bound also limits how many fields a successful scan can count.
const flexWideHashPageLimit = 8192

func measureFlexWideHash(ctx context.Context, tx redisWatchTx, change rowChange) (int64, error) {
	set := make(map[string]string, len(change.set)/2)
	for i := 0; i < len(change.set); i += 2 {
		set[change.set[i].(string)] = change.set[i+1].(string)
	}
	args := append(flexWideHashPage.Args(1), change.key, "0")
	cursorAt := len(args) - 1
	for _, field := range change.del {
		delete(set, field)
		args = append(args, field)
	}
	bytes := flexHashBytes(len(set), 0)
	for field, value := range set {
		bytes += len(field) + len(value)
		args = append(args, field)
	}
	for range flexWideHashPageLimit {
		if bytes >= flexInkeysHashBytes {
			return -2, nil
		}
		var cmd *goredis.Cmd
		if _, err := tx.Pipelined(ctx, func(p goredis.Pipeliner) error {
			cmd = once(ctx, p, args...)
			return nil
		}); err != nil {
			return 0, err
		}
		reply, err := cmd.Slice()
		if err != nil {
			return 0, err
		}
		if len(reply) != 2 {
			return 0, errorf(adbc.StatusIO, "invalid Flex UPDATE size page")
		}
		cursor, ok := reply[0].(string)
		n, valid := redisReplyInt64(reply[1])
		if !ok || cursor == "" || !valid || n < 0 {
			return 0, errorf(adbc.StatusIO, "invalid Flex UPDATE size page")
		}
		if n >= int64(flexInkeysHashBytes-bytes) {
			return -2, nil
		}
		bytes += int(n)
		if cursor == "0" {
			return 1, nil
		}
		args[cursorAt] = cursor
	}
	return -3, nil
}

// Recheck a wide HASH on one watched connection. A clean EXEC proves the
// measured image stayed unchanged. Only a proven size permits the mutation.
// The EXEC outcome is never replayed.
func (s *store) checkOrUpdateFlexWideHash(ctx context.Context, change rowChange, write bool) (int64, error) {
	scope := snapshotOf(ctx)
	ctx = context.WithValue(ctx, snapshotContextKey{}, (*snapshotScope)(nil))
	var result int64
	err := watchRedis(ctx, s.client, func(tx redisWatchTx) error {
		size, err := measureFlexWideHash(ctx, tx, change)
		if err != nil {
			return err
		}
		args := []any{"EXISTS", change.key}
		if write && size == 1 {
			if scope != nil {
				if err := scope.pin.valid(ctx); err != nil {
					return err
				}
			}
			args = append(keyRowUpdateScript.Args(1), change.key)
			args = append(args, keyRowArgs(change)...)
		}
		var cmd *goredis.Cmd
		if _, err := tx.TxPipelined(ctx, func(p goredis.Pipeliner) error {
			cmd = once(ctx, p, args...)
			return nil
		}); err != nil {
			return err
		}
		result, err = cmd.Int64()
		if err == nil && result == 1 {
			result = size
		}
		return err
	}, change.key)
	if err == goredis.TxFailedErr {
		return 0, stateErrorf("40001", "unmanaged source HASH changed during Flex UPDATE size measurement")
	}
	return result, err
}
