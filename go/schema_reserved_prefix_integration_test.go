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

// ingestInt64 runs an Arrow ingestion of one int64 column a = 1, 2 into
// schema.table with mode and returns its error.
func ingestInt64(h *sqlHarness, schema, table, mode string) error {
	h.t.Helper()
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		h.t.Fatal(err)
	}
	defer st.Close(h.ctx)
	for k, v := range map[string]string{adbc.OptionKeyIngestTargetTable: table, adbc.OptionValueIngestTargetDBSchema: schema, adbc.OptionKeyIngestMode: mode} {
		if err := st.SetOption(h.ctx, k, v); err != nil {
			h.t.Fatal(err)
		}
	}
	b := array.NewInt64Builder(memory.DefaultAllocator)
	b.AppendValues([]int64{1, 2}, nil)
	col := b.NewArray()
	b.Release()
	defer col.Release()
	sc := arrow.NewSchema([]arrow.Field{{Name: "a", Type: arrow.PrimitiveTypes.Int64, Nullable: true}}, nil)
	rec := array.NewRecordBatch(sc, []arrow.Array{col}, 2)
	defer rec.Release()
	reader, err := array.NewRecordReader(sc, []arrow.RecordBatch{rec})
	if err != nil {
		h.t.Fatal(err)
	}
	defer reader.Release()
	if err := st.BindStream(h.ctx, reader); err != nil {
		h.t.Fatal(err)
	}
	_, err = st.ExecuteUpdate(h.ctx)
	return err
}

// plantLegacySchema publishes a schema the way CREATE SCHEMA wrote one before
// the pg_ prefix was refused: its catalog member and namespace OID.
func (h *sqlHarness) plantLegacySchema(name string) {
	h.t.Helper()
	s, ctx, pin := h.inspectionSnapshot(h.rawClient(), true)
	defer pin.release()
	wctx, work, err := s.beginSnapshotWrite(ctx, pin)
	if err != nil {
		h.t.Fatal(err)
	}
	defer s.abortSnapshot(pin, work)
	if err := s.redis(wctx).SAdd(wctx, schemasKey, name).Err(); err != nil {
		h.t.Fatal(err)
	}
	if err := s.ensureNamespaceOID(wctx, name); err != nil {
		h.t.Fatal(err)
	}
	if err := s.publishSnapshot(wctx, pin, work); err != nil {
		h.t.Fatal(err)
	}
}

// As in PostgreSQL, a new managed schema name may not begin with pg_ (SQLSTATE
// 42939): neither by CREATE SCHEMA, with or without IF NOT EXISTS, nor by
// creating an object in a schema that does not exist yet, which would add the
// name implicitly. Only lower-case pg_ is reserved.
func TestManagedSchemaNamesRefusePgPrefix(t *testing.T) {
	h := newSQLHarness(t)
	const name = "pg_it_reserved"
	cleanup := func() {
		for _, schema := range []string{name, "pg_temp_it_reserved", "pg_it_folded", "pg_", "PG_it_upper", "it_rsv_src"} {
			_ = h.execErr("DROP SCHEMA IF EXISTS " + quoteSQLName(schema) + " CASCADE")
		}
	}
	cleanup()
	t.Cleanup(cleanup)
	cases := []struct{ sql, name string }{
		{"CREATE SCHEMA pg_it_reserved", name},
		{"CREATE SCHEMA IF NOT EXISTS pg_it_reserved", name},
		{"CREATE SCHEMA pg_temp_it_reserved", "pg_temp_it_reserved"},
		{"CREATE SCHEMA PG_It_Folded", "pg_it_folded"},
		{"CREATE SCHEMA pg_", "pg_"},
		// Reserved system and temporary names report the same refusal.
		{"CREATE SCHEMA pg_catalog", "pg_catalog"},
		{"CREATE SCHEMA IF NOT EXISTS pg_catalog", "pg_catalog"},
		{"CREATE SCHEMA pg_temp", "pg_temp"},
		{"CREATE SCHEMA pg_temp_99", "pg_temp_99"},
		// Objects in a schema that does not exist would create it.
		{"CREATE TABLE pg_it_reserved.t (a INTEGER)", name},
		{"CREATE TABLE IF NOT EXISTS pg_it_reserved.t (a INTEGER)", name},
		{"CREATE TABLE pg_it_reserved.t AS SELECT 1 AS a", name},
		{"CREATE TABLE pg_temp_it_reserved.t (a INTEGER)", "pg_temp_it_reserved"},
		{"CREATE VIEW pg_it_reserved.v AS SELECT 1 AS a", name},
		{"CREATE OR REPLACE VIEW pg_it_reserved.v AS SELECT 1 AS a", name},
		{"CREATE SEQUENCE pg_it_reserved.s", name},
	}
	if !h.isFlex() {
		cases = append(cases, struct{ sql, name string }{"CREATE MATERIALIZED VIEW pg_it_reserved.mv AS SELECT 1 AS a", name})
	}
	for _, c := range cases {
		expectReservedSchemaName(t, h.execErr(c.sql), c.sql, c.name)
	}
	for _, mode := range []string{adbc.OptionValueIngestModeCreate, adbc.OptionValueIngestModeCreateAppend, adbc.OptionValueIngestModeReplace} {
		expectReservedSchemaName(t, ingestInt64(h, name, "t", mode), "Arrow "+mode+" into "+name+".t", name)
	}
	// Managed schemas cannot be renamed; the refusal creates nothing either.
	h.exec("CREATE SCHEMA it_rsv_src")
	if err := h.execErr("ALTER SCHEMA it_rsv_src RENAME TO pg_it_reserved"); err == nil {
		t.Error("ALTER SCHEMA … RENAME TO pg_it_reserved succeeded")
	}
	// Dropping what does not exist stays a no-op.
	for _, sql := range []string{"DROP TABLE IF EXISTS pg_it_reserved.t", "DROP VIEW IF EXISTS pg_it_reserved.v",
		"DROP SEQUENCE IF EXISTS pg_it_reserved.s", "DROP SCHEMA IF EXISTS pg_it_reserved"} {
		if err := h.execErr(sql); err != nil {
			t.Errorf("%s: %v", sql, err)
		}
	}
	h.expectRows(`SELECT schema_name FROM information_schema.schemata
		WHERE schema_name IN ('pg_it_reserved', 'pg_temp_it_reserved', 'pg_it_folded', 'pg_', 'it_rsv_src') ORDER BY 1`, "it_rsv_src")
	// The prefix test is case-sensitive.
	h.exec(`CREATE SCHEMA "PG_it_upper"`)
	h.exec(`CREATE TABLE "PG_it_upper".t (a INTEGER)`)
	h.expectRows(`SELECT schema_name FROM information_schema.schemata WHERE schema_name = 'PG_it_upper'`, "PG_it_upper")
}

