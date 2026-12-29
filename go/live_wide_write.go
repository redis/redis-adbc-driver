// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// Bound the native command at the ordinary 64 MiB row packet ceiling.
const liveNativeWriteMaxBytes = snapshotMaxBytes

func liveInsertCallSize(key string, fields []any) int {
	return rowCallSize(append([]any{"FCALL", keyRowInsertScript.Name(), 1, key}, fields...))
}

// WATCH makes the existence check and native HSET conditional on the same
// source image. Only the application key is watched, so the transaction runs
// in its shard even when the live registration lives on a different shard.
func (s *store) writeLiveWideHash(ctx context.Context, meta *tableMeta, key string, fields []any, insert bool) error {
	operation := "UPDATE"
	if insert {
		operation = "INSERT"
	}
	err := watchRedis(ctx, s.client, func(tx redisWatchTx) error {
		exists, err := tx.Exists(ctx, key).Result()
		if err != nil {
			return err
		}
		if insert && exists != 0 {
			return stateErrorf(stateUnique, "__key %q already exists", key)
		}
		if !insert && exists == 0 {
			return stateErrorf("40001", "live row disappeared during UPDATE; earlier row changes may have applied")
		}
		if err := s.checkLiveIdentity(ctx, meta); err != nil {
			return err
		}
		var cmd *goredis.Cmd
		if _, err := tx.TxPipelined(ctx, func(pipe goredis.Pipeliner) error {
			cmd = once(ctx, pipe, append([]any{"HSET", key}, fields...)...)
			return nil
		}); err != nil {
			return err
		}
		n, err := cmd.Int64()
		if err == nil && (n < 0 || insert && n == 0) {
			return errorf(adbc.StatusIO, "invalid live %s acknowledgment", operation)
		}
		return err
	}, key)
	if err == goredis.TxFailedErr {
		return stateErrorf("40001", "live %s key %q changed concurrently; earlier row changes may have applied", operation, key)
	}
	return wrapRedis(err, "live "+operation+" failed; source writes may be partially applied")
}
