// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

type snapshotWideSQLKey struct{}

// The scratch key is outside every row prefix. A large payload goes through
// native HSET, with a deadline in the same transaction. The writer lease is
// checked when the row-batch function moves the image into the owned prefix.
func (s *store) stageSnapshotWideRow(ctx context.Context, scratch string, fields []any) error {
	ctx = context.WithValue(ctx, snapshotContextKey{}, (*snapshotScope)(nil))
	now, err := s.client.Time(ctx).Result()
	if err != nil {
		return wrapRedis(err, "read snapshot scratch clock")
	}
	var write, expire *goredis.Cmd
	_, err = s.client.TxPipelined(ctx, func(pipe goredis.Pipeliner) error {
		write = once(ctx, pipe, append([]any{"HSET", scratch}, fields...)...)
		expire = once(ctx, pipe, "PEXPIREAT", scratch, now.Add(2*time.Minute).UnixMilli())
		return nil
	})
	if err != nil {
		return wrapRedis(err, "stage wide snapshot row")
	}
	n, writeErr := write.Int64()
	ttl, expireErr := expire.Int64()
	if writeErr != nil || expireErr != nil || n <= 0 || ttl != 1 {
		return errorf(adbc.StatusIO, "wide snapshot scratch write was not acknowledged")
	}
	return nil
}

func (s *store) cleanupSnapshotWideRow(ctx context.Context, scratch string) {
	clean, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	clean = context.WithValue(clean, snapshotContextKey{}, (*snapshotScope)(nil))
	_ = once(clean, s.client, "UNLINK", scratch).Err()
}
