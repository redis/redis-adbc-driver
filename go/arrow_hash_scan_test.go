// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/ipc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestDecodeArrowHashPage(t *testing.T) {
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "__key", Type: arrow.BinaryTypes.Binary},
		{Name: "0", Type: arrow.BinaryTypes.Binary, Nullable: true},
	}, nil)
	builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer builder.Release()
	keyColumn := builder.Field(0).(*array.BinaryBuilder)
	valueColumn := builder.Field(1).(*array.BinaryBuilder)
	keyColumn.AppendValues([][]byte{[]byte("a"), []byte("b"), []byte("c")}, nil)
	valueColumn.Append([]byte{0, 0xff})
	valueColumn.AppendNull()
	valueColumn.Append(nil)
	record := builder.NewRecordBatch()
	defer record.Release()
	var payload bytes.Buffer
	writer := ipc.NewWriter(&payload, ipc.WithSchema(schema))
	if err := writer.Write(record); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	keys := []string{"a", "", "b", "c"}
	positions := []int{0, 2, 3}
	values := make([][]any, len(keys))
	if err := decodeArrowHashPage(payload.Bytes(), keys, positions, 1, values); err != nil {
		t.Fatal(err)
	}
	want := [][]any{{string([]byte{0, 0xff})}, nil, {nil}, {""}}
	if !reflect.DeepEqual(values, want) {
		t.Fatalf("decoded values = %#v, want %#v", values, want)
	}
	for _, malformed := range [][]byte{
		payload.Bytes()[:payload.Len()-1],
		append(bytes.Clone(payload.Bytes()), payload.Bytes()...),
	} {
		if err := decodeArrowHashPage(malformed, keys, positions, 1, values); err == nil {
			t.Fatal("accepted malformed IPC")
		}
	}
	keys[0], keys[2] = keys[2], keys[0]
	if err := decodeArrowHashPage(payload.Bytes(), keys, positions, 1, values); err == nil {
		t.Fatal("accepted rows out of key order")
	}
}

func TestSQLArrowHashScan(t *testing.T) {
	if os.Getenv("REDIS_ARROW_HASH_TEST") != "1" {
		t.Skip("set REDIS_ARROW_HASH_TEST=1 with REDIS_URI for a module-enabled test database")
	}
	if os.Getenv("REDIS_URI") == "" {
		t.Fatal("REDIS_ARROW_HASH_TEST=1 requires REDIS_URI")
	}
	h := newSQLHarness(t)
	h.exec("CREATE TABLE arrow_scan_fact (id BIGINT PRIMARY KEY, dim BIGINT, amount BIGINT)")
	h.exec("CREATE TABLE arrow_scan_dim (id BIGINT PRIMARY KEY, label TEXT)")
	h.t.Cleanup(func() { h.exec("DROP TABLE arrow_scan_fact"); h.exec("DROP TABLE arrow_scan_dim") })
	h.exec("INSERT INTO arrow_scan_fact VALUES (1, 1, 2), (2, 1, NULL), (3, 2, 3), (4, 1, 5)")
	h.exec("INSERT INTO arrow_scan_dim VALUES (1, 'a'), (2, 'b')")
	h.exec("UPDATE arrow_scan_fact SET amount=7 WHERE id=1")
	h.exec("DELETE FROM arrow_scan_fact WHERE id=4")
	sql := "SELECT d.label, COUNT(f.id), SUM(f.amount) FROM arrow_scan_fact f JOIN arrow_scan_dim d ON f.dim=d.id GROUP BY d.label ORDER BY d.label"
	want, schema := h.query(sql)

	checkSQLArrowHashScan(t, h, sql, want, schema)
}

