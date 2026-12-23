// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"slices"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
)

func returnedUndoHandle(t *testing.T, h *sqlHarness, sql, wantFields string, wantRows ...string) string {
	t.Helper()
	rows, schema := h.query(sql)
	if got := fieldNames(schema); got != wantFields {
		t.Fatalf("fields %q, want %q", got, wantFields)
	}
	if len(rows) != len(wantRows) {
		t.Fatalf("rows %v, want %d", rows, len(wantRows))
	}
	var handle string
	for i, row := range rows {
		prefix, candidate, found := strings.Cut(row, "|undo:")
		if !found || !validRollingUndoHandle("undo:"+candidate) {
			t.Fatalf("row %d has no undo handle", i)
		}
		if i == 0 {
			handle = "undo:" + candidate
		} else if "undo:"+candidate != handle {
			t.Fatal("one write returned different handles")
		}
		rows[i] = prefix
	}
	slices.Sort(rows)
	if !slices.Equal(rows, wantRows) {
		t.Fatalf("rows %v, want %v", rows, wantRows)
	}
	return handle
}

func TestSnapshotUndoReturningDML(t *testing.T) {
	h, _, _ := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE t(id INTEGER PRIMARY KEY, v INTEGER)")
	first := returnedUndoHandle(t, h,
		"INSERT INTO t VALUES(1,10),(2,20) RETURNING *, redis_adbc.undo_handle()",
		"id|v|undo_handle", "1|10", "2|20")
	second := returnedUndoHandle(t, h,
		"UPDATE t SET v=v+1 RETURNING id, v, redis_adbc.undo_handle() AS receipt",
		"id|v|receipt", "1|11", "2|21")
	if err := h.execErr("CALL redis_adbc.undo('" + first + "')"); sqlState(err) != "40001" {
		t.Fatalf("stale INSERT handle: SQLSTATE %s, %v", sqlState(err), err)
	}
	h.exec("CALL redis_adbc.undo('" + second + "')")
	h.expectRows("SELECT id,v FROM t ORDER BY id", "1|10", "2|20")

	deleted := returnedUndoHandle(t, h,
		"DELETE FROM t WHERE id=2 RETURNING id, v, redis_adbc.undo_handle()",
		"id|v|undo_handle", "2|20")
	h.exec("CALL redis_adbc.undo('" + deleted + "')")
	h.expectRows("SELECT id,v FROM t ORDER BY id", "1|10", "2|20")

	merged := returnedUndoHandle(t, h,
		`MERGE INTO t d USING (SELECT 2 AS id) s ON d.id=s.id
		  WHEN MATCHED THEN UPDATE SET v=40
		  RETURNING merge_action() AS action, d.id, d.v, "redis_adbc"."undo_handle"()`,
		"action|id|v|undo_handle", "UPDATE|2|40")
	h.exec("CALL redis_adbc.undo('" + merged + "')")
	h.expectRows("SELECT id,v FROM t ORDER BY id", "1|10", "2|20")
}

func TestSnapshotUndoReturningEmptyAndRefused(t *testing.T) {
	h, _, _ := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE t(id INTEGER PRIMARY KEY)")
	handle := returnedUndoHandle(t, h,
		"INSERT INTO t VALUES(1) RETURNING id, redis_adbc.undo_handle()",
		"id|undo_handle", "1")
	query := "UPDATE t SET id=2 WHERE FALSE RETURNING redis_adbc.undo_handle() AS receipt"
	schema, err := h.executeSchema(query)
	if err != nil || schema.NumFields() != 1 || fieldNames(schema) != "receipt" || schema.Field(0).Type.ID() != arrow.STRING {
		t.Fatalf("RETURNING schema: %v, %v", schema, err)
	}
	h.expectReturning(query, "receipt")
	h.expectError("INSERT INTO t VALUES(2) RETURNING redis_adbc.undo_handle(), 1/(id-2)", "division by zero")
	h.expectRows("SELECT id FROM t", "1")
	h.expectError(`WITH d AS (DELETE FROM t RETURNING redis_adbc.undo_handle() AS receipt)
		SELECT receipt FROM d`, "requires a standalone RETURNING item")
	h.exec("CREATE TEMP TABLE tt(v INTEGER)")
	h.expectError("INSERT INTO tt VALUES(123) RETURNING redis_adbc.undo_handle()", "requires a standalone RETURNING item")
	h.expectRows("SELECT COUNT(*) FROM tt", "0")
	h.expectRows("SHOW redis_adbc.undo_handle", handle)
	h.exec("CALL redis_adbc.undo('" + handle + "')")
	h.expectRows("SELECT COUNT(*) FROM t", "0")
}
