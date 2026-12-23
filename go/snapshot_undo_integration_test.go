// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

func commitUndoTestWrite(t *testing.T, h *sqlHarness, sql string, rows int64) string {
	t.Helper()
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	if err := st.SetOption(h.ctx, OptionStringOperationAction, "commit_with_undo"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSqlQuery(h.ctx, sql); err != nil {
		t.Fatal(err)
	}
	if n, err := st.ExecuteUpdate(h.ctx); err != nil || n != rows {
		t.Fatalf("%s: affected %d, err %v", sql, n, err)
	}
	handle, err := st.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringOperationHandle)
	if err != nil || (rows > 0 && !snapshotMetadataID(handle)) || (rows == 0 && handle != "") {
		t.Fatal(handle, err)
	}
	return handle
}

func undoTestWrite(t *testing.T, h *sqlHarness, handle string) error {
	t.Helper()
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	if err := st.SetOption(h.ctx, OptionStringOperationAction, "undo"); err != nil {
		t.Fatal(err)
	}
	if err := st.SetOption(h.ctx, OptionStringOperationHandle, handle); err != nil {
		t.Fatal(err)
	}
	_, err = st.ExecuteUpdate(h.ctx)
	return err
}

func TestSnapshotUndoRestoresTableAndPreservesUnrelatedCommit(t *testing.T) {
	h, raw, db := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE target(id INTEGER PRIMARY KEY, v INTEGER)")
	h.exec("INSERT INTO target VALUES (1,10),(2,20)")
	h.exec("CREATE TABLE other(v INTEGER)")
	handle := commitUndoTestWrite(t, h, "UPDATE target SET v=v+100", 2)
	h.expectRows("SELECT v FROM target ORDER BY id", "110", "120")
	h.exec("INSERT INTO other VALUES (7)")
	maintenance := snapshotTestStore(t, raw)
	snapshotReapTest(maintenance, h.ctx)

	otherConn, err := db.Open(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer otherConn.Close(h.ctx)
	other := &sqlHarness{t: t, ctx: h.ctx, conn: otherConn}
	viewConn, err := db.Open(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer viewConn.Close(h.ctx)
	view := &sqlHarness{t: t, ctx: h.ctx, conn: viewConn}
	if err := viewConn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringReadSnapshotAction, "acquire"); err != nil {
		t.Fatal(err)
	}
	if err := undoTestWrite(t, other, handle); err != nil {
		t.Fatal(err)
	}
	view.expectRows("SELECT v FROM target ORDER BY id", "110", "120")
	if err := viewConn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringReadSnapshotAction, "release"); err != nil {
		t.Fatal(err)
	}
	h.expectRows("SELECT v FROM target ORDER BY id", "10", "20")
	h.expectRows("SELECT v FROM other", "7")
	var ae adbc.Error
	if err := undoTestWrite(t, other, handle); !errors.As(err, &ae) || ae.Code != adbc.StatusNotFound {
		t.Fatalf("used handle: %v", err)
	}
	snapshotReapTest(maintenance, h.ctx)
	assertSnapshotDataReferences(t, h, maintenance)
}

func TestSnapshotUndoRefusesExpiredHandle(t *testing.T) {
	h, raw, _ := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE target(v INTEGER)")
	handle := commitUndoTestWrite(t, h, "INSERT INTO target VALUES (1)", 1)
	field := "p:" + handle
	payload, err := raw.HGet(h.ctx, snapshotCatalogKey, field).Bytes()
	if err != nil {
		t.Fatal(err)
	}
	var saved map[string]any
	if err := json.Unmarshal(payload, &saved); err != nil {
		t.Fatal(err)
	}
	saved["expires"] = 0
	payload, err = json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.HSet(h.ctx, snapshotCatalogKey, field, payload).Err(); err != nil {
		t.Fatal(err)
	}
	var ae adbc.Error
	if err := undoTestWrite(t, h, handle); !errors.As(err, &ae) || ae.Code != adbc.StatusNotFound {
		t.Fatalf("expired undo: %v", err)
	}
	h.expectRows("SELECT v FROM target", "1")
}

func TestSnapshotUndoRefusesChangedTable(t *testing.T) {
	h, _, _ := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE target(v INTEGER)")
	handle := commitUndoTestWrite(t, h, "INSERT INTO target VALUES (1)", 1)
	commitUndoTestWrite(t, h, "UPDATE target SET v=5 WHERE FALSE", 0)
	h.exec("INSERT INTO target VALUES (2)")
	var ae adbc.Error
	if err := undoTestWrite(t, h, handle); !errors.As(err, &ae) || string(ae.SqlState[:]) != "40001" {
		t.Fatalf("stale undo: %v", err)
	}
	h.expectRows("SELECT v FROM target ORDER BY v", "1", "2")
	h.exec("DROP TABLE target")
	h.exec("CREATE TABLE target(v INTEGER)")
	if err := undoTestWrite(t, h, handle); !errors.As(err, &ae) || string(ae.SqlState[:]) != "40001" {
		t.Fatalf("recreated table undo: %v", err)
	}
	h.expectRows("SELECT COUNT(*) FROM target", "0")
}

