// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"strings"
	"testing"
)

func TestSnapshotWideRowPublicationFences(t *testing.T) {
	h, raw, _ := newSnapshotHarnessMode(t, false, false)
	s := snapshotTestStore(t, raw)
	ctx, pin, err := s.acquireSnapshot(h.ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	defer pin.release()
	wctx, workspace, err := s.beginSnapshotWrite(ctx, pin)
	if err != nil {
		t.Fatal(err)
	}
	defer s.abortSnapshot(pin, workspace)
	meta := &tableMeta{Schema: "public", Name: "wide_fence", Columns: []columnMeta{{Name: "v", Type: typeString}}}
	if _, err := s.createTable(wctx, meta, false); err != nil {
		t.Fatal(err)
	}
	data := snapshotDataID(meta.prefix())
	directory := snapshotMembers(data)
	key := meta.prefix() + "1"
	member := snapshotDirectoryMember(key)
	for _, tt := range []struct {
		name, token, stagedID, wantError string
	}{
		{"lease", "wrong-token", "1", "snapshot writer lease lost"},
		{"identity", pin.token, "2", "snapshot wide row staging image is unavailable"},
		{"publish", pin.token, "1", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			operation := snapshotID()
			scratch := snapshotPrefix + "wide:" + workspace + ":" + operation
			if err := s.stageSnapshotWideRow(wctx, scratch, []any{rowIDField, tt.stagedID, "v", "staged"}); err != nil {
				t.Fatal(err)
			}
			defer s.cleanupSnapshotWideRow(wctx, scratch)
			if expires := raw.PTTL(h.ctx, scratch).Val(); expires <= 0 {
				t.Fatalf("scratch key has no expiry: %s", expires)
			}
			args := []any{"FCALL", snapshotWriteBatchDigest, 5, snapshotCatalogKey, snapshotMetadataGraph,
				directory, key, scratch, workspace, tt.token, data, operation, "staged_insert", member, 2, rowIDField, "1"}
			n, err := s.rowBatchScript.runScript(wctx, s.client, snapshotWriteBatchDigest, args).Int64()
			if tt.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantError) {
					t.Fatalf("publication returned %v, want %q", err, tt.wantError)
				}
				if raw.Exists(h.ctx, key).Val() != 0 || raw.ZCard(h.ctx, directory).Val() != 0 {
					t.Fatal("rejected scratch image changed the row or directory")
				}
				return
			}
			if err != nil || n != 1 {
				t.Fatalf("publish = %d, %v", n, err)
			}
			if raw.HGet(h.ctx, key, "v").Val() != "staged" || raw.ZScore(h.ctx, directory, member).Val() != 0 ||
				raw.ZCard(h.ctx, directory).Val() != 1 || raw.Exists(h.ctx, scratch).Val() != 0 ||
				raw.PTTL(h.ctx, key).Val().Nanoseconds() != -1 {
				t.Fatalf("published image, directory or expiry is incorrect for row %s", key)
			}
		})
	}
}

func TestSnapshotWideSQLStatementRollback(t *testing.T) {
	h, raw, _ := newSnapshotHarness(t)
	h.exec("CREATE TABLE wide_abort (id BIGINT, note TEXT NOINDEX)")
	h.expectError("INSERT INTO wide_abort VALUES (1, repeat('a', 26214400)), (2, repeat('b', 67108864))", "batch byte limit exceeded")
	h.expectRows("SELECT count(*) FROM wide_abort", "0")
	if keys, err := raw.Keys(h.ctx, snapshotPrefix+"wide:*").Result(); err != nil || len(keys) != 0 {
		t.Fatalf("failed statement left scratch images: %v, %v", keys, err)
	}
}

func TestSnapshotWideSQLRefreshRollback(t *testing.T) {
	h, raw, _ := newSnapshotHarness(t)
	h.exec("CREATE TABLE wide_source (id INTEGER, size INTEGER)")
	h.exec("INSERT INTO wide_source VALUES (1, 3), (2, 5)")
	h.exec("CREATE MATERIALIZED VIEW wide_view AS SELECT id, repeat('a', size)::BYTEA AS payload FROM wide_source ORDER BY id")
	h.exec("UPDATE wide_source SET size = CASE WHEN id = 1 THEN 26214400 ELSE 67108864 END")
	h.expectError("REFRESH MATERIALIZED VIEW wide_view", "batch byte limit exceeded")
	h.expectRows("SELECT id, octet_length(payload) FROM wide_view ORDER BY id", "1|3", "2|5")
	if keys, err := raw.Keys(h.ctx, snapshotPrefix+"wide:*").Result(); err != nil || len(keys) != 0 {
		t.Fatalf("failed refresh left scratch images: %v, %v", keys, err)
	}
}

func TestSnapshotWideSQLRekeyPreservesPinnedGeneration(t *testing.T) {
	h, raw, _ := newSnapshotHarness(t)
	h.exec("CREATE TABLE wide_original (id INTEGER, payload TEXT NOINDEX)")
	h.exec("INSERT INTO wide_original VALUES (1, repeat('a', 26214400)), (2, 'small')")
	h.exec("CREATE TABLE occupied (id INTEGER)")
	if err := h.setConnOption(OptionStringRenameRekey, "true"); err != nil {
		t.Fatal(err)
	}

	s := snapshotTestStore(t, raw)
	oldCtx, oldPin, err := s.acquireSnapshot(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer oldPin.release()
	old, err := s.getTable(oldCtx, "public", "wide_original")
	if err != nil {
		t.Fatal(err)
	}
	root, err := raw.HGet(h.ctx, snapshotCatalogKey, "root").Result()
	if err != nil {
		t.Fatal(err)
	}
	h.expectError("ALTER TABLE wide_original RENAME TO occupied", "already exists")
	if got, err := raw.HGet(h.ctx, snapshotCatalogKey, "root").Result(); err != nil || got != root {
		t.Fatalf("failed rekey changed the published root: %v", err)
	}

	h.exec("ALTER TABLE wide_original RENAME TO wide_renamed")
	h.expectRows("SELECT id, length(payload) FROM wide_renamed ORDER BY id", "1|26214400", "2|5")
	h.expectError("SELECT id FROM wide_original", "does not exist")
	nextCtx, nextPin, err := s.acquireSnapshot(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer nextPin.release()
	next, err := s.getTable(nextCtx, "public", "wide_renamed")
	if err != nil {
		t.Fatal(err)
	}
	if next.prefix() == old.prefix() || next.index() == old.index() {
		t.Fatal("rekey reused a physical identity still visible to a pinned reader")
	}
	rows, err := s.fetchSnapshotVisible(oldCtx, old, []string{old.prefix() + "1"}, nil)
	if err != nil || len(rows) != 1 || len(rows[0]["payload"]) != 26214400 {
		t.Fatalf("rekey changed the pinned row: %v", err)
	}
	if keys, err := raw.Keys(h.ctx, snapshotPrefix+"wide:*").Result(); err != nil || len(keys) != 0 {
		t.Fatalf("rekey left scratch images: %v, %v", keys, err)
	}
}
