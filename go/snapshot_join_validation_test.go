// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

func snapshotJoinValidationTable(hook *validationBatchReplies) *tableMeta {
	id, access := snapshotID(), snapshotID()
	rows := int64(1)
	m := &tableMeta{Schema: defaultSchema, SnapshotAccessID: access, KeyPrefix: snapshotRows(id, defaultSchema, access),
		SnapshotRows: &rows, IndexName: snapshotIndexPrefix(id) + "sealed"}
	hook.segments[m.IndexName] = m.snapshotSegments()[0]
	return m
}

func TestSnapshotJoinValidationFewerPipelinesSameCommands(t *testing.T) {
	for _, count := range []int{2, 6} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			s, ctx, _, hook := validationBatchFixture(t)
			tables := make([]*tableMeta, count)
			for i := range tables {
				tables[i] = snapshotJoinValidationTable(hook)
			}
			for _, table := range tables {
				if err := s.validateSnapshotTable(ctx, table); err != nil {
					t.Fatal(err)
				}
			}
			if hook.batches.Load() != int64(count) || hook.infos.Load() != int64(count) || hook.directories.Load() != int64(count) {
				t.Fatal("ordinary readiness validation did not send one pipeline per table")
			}
			// A second statement on the same warm client must run the same
			// commands. It can queue their replies under its new read pin.
			scope := &snapshotScope{store: s, pin: &snapshotPin{store: s}}
			batch := &snapshotJoinValidation{scope: scope}
			ctx = context.WithValue(ctx, snapshotContextKey{}, scope)
			ctx = context.WithValue(ctx, snapshotJoinValidationKey{}, batch)
			if snapshotJoinValidationOf(ctx, s) != batch {
				t.Fatal("could not find batch on its own scope")
			}
			for _, table := range tables {
				if !batch.add(ctx, table) {
					t.Fatal("complete immutable table refused batching")
				}
			}
			if hook.batches.Load() != int64(count) {
				t.Fatal("queuing a table already sent a proof")
			}
			if err := batch.finish(ctx); err != nil {
				t.Fatal(err)
			}
			if snapshotJoinValidationOf(ctx, s) != nil {
				t.Fatal("finished batch remained eligible")
			}
			for _, table := range tables {
				if err := s.validateSnapshotTable(ctx, table); err != nil {
					t.Fatal(err)
				}
			}
			if hook.direct.Load() != 0 || hook.batches.Load() != int64(count+1) || hook.infos.Load() != int64(2*count) || hook.directories.Load() != int64(2*count) {
				t.Fatalf("direct=%d pipelines=%d FT.INFO=%d ZCARD=%d", hook.direct.Load(), hook.batches.Load(), hook.infos.Load(), hook.directories.Load())
			}
		})
	}
}

func TestSnapshotJoinValidationErrorPrecedence(t *testing.T) {
	for _, tc := range []struct {
		name       string
		firstShort bool
		transport  bool
		want       string
	}{
		{"later native denial", false, false, "FT.INFO permission"},
		{"first table incomplete", true, false, "published snapshot segment is incomplete"},
		{"unattributed pipeline error", false, true, "snapshot validation batch is unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, ctx, _, hook := validationBatchFixture(t)
			first, second := snapshotJoinValidationTable(hook), snapshotJoinValidationTable(hook)
			hook.afterBatch = func(cmds []goredis.Cmder) error {
				if tc.firstShort {
					cmds[1].(*goredis.IntCmd).SetVal(0)
				}
				if tc.transport {
					return errors.New("unattributed pipeline failure")
				}
				denied := directRedisError("NOPERM FT.INFO is forbidden")
				cmds[2].SetErr(denied)
				return denied
			}
			batch := &snapshotJoinValidation{scope: snapshotOf(ctx)}
			if !batch.add(ctx, first) || !batch.add(ctx, second) {
				t.Fatal("complete immutable table refused batching")
			}
			if err := batch.finish(ctx); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %q", err, tc.want)
			}
			if hook.batches.Load() != 1 {
				t.Fatal("proof failure triggered a retry")
			}
		})
	}
}

func TestBatchPinnedJoinReadiness(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, name := range []string{"it_ready_a", "it_ready_b", "it_ready_c"} {
		h.exec("DROP TABLE IF EXISTS " + name)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + name) })
	}
	h.exec(`CREATE TABLE it_ready_a AS SELECT * FROM (VALUES (1,'a'),(2,'b'),(3,'c')) t(k,v)`)
	h.exec(`CREATE TABLE it_ready_b AS SELECT * FROM (VALUES (1,2),(1,3),(2,7)) t(k,w)`)
	h.exec(`CREATE TABLE it_ready_c AS SELECT * FROM (VALUES (1),(3)) t(k)`)
	const query = `SELECT a.v,b.w FROM it_ready_a a JOIN it_ready_b b ON a.k=b.k
		JOIN it_ready_c c ON c.k=b.k ORDER BY a.v,b.w`
	for _, tc := range []struct {
		readiness, metadata           string
		readyPipelines, metaPipelines int64
	}{{"0", "0", 3, 3}, {"1", "0", 1, 3}, {"1", "1", 1, 1}} {
		t.Setenv("REDIS_ARROW_BATCH_JOIN_READINESS", tc.readiness)
		t.Setenv(snapshotJoinMetadataOption, tc.metadata)
		h.expectRows(query, "a|2", "a|3")
		m := projectedJoinMetrics(t, h, query)
		if m["snapshot_readiness_pipelines"] != tc.readyPipelines || m["snapshot_readiness_sources"] != 3 ||
			m["snapshot_metadata_root_reads"] != 1 || m["snapshot_metadata_bucket_pipelines"] != tc.metaPipelines ||
			m["snapshot_metadata_value_pipelines"] != tc.metaPipelines {
			t.Fatalf("readiness=%s metadata=%s metrics=%v, want %d readiness and %d pipelines per metadata phase",
				tc.readiness, tc.metadata, m, tc.readyPipelines, tc.metaPipelines)
		}
		for _, invalid := range []struct{ query, want string }{
			{`SELECT * FROM it_ready_a a JOIN it_ready_b a ON TRUE`, "specified more than once"},
			{`SELECT * FROM it_ready_a a JOIN it_ready_missing b ON TRUE`, "does not exist"},
		} {
			if err := h.queryErr(invalid.query); err == nil || !strings.Contains(err.Error(), invalid.want) {
				t.Fatalf("readiness=%s metadata=%s got %v, want %q", tc.readiness, tc.metadata, err, invalid.want)
			}
		}
	}
}
