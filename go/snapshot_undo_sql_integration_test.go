// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestSnapshotSQLUndoUsesSessionHandle(t *testing.T) {
	h, _, db := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE t(v INTEGER)")
	h.expectRows("SHOW redis_adbc.undo_handle", "")
	h.exec("INSERT INTO t VALUES (10)")
	h.exec("UPDATE t SET v=20")
	rows, _ := h.query("SHOW redis_adbc.undo_handle")
	if len(rows) != 1 || !validRollingUndoHandle(rows[0]) {
		t.Fatalf("expected a handle from SHOW, got %q", rows)
	}
	first := rows[0]
	h.expectRows("SELECT current_setting('redis_adbc.undo_handle')", first)

	conn, err := db.Open(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(h.ctx)
	other := &sqlHarness{t: t, ctx: h.ctx, conn: conn}
	other.expectRows("SHOW redis_adbc.undo_handle", "")
	other.exec("UPDATE t SET v=30")
	h.expectRows("SHOW redis_adbc.undo_handle", first)
	h.expectError("CALL redis_adbc.undo(current_setting('redis_adbc.undo_handle'))", "no longer the last undoable write")
	h.expectRows("SELECT v FROM t", "30")

	rows, _ = other.query("SHOW redis_adbc.undo_handle")
	if len(rows) != 1 || !validRollingUndoHandle(rows[0]) {
		t.Fatalf("expected a handle from the second connection, got %q", rows)
	}
	h.exec("CALL redis_adbc.undo('" + rows[0] + "')")
	h.expectRows("SELECT v FROM t", "20")
	h.expectError("CALL redis_adbc.undo('"+rows[0]+"')", "no longer the last undoable write")
}

func TestSnapshotSQLUndoBoundHandleAndErrors(t *testing.T) {
	h, _, _ := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE t(id INTEGER, v INTEGER)")
	h.exec("INSERT INTO t VALUES (1, 10)")
	h.exec("DELETE FROM t WHERE id=1")
	rows, _ := h.query("SHOW redis_adbc.undo_handle")
	if len(rows) != 1 || !validRollingUndoHandle(rows[0]) {
		t.Fatalf("expected a handle from SHOW, got %q", rows)
	}
	h.expectError("SET redis_adbc.undo_handle = 'fake'", "cannot be changed")
	h.expectError("CALL redis_adbc.undo(NULL)", "requires a valid text undo handle")
	h.expectError("CALL redis_adbc.undo(42)", "requires a valid text undo handle")
	h.expectError("CALL redis_adbc.undo('fake')", "requires a valid text undo handle")
	h.expectError("CALL redis_adbc.unknown('fake')", "unknown procedure")
	h.expectRows("SELECT COUNT(*) FROM t", "0")

	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	if err := st.SetSqlQuery(h.ctx, "CALL redis_adbc.undo(handle => $1)"); err != nil {
		t.Fatal(err)
	}
	if err := st.Prepare(h.ctx); err != nil {
		t.Fatal(err)
	}
	schema, err := st.GetParameterSchema(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if schema.NumFields() != 1 || schema.Field(0).Type.ID() != arrow.STRING {
		t.Fatalf("wrong parameter schema: %v", schema)
	}
	b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer b.Release()
	b.Field(0).(*array.StringBuilder).Append(rows[0])
	rec := b.NewRecordBatch()
	defer rec.Release()
	if err := st.Bind(h.ctx, rec); err != nil {
		t.Fatal(err)
	}
	if n, err := st.ExecuteUpdate(h.ctx); err != nil || n != 0 {
		t.Fatalf("bound CALL: %d, %v", n, err)
	}
	h.expectRows("SELECT id,v FROM t", "1|10")

	if err := st.Bind(h.ctx, rec); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ExecuteUpdate(h.ctx); sqlState(err) != "40001" {
		t.Fatalf("reused handle: SQLSTATE %s, %v", sqlState(err), err)
	}
	if err := st.SetOption(h.ctx, OptionStringOperationAction, "prepare"); err != nil {
		t.Fatal(err)
	}
	if err := st.Bind(h.ctx, rec); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ExecuteUpdate(h.ctx); !isStatus(err, adbc.StatusNotImplemented) {
		t.Fatalf("prepared retained operation accepted CALL: %v", err)
	}
}
