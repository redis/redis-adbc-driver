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

func TestAtomicSnapshotPointObservesCurrentManagedAndUnmanagedRows(t *testing.T) {
	h, raw, _ := newSnapshotHarnessMode(t, true, false)
	h.exec("CREATE TABLE atomic_managed(v BIGINT)")
	h.exec("INSERT INTO atomic_managed VALUES(9007199254740993)")
	const managed = "SELECT v FROM atomic_managed WHERE __rowid=1"
	h.expectRows(managed, "9007199254740993")
	h.expectRows(managed, "9007199254740993")
	conn := atomicPointTestConnection(t, h)
	wantAtomic := atomicPointReadsWanted(conn)
	if m := conn.aggregateMetrics.Load(); m == nil || m.atomicPointReads.Load() != wantAtomic {
		t.Fatalf("warm managed read: want %d atomic statement-pin reads", wantAtomic)
	}
	noAdmissionPins(t, h, raw)
	h.exec("UPDATE atomic_managed SET v=9007199254740995 WHERE __rowid=1")
	h.expectRows(managed, "9007199254740995")
	h.expectRows("SELECT v FROM atomic_managed WHERE __rowid=99")
	noAdmissionPins(t, h, raw)

	const key = "atomic-app:one"
	if err := raw.HSet(h.ctx, key, "v", "7", "preserve", "yes").Err(); err != nil {
		t.Fatal(err)
	}
	if err := raw.Do(h.ctx, "FT.CREATE", "atomic_point_index", "ON", "HASH", "PREFIX", 1, "atomic-app:", "SCHEMA", "v", "NUMERIC").Err(); err != nil {
		t.Fatal(err)
	}
	if err := (&store{client: raw}).awaitIndexReady(h.ctx, "atomic_point_index"); err != nil {
		t.Fatal(err)
	}
	_, err := AdoptHashes(h.ctx, map[string]string{
		adbc.OptionKeyURI: os.Getenv("REDIS_SNAPSHOT_URI"), OptionStringDefaultSchema: defaultSchema, OptionStringFlex: "false",
	}, HashAdoptOptions{
		Mode: "unmanaged", Apply: true, Prefix: "atomic-app:", Index: "atomic_point_index",
		Table: "atomic_unmanaged", Types: map[string]string{"v": "BIGINT"},
	})
	if err != nil {
		t.Fatal(err)
	}
	const unmanaged = "SELECT v FROM atomic_unmanaged WHERE __key='atomic-app:one'"
	h.expectRows(unmanaged, "7")
	if err := raw.HSet(h.ctx, key, "v", "11").Err(); err != nil {
		t.Fatal(err)
	}
	h.expectRows(unmanaged, "11")
	m := conn.aggregateMetrics.Load()
	if m == nil {
		t.Fatal("missing unmanaged point-read metrics")
	}
	// A Software proxy can route the application row and catalog to
	// different shards. The warm read must still observe the new row after
	// the atomic command receives a definite cross-slot refusal.
	routed := conn.store.atomicUnmanagedRoutingUnavailable.Load()
	if got := m.atomicPointReads.Load(); got != wantAtomic && !(got == 0 && routed) {
		t.Fatalf("unexpected unmanaged point-read path: %d atomic reads (routing unavailable: %v)", got, routed)
	}
	if err := raw.HDel(h.ctx, key, "v").Err(); err != nil {
		t.Fatal(err)
	}
	h.expectRows(unmanaged, "NULL")
	if err := raw.Del(h.ctx, key).Err(); err != nil {
		t.Fatal(err)
	}
	h.expectRows(unmanaged)
	noAdmissionPins(t, h, raw)
}

type lostAtomicPointReply struct{ seen atomic.Int64 }

func (*lostAtomicPointReply) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *lostAtomicPointReply) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		if compactionProfileCategory(cmd) == "atomic_point_read" {
			h.seen.Add(1)
			if err := next(ctx, cmd); err != nil {
				return err
			}
			return errors.New("lost atomic point reply")
		}
		return next(ctx, cmd)
	}
}

func (h *lostAtomicPointReply) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		for _, cmd := range cmds {
			if compactionProfileCategory(cmd) == "atomic_point_read" {
				h.seen.Add(1)
				if err := next(ctx, cmds); err != nil {
					return err
				}
				return errors.New("lost atomic point pipeline reply")
			}
		}
		return next(ctx, cmds)
	}
}

func TestAtomicSnapshotPointDoesNotReplayLostReply(t *testing.T) {
	h, raw, _ := newSnapshotHarnessMode(t, true, false)
	h.exec("CREATE TABLE atomic_failure(v BIGINT)")
	h.exec("INSERT INTO atomic_failure VALUES(13)")
	const query = "SELECT v FROM atomic_failure WHERE __rowid=1"
	h.expectRows(query, "13")
	conn := atomicPointTestConnection(t, h)
	conn.store.mu.Lock()
	pool := conn.store.idleExecution
	conn.store.mu.Unlock()
	if pool == nil {
		t.Fatal("no reusable execution pool before the warm point read")
	}
	hook := &lostAtomicPointReply{}
	addTestHook(pool.client, hook)
	want := atomicPointReadsWanted(conn)
	if want == 0 {
		// No atomic request can lose its reply; the ordinary path answers.
		h.expectRows(query, "13")
	} else {
		h.expectError(query, "atomic snapshot point read failed")
	}
	if hook.seen.Load() != want {
		t.Fatalf("expected %d atomic requests, observed %d", want, hook.seen.Load())
	}
	noAdmissionPins(t, h, raw)
}

// atomicPointReadsWanted is the number of atomic point reads one warm point
// query makes. tryAtomicSnapshotPoint takes only single-endpoint clients,
// where the function and the managed FT.INFO share one proxy exchange;
// Cluster API connections keep the ordinary point-read path.
func atomicPointReadsWanted(conn *connectionImpl) int64 {
	if conn.arrowSearchSingleEndpoint() {
		return 1
	}
	return 0
}

func atomicPointTestConnection(t *testing.T, h *sqlHarness) *connectionImpl {
	t.Helper()
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	conn := stmt.(*statementImpl).conn
	if err := stmt.Close(h.ctx); err != nil {
		t.Fatal(err)
	}
	return conn
}