// A pg_ schema that an earlier release created stays readable, writable and
// droppable. CREATE SCHEMA still refuses its name, as PostgreSQL checks the
// reserved prefix before it looks for an existing schema; once it is dropped,
// its name is new and refused everywhere.
func TestLegacyPgSchemaStaysUsable(t *testing.T) {
	h := newSQLHarness(t)
	const name = "pg_it_legacy"
	_ = h.execErr("DROP SCHEMA IF EXISTS " + name + " CASCADE")
	t.Cleanup(func() { _ = h.execErr("DROP SCHEMA IF EXISTS " + name + " CASCADE") })
	h.plantLegacySchema(name)
	h.expectRows("SELECT schema_name FROM information_schema.schemata WHERE schema_name = '"+name+"'", name)
	expectReservedSchemaName(t, h.execErr("CREATE SCHEMA "+name), "CREATE SCHEMA "+name, name)
	expectReservedSchemaName(t, h.execErr("CREATE SCHEMA IF NOT EXISTS "+name), "CREATE SCHEMA IF NOT EXISTS "+name, name)

	h.exec("CREATE TABLE " + name + ".t (a INTEGER)")
	h.exec("INSERT INTO " + name + ".t VALUES (1), (2)")
	h.exec("CREATE TABLE " + name + ".c AS SELECT a * 10 AS a FROM " + name + ".t")
	h.exec("CREATE VIEW " + name + ".v AS SELECT a FROM " + name + ".t")
	h.exec("CREATE SEQUENCE " + name + ".s")
	if err := ingestInt64(h, name, "arrow", adbc.OptionValueIngestModeCreate); err != nil {
		t.Fatalf("Arrow create into %s: %v", name, err)
	}
	h.expectRows("SELECT SUM(a) FROM "+name+".v", "3")
	h.expectRows("SELECT SUM(a) FROM "+name+".c", "30")
	h.expectRows("SELECT SUM(a) FROM "+name+".arrow", "3")
	h.expectRows("SELECT nextval('"+name+".s')", "1")
	h.expectRows("SELECT table_name FROM information_schema.tables WHERE table_schema = '"+name+"' ORDER BY 1", "arrow", "c", "t", "v")

	h.expectError("DROP SCHEMA "+name, "not empty")
	h.exec("DROP SCHEMA " + name + " CASCADE")
	h.expectRows("SELECT schema_name FROM information_schema.schemata WHERE schema_name = '" + name + "'")
	expectReservedSchemaName(t, h.execErr("CREATE TABLE "+name+".t (a INTEGER)"), "CREATE TABLE after DROP SCHEMA", name)
}

// An unmanaged Arrow create registers its table, which would add its schema:
// it is refused before it consumes input or writes a source HASH.
func TestUnmanagedArrowCreateRefusesPgSchema(t *testing.T) {
	h, raw, _ := newSnapshotHarness(t)
	const name = "pg_it_unmanaged"
	st, input := unmanagedArrowInput(t, h, name, adbc.OptionValueIngestModeCreate, []string{"new:one"}, []int64{1})
	setUnmanagedSource(t, h, st, "new:", "new_idx", nil)
	_, err := st.ExecuteUpdate(h.ctx)
	expectReservedSchemaName(t, err, "unmanaged Arrow create into "+name, name)
	if input.calls.Load() != 0 {
		t.Error("the refused create consumed input")
	}
	if raw.Exists(h.ctx, "new:one").Val() != 0 {
		t.Error("the refused create wrote a source HASH")
	}
	h.expectRows("SELECT schema_name FROM information_schema.schemata WHERE schema_name = '" + name + "'")
}

// Live schema names already excluded the pg_ prefix; they now report
// PostgreSQL's reserved-name refusal, including as an ALTER SCHEMA target.
func TestLiveSchemaNamesRefusePgPrefix(t *testing.T) {
	h, _ := liveSchemaHarness(t)
	expectReservedSchemaName(t, h.execErr("CREATE SCHEMA pg_it_live"), "live CREATE SCHEMA", "pg_it_live")
	expectReservedSchemaName(t, h.execErr("CREATE SCHEMA IF NOT EXISTS pg_it_live"), "live CREATE SCHEMA IF NOT EXISTS", "pg_it_live")
	h.exec("CREATE SCHEMA it_live_src")
	expectReservedSchemaName(t, h.execErr("ALTER SCHEMA it_live_src RENAME TO pg_it_live"), "live ALTER SCHEMA … RENAME TO", "pg_it_live")
	h.expectRows("SELECT schema_name FROM information_schema.schemata WHERE schema_name IN ('it_live_src', 'pg_it_live') ORDER BY 1", "it_live_src")
}
