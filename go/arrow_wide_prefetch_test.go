// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// A wide scan spanning several discovery pages must consume module IPC columns
// directly while preserving lookahead instead of materializing [][]any replies.
func TestSQLArrowWidePrefetchKeepsColumns(t *testing.T) {
	testSQLArrowWidePrefetch(t, false)
}

func TestSQLArrowTypedWidePrefetch(t *testing.T) {
	if os.Getenv("REDIS_ARROW_TYPED_TEST") != "1" {
		t.Skip("requires the typed module fixture")
	}
	for _, mode := range []string{"0", "1"} {
		t.Run("typed="+mode, func(t *testing.T) { t.Setenv("REDIS_ARROW_TYPED_HASH", mode); testSQLArrowWidePrefetch(t, true) })
	}
}

func testSQLArrowWidePrefetch(t *testing.T, typed bool) {
	if os.Getenv("REDIS_ARROW_HASH_TEST") != "1" {
		t.Skip("requires the module-enabled Software fixture")
	}
	var h *sqlHarness
	if typed {
		h = newSQLHarnessWithOptions(t, map[string]string{OptionStringBackend: "arrow"})
	} else {
		h = newSQLHarness(t)
	}
	const table = "it_arrow_wide_projection"
	const count = 5000
	h.dropTables(table)
	t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	b := array.NewInt64Builder(memory.DefaultAllocator)
	defer b.Release()
	for row := range count {
		b.Append(int64(row))
	}
	ids := b.NewArray()
	defer ids.Release()
	for row := range count {
		if row%7 == 0 {
			b.AppendNull()
		} else {
			b.Append(9007199254740993 + int64(row))
		}
	}
	values := b.NewArray()
	defer values.Release()
	fields, columns := make([]arrow.Field, 64), make([]arrow.Array, 64)
	for col := range fields {
		fields[col] = arrow.Field{Name: fmt.Sprintf("c%d", col), Type: arrow.PrimitiveTypes.Int64, Nullable: true}
		columns[col] = values
	}
	columns[0] = ids
	record := array.NewRecordBatch(arrow.NewSchema(fields, nil), columns, count)
	defer record.Release()
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetOption(h.ctx, adbc.OptionKeyIngestTargetTable, table); err != nil {
		t.Fatal(err)
	}
	if err := st.Bind(h.ctx, record); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ExecuteUpdate(h.ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(h.ctx); err != nil {
		t.Fatal(err)
	}
	if typed {
		h.exec("ALTER TABLE " + table + " ADD COLUMN appended_default BIGINT DEFAULT 7")
		h.exec("UPDATE " + table + " SET appended_default=NULL WHERE c0=1")
	}
	stmt, r, _ := h.openStmtStream(h.ctx, h.conn, "SELECT * FROM "+table, nil, map[string]string{
		OptionStringScanTransport: "arrow", OptionIntStreamBatchRows: "128",
	})
	defer r.Release()
	sr, ok := inspectionReader(r).(*streamReader)
	if !ok || sr.it == nil || sr.it.projection == nil {
		t.Fatalf("expected a projected stream, got %T", r)
	}
	if scanPrefetchEnabled && sr.it.prefetch == nil {
		t.Fatal("wide Arrow projection lost producer overlap")
	}
	seen := make([]bool, count)
	rows := 0
	for r.Next() {
		rec := r.RecordBatch()
		for row := range int(rec.NumRows()) {
			id := rec.Column(0).(*array.Int64).Value(row)
			if id < 0 || id >= count || seen[id] {
				t.Fatalf("invalid or duplicate id %d", id)
			}
			seen[id], rows = true, rows+1
			if typed {
				a := rec.Column(64).(*array.Int64)
				if a.IsNull(row) != (id == 1) || id != 1 && a.Value(row) != 7 {
					t.Fatal("typed export lost ALTER default or explicit NULL")
				}
			}
			for col := 1; col < 64; col++ {
				a := rec.Column(col).(*array.Int64)
				if a.IsNull(row) != (id%7 == 0) || !a.IsNull(row) && a.Value(row) != 9007199254740993+id {
					t.Fatalf("wrong exact integer/NULL at row %d column %d", id, col)
				}
			}
		}
	}
	if r.Err() != nil || rows != count {
		t.Fatalf("rows=%d error=%v", rows, r.Err())
	}
	raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
	if err != nil {
		t.Fatal(err)
	}
	var metrics map[string]int64
	if err := json.Unmarshal([]byte(raw), &metrics); err != nil {
		t.Fatal(err)
	}
	if typed && (metrics["typed_hash_pages"] > 0) != (os.Getenv("REDIS_ARROW_TYPED_HASH") == "1") {
		t.Fatalf("typed path not selected as requested: %v", metrics)
	}
	if metrics["columnar_pages"] == 0 || metrics["rows"] != count {
		t.Fatalf("lost columnar pages or rows: %v", metrics)
	}
}
