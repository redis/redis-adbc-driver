// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

func rollingUndoTestHandle(t *testing.T, h *sqlHarness, st adbc.StatementWithContext) string {
	t.Helper()
	handle, err := st.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringUndoHandle)
	if err != nil || !validRollingUndoHandle(handle) {
		t.Fatalf("expected an automatic undo handle: %q, %v", handle, err)
	}
	alias, err := st.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringOperationHandle)
	if err != nil || alias != handle {
		t.Fatalf("operation handle did not expose the automatic undo handle: %q, %v", alias, err)
	}
	return handle
}

func commitRollingUndoTestSQL(t *testing.T, h *sqlHarness, sql string) string {
	t.Helper()
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	if err := st.SetSqlQuery(h.ctx, sql); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ExecuteUpdate(h.ctx); err != nil {
		t.Fatal(err)
	}
	return rollingUndoTestHandle(t, h, st)
}

func rollingUndoTestRecord(t *testing.T, h *sqlHarness, raw goredis.UniversalClient, handle string) rollingUndoRecord {
	t.Helper()
	_, key, _ := decodeRollingUndoHandle(handle)
	var record rollingUndoRecord
	value, err := raw.HGet(h.ctx, snapshotMetadataGraph, "u:"+key).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(value, &record); err != nil {
		t.Fatal(err)
	}
	return record
}

func TestSnapshotRollingUndoSupersedesAndReleases(t *testing.T) {
	h, raw, _ := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE target(v INTEGER)")
	h.exec("CREATE TABLE other(v INTEGER)")
	first := commitRollingUndoTestSQL(t, h, "INSERT INTO target VALUES(1)")
	old := rollingUndoTestRecord(t, h, raw, first)
	second := commitRollingUndoTestSQL(t, h, "UPDATE target SET v=2")
	h.exec("INSERT INTO other VALUES(99)")
	s := snapshotTestStore(t, raw)
	snapshotReapTest(s, h.ctx)
	_, key, _ := decodeRollingUndoHandle(first)
	if n := raw.Exists(h.ctx, snapshotWorkspace(old.Source)+key).Val(); n != 0 {
		t.Fatal("superseded native undo object was not reclaimed")
	}
	var ae adbc.Error
	if err := undoTestWrite(t, h, first); !errors.As(err, &ae) || string(ae.SqlState[:]) != "40001" {
		t.Fatalf("superseded handle: %v", err)
	}
	if err := undoTestWrite(t, h, second); err != nil {
		t.Fatal(err)
	}
	h.expectRows("SELECT v FROM target", "1")
	h.expectRows("SELECT v FROM other", "99")
	third := commitRollingUndoTestSQL(t, h, "DELETE FROM target")
	h.exec("DROP TABLE target")
	h.exec("CREATE TABLE target(v INTEGER)")
	if err := undoTestWrite(t, h, third); !errors.As(err, &ae) || string(ae.SqlState[:]) != "40001" {
		t.Fatalf("recreated table handle: %v", err)
	}
	if raw.HExists(h.ctx, snapshotMetadataGraph, "u:"+key).Val() {
		t.Fatal("drop did not release the rolling undo record")
	}
	snapshotReapTest(s, h.ctx)
	assertSnapshotDataReferences(t, h, s)
}

func TestSnapshotRollingUndoCompactionAndCatalogCapacity(t *testing.T) {
	h, raw, _ := newSnapshotHarnessMode(t, false, false)
	s := snapshotTestStore(t, raw)
	for i := 0; i < 20; i++ {
		h.exec(fmt.Sprintf("CREATE TABLE t%d(v INTEGER)", i))
		h.exec(fmt.Sprintf("INSERT INTO t%d VALUES(%d)", i, i))
	}
	noAdmissionPins(t, h, raw)
	h.exec("UPDATE t0 SET v=2")
	h.exec("UPDATE t0 SET v=3")
	handle := commitRollingUndoTestSQL(t, h, "DELETE FROM t0")
	prior := rollingUndoTestRecord(t, h, raw, handle)
	snapshotDrainCompactionTest(t, s)
	after := rollingUndoTestRecord(t, h, raw, handle)
	if after.Version == prior.Version || after.Source != prior.Source || after.Commit != prior.Commit {
		t.Fatal("compaction did not advance just the undo version fence", prior, after)
	}
	if err := undoTestWrite(t, h, handle); err != nil {
		t.Fatal(err)
	}
	h.expectRows("SELECT v FROM t0", "3")
	h.expectRows("SELECT v FROM t19", "19")
}

func TestSnapshotRollingUndoArrowAppend(t *testing.T) {
	h, _, _ := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE target(id BIGINT NOT NULL)")
	st, _ := admissionStatement(t, h.conn, "target", adbc.OptionValueIngestModeAppend, 9, nil)
	if n, err := st.ExecuteUpdate(h.ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	handle := rollingUndoTestHandle(t, h, st)
	h.expectRows("SELECT id FROM target", "9")
	if err := undoTestWrite(t, h, handle); err != nil {
		t.Fatal(err)
	}
	h.expectRows("SELECT COUNT(*) FROM target", "0")
}

func TestSnapshotRollingUndoRebasedAppendUsesImmediatePredecessor(t *testing.T) {
	h, raw, _ := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE t(id BIGINT NOT NULL)")
	s := snapshotTestStore(t, raw)
	a, ap, aid := stageParallelAppend(t, h, s, "INSERT INTO t VALUES(1)")
	b, bp, bid := stageParallelAppend(t, h, s, "INSERT INTO t VALUES(2)")
	markRollingUndo(a, ap.appendTarget)
	markRollingUndo(b, bp.appendTarget)
	if err := s.publishSnapshot(a, ap, aid); err != nil {
		t.Fatal(err)
	}
	ap.release()
	if err := s.publishSnapshot(b, bp, bid); err != nil {
		t.Fatal(err)
	}
	bp.release()
	var handle string
	recordRollingUndoHandle(context.WithValue(b, rollingUndoHandleKey{}, &handle), nil)
	if err := undoTestWrite(t, h, handle); err != nil {
		t.Fatal(err)
	}
	h.expectRows("SELECT id FROM t", "1")
}