func checkSQLArrowHashScan(t *testing.T, h *sqlHarness, sql string, want []string, schema *arrow.Schema) {
	t.Helper()
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	diagnosticsFile := filepath.Join(t.TempDir(), "arrow-scan.json")
	for key, value := range map[string]string{
		OptionStringScanTransport:            "arrow",
		OptionStringAggregatePushdown:        PushdownNone,
		OptionStringExecutionDiagnosticsFile: diagnosticsFile,
	} {
		if err := stmt.SetOption(h.ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := stmt.SetSqlQuery(h.ctx, sql); err != nil {
		t.Fatal(err)
	}
	reader, _, err := stmt.ExecuteQuery(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Release()
	if !schema.Equal(reader.Schema()) {
		t.Fatalf("Arrow transport schema = %v, want %v", reader.Schema(), schema)
	}
	var rows []string
	for reader.Next() {
		record := reader.RecordBatch()
		for row := range int(record.NumRows()) {
			var cells []string
			for col := range int(record.NumCols()) {
				cells = append(cells, record.Column(col).ValueStr(row))
			}
			rows = append(rows, strings.Join(cells, "|"))
		}
	}
	if err := reader.Err(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("Arrow transport rows = %v, want %v", rows, want)
	}
	raw, err := os.ReadFile(diagnosticsFile)
	if err != nil {
		t.Fatal(err)
	}
	var proof struct {
		Pages int `json:"arrow_hash_pages"`
		Rows  int `json:"arrow_hash_rows"`
	}
	if err := json.Unmarshal(raw, &proof); err != nil || proof.Pages < 1 || proof.Rows < proof.Pages {
		t.Fatalf("expected decoded ARROW.HMGET pages in diagnostics, got %v (%v)", proof, err)
	}
	metricsJSON, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
	if err != nil {
		t.Fatal(err)
	}
	var metrics map[string]int64
	if err := json.Unmarshal([]byte(metricsJSON), &metrics); err != nil {
		t.Fatal(err)
	}
	if metrics["hmget_pages"]+metrics["hgetall_pages"] != int64(proof.Pages) ||
		metrics["rows"] != int64(proof.Rows) || metrics["ipc_bytes"] <= 0 ||
		metrics["request_ns"] <= 0 || metrics["decode_ns"] <= 0 {
		t.Fatalf("invalid Arrow statement metrics %s; diagnostics %+v", metricsJSON, proof)
	}
}

func TestSQLArrowHashExternalModes(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 with REDIS_URI for a disposable module-enabled database")
	}
	if os.Getenv("REDIS_URI") == "" {
		t.Fatal("REDIS_ARROW_EXTERNAL_TEST=1 requires REDIS_URI")
	}
	for _, mode := range []string{"live", "unmanaged"} {
		t.Run(mode, func(t *testing.T) {
			f := newHashFixture(t, "it:arrow_module:"+mode+":")
			h := f.h
			f.hset(f.prefix+"first", "qty", "60")
			f.hset(f.prefix+"null", "unselected", "preserve")
			opts := HashAdoptOptions{Mode: mode, Prefix: f.prefix, Table: "arrow_module_external",
				Types: map[string]string{"qty": "BIGINT"}, Apply: true}
			table := "arrow_module_external"
			if mode == "live" {
				registerLive(t, h, h.ctx, f.opts, opts)
				if err := h.conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringLiveTables, "true"); err != nil {
					t.Fatal(err)
				}
				table = "redis_live." + table
			} else {
				index := "it_arrow_module_external"
				if err := f.raw.Do(h.ctx, "FT.CREATE", index, "ON", "HASH", "PREFIX", 1, f.prefix,
					"SCHEMA", "qty", "NUMERIC", "unselected", "TAG").Err(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = f.raw.Do(h.ctx, "FT.DROPINDEX", index).Err() })
				if err := (&store{client: f.raw}).awaitIndexReady(h.ctx, index); err != nil {
					t.Fatal(err)
				}
				if report, err := AdoptHashes(h.ctx, f.opts, opts); err != nil {
					t.Fatalf("unmanaged adoption: %v (%+v)", err, report)
				}
			}
			t.Cleanup(func() { h.exec("DROP TABLE " + table) })
			for _, query := range []string{
				"SELECT COALESCE(qty, -1) FROM " + table + " ORDER BY __key",
				"SELECT qty FROM " + table + " WHERE __key = '" + f.prefix + "first'",
			} {
				want, schema := h.query(query)
				checkSQLArrowHashScan(t, h, query, want, schema)
			}
		})
	}
}

func TestSQLNativeWithoutArrowModule(t *testing.T) {
	if os.Getenv("REDIS_NO_ARROW_TEST") != "1" {
		t.Skip("set REDIS_NO_ARROW_TEST=1 with REDIS_URI for a disposable database without the module")
	}
	h := newSQLHarness(t)
	h.exec("CREATE TABLE arrow_transport_probe (qty BIGINT)")
	t.Cleanup(func() { h.exec("DROP TABLE arrow_transport_probe") })
	h.exec("INSERT INTO arrow_transport_probe VALUES (10), (20)")
	sql := "SELECT SUM(qty) FROM arrow_transport_probe"
	h.expectRows(sql, "30")
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	for key, value := range map[string]string{
		OptionStringScanTransport:     "arrow",
		OptionStringAggregatePushdown: PushdownNone,
	} {
		if err := stmt.SetOption(h.ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := stmt.SetSqlQuery(h.ctx, sql); err != nil {
		t.Fatal(err)
	}
	reader, _, err := stmt.ExecuteQuery(h.ctx)
	if reader != nil {
		reader.Release()
	}
	if !isStatus(err, adbc.StatusNotImplemented) {
		t.Fatalf("expected a missing Arrow command error, got %v", err)
	}
}
