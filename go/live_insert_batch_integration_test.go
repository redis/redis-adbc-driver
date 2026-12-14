// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

type liveInsertBatchObserver struct {
	calls     atomic.Int64
	loseReply atomic.Bool
}

func (*liveInsertBatchObserver) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (*liveInsertBatchObserver) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}

func (h *liveInsertBatchObserver) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		args := cmd.Args()
		if len(args) < 2 || args[0] != "FCALL" || args[1] != liveInsertBatch.Name() {
			return next(ctx, cmd)
		}
		h.calls.Add(1)
		if err := next(ctx, cmd); err != nil {
			return err
		}
		if h.loseReply.Load() {
			return errors.New("lost live INSERT batch reply")
		}
		return nil
	}
}

func TestLiveInsertGuardedBatch(t *testing.T) {
	if os.Getenv("REDIS_LIVE_INSERT_BATCH_TEST") == "" {
		t.Skip("requires the single-shard Redis Software fixture")
	}
	h, raw, _ := newSnapshotHarnessOptions(t, true, false, map[string]string{
		OptionStringFlex: "false", OptionStringLiveTables: "true",
	})
	const prefix = "batch-live:"
	if err := raw.HSet(h.ctx, prefix+"seed", "n", "0").Err(); err != nil {
		t.Fatal(err)
	}
	options := map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_SNAPSHOT_URI"), OptionStringFlex: "false"}
	registerLive(t, h, h.ctx, options, HashAdoptOptions{Prefix: prefix, Table: "batch_live", Apply: true})
	h.expectRows("SELECT n FROM redis_live.batch_live", "0")
	conn := atomicPointTestConnection(t, h)
	conn.store.mu.Lock()
	pool := conn.store.idleExecution
	conn.store.mu.Unlock()
	if pool == nil {
		t.Fatal("no reusable execution pool after the warm query")
	}
	observer := &liveInsertBatchObserver{}
	addTestHook(pool.client, observer)

	h.exec("INSERT INTO redis_live.batch_live(__key,n) VALUES ('batch-live:one',1),('batch-live:two',2)")
	if got := observer.calls.Load(); got != 1 {
		t.Fatalf("expected one guarded live INSERT for two rows, saw %d", got)
	}
	h.expectRows("SELECT n FROM redis_live.batch_live ORDER BY n", "0", "1", "2")

	registry := (liveRef{schema: liveSchema}).registry()
	image, err := raw.HGet(h.ctx, registry, "batch_live").Result()
	if err != nil {
		t.Fatal(err)
	}
	checkReply := func(image string, keys []string, wantCount int64, wantState string) {
		t.Helper()
		reply, err := liveInsertBatch.Run(h.ctx, raw, append([]string{registry}, keys...),
			"batch_live", image, 2, "n", "3", 2, "n", "4", 2, "n", "5").Slice()
		if err != nil || len(reply) != 3 || reply[0] != wantCount || reply[1] != wantState {
			t.Fatalf("unexpected batch reply %v, %v", reply, err)
		}
	}
	checkReply("withdrawn registration", []string{prefix + "three", prefix + "four", prefix + "five"}, 0, "changed")
	if got := raw.Exists(h.ctx, prefix+"three", prefix+"four", prefix+"five").Val(); got != 0 {
		t.Fatal("stale registration allowed a row write")
	}
	checkReply(image, []string{prefix + "three", prefix + "one", prefix + "four"}, 1, "collision")
	if got := raw.Exists(h.ctx, prefix+"three", prefix+"four").Val(); got != 1 ||
		raw.HGet(h.ctx, prefix+"one", "n").Val() != "1" || raw.HGet(h.ctx, prefix+"three", "n").Val() != "3" {
		t.Fatal("colliding batch did not preserve its acknowledged prefix")
	}
	observer.loseReply.Store(true)
	h.expectError("INSERT INTO redis_live.batch_live(__key,n) VALUES ('batch-live:lost1',8),('batch-live:lost2',9)", "live INSERT batch failed")
	if got := observer.calls.Load(); got != 2 {
		t.Fatalf("live INSERT with an unknown outcome was replayed, calls=%d", got)
	}
	if got := raw.Exists(h.ctx, prefix+"lost1", prefix+"lost2").Val(); got != 2 {
		t.Fatal("lost-reply fixture did not commit the submitted rows")
	}
}