func TestSnapshotUndoSurvivesCompaction(t *testing.T) {
	h, raw, _ := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE target(v INTEGER)")
	h.exec("INSERT INTO target VALUES (1)")
	h.exec("UPDATE target SET v=2")
	h.exec("UPDATE target SET v=3")
	handle := commitUndoTestWrite(t, h, "DELETE FROM target", 1)
	snapshotDrainCompactionTest(t, snapshotTestStore(t, raw))
	var saved snapshotUndoPin
	pin := raw.HGet(h.ctx, snapshotCatalogKey, "p:"+handle)
	if err := json.Unmarshal([]byte(pin.Val()), &saved); err != nil || saved.Version == handle {
		t.Fatalf("test did not compact the tracked descriptor: %v %v", saved.Version, err)
	}
	h.expectRows("SELECT COUNT(*) FROM target", "0")
	if err := undoTestWrite(t, h, handle); err != nil {
		t.Fatal(err)
	}
	h.expectRows("SELECT v FROM target", "3")
}

func TestSnapshotUndoArrowAppend(t *testing.T) {
	h, _, _ := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE target(v INTEGER)")
	h.exec("INSERT INTO target VALUES (7)")
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	for key, value := range map[string]string{
		OptionStringOperationAction:     "commit_with_undo",
		adbc.OptionKeyIngestTargetTable: "target",
		adbc.OptionKeyIngestMode:        adbc.OptionValueIngestModeAppend,
	} {
		if err := st.SetOption(h.ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	schema := arrow.NewSchema([]arrow.Field{{Name: "v", Type: arrow.PrimitiveTypes.Int32, Nullable: true}}, nil)
	builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer builder.Release()
	builder.Field(0).(*array.Int32Builder).Append(11)
	record := builder.NewRecordBatch()
	defer record.Release()
	if err := st.Bind(h.ctx, record); err != nil {
		t.Fatal(err)
	}
	if n, err := st.ExecuteUpdate(h.ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	handle, err := st.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringOperationHandle)
	if err != nil || !snapshotMetadataID(handle) {
		t.Fatal(handle, err)
	}
	h.expectRows("SELECT v FROM target ORDER BY v", "7", "11")
	if err := undoTestWrite(t, h, handle); err != nil {
		t.Fatal(err)
	}
	h.exec("INSERT INTO target VALUES (13)")
	h.expectRows("SELECT v FROM target ORDER BY v", "7", "13")
}

type snapshotUndoPublishHook struct {
	snapshotHook
	before func()
	fired  atomic.Bool
}

func (h *snapshotUndoPublishHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		args := snapshotObservedControlArgs(cmd)
		if len(args) > 2 && args[1] == snapshotControl {
			keys, err := strconv.Atoi(fmt.Sprint(args[2]))
			op := 3 + keys
			if err == nil && op < len(args) && args[op] == "publish" && h.fired.CompareAndSwap(false, true) {
				h.before()
			}
		}
		return next(ctx, cmd)
	}
}

func TestSnapshotUndoPublicationRace(t *testing.T) {
	testSnapshotUndoPublicationRace(t, func(t *testing.T, h *sqlHarness, sql string) string {
		return commitUndoTestWrite(t, h, sql, 1)
	})
}

func TestSnapshotRollingUndoPublicationRace(t *testing.T) {
	testSnapshotUndoPublicationRace(t, commitRollingUndoTestSQL)
}

func testSnapshotUndoPublicationRace(t *testing.T, commit func(*testing.T, *sqlHarness, string) string) {
	for _, table := range []string{"other", "target"} {
		t.Run(table, func(t *testing.T) {
			h, raw, _ := newSnapshotHarnessMode(t, false, false)
			h.exec("CREATE TABLE target(v INTEGER)")
			h.exec("CREATE TABLE other(v INTEGER)")
			h.exec("INSERT INTO target VALUES (1)")
			handle := commit(t, h, "UPDATE target SET v=2")
			racing := snapshotTestStore(t, raw)
			ctx, pin, id := snapshotStageSQL(t, racing, h.ctx, table, "INSERT INTO "+table+" VALUES (3)")
			defer pin.release()
			st, err := h.conn.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			client := st.(*statementImpl).conn.store.client
			st.Close(h.ctx)
			hook := &snapshotUndoPublishHook{before: func() {
				if err := racing.publishSnapshot(ctx, pin, id); err != nil {
					t.Fatal(err)
				}
			}}
			addTestHook(client, hook)
			err = undoTestWrite(t, h, handle)
			if !hook.fired.Load() {
				t.Fatal("racing publication did not run")
			}
			if table == "other" {
				if err != nil {
					t.Fatal(err)
				}
				h.expectRows("SELECT v FROM target", "1")
				h.expectRows("SELECT v FROM other", "3")
			} else {
				var ae adbc.Error
				if !errors.As(err, &ae) || string(ae.SqlState[:]) != "40001" {
					t.Fatalf("racing write was not fenced: %v", err)
				}
				h.expectRows("SELECT v FROM target ORDER BY v", "2", "3")
			}
		})
	}
}
