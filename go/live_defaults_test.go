// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestLiveDatabaseDefaults(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name            string
		opts            map[string]string
		schema          string
		live, ownership bool
	}{
		{"default", nil, liveSchema, true, true},
		{"managed OLAP", map[string]string{OptionStringSchemaOwnership: "managed"}, managedSchema, true, false},
		{"live disabled", map[string]string{OptionStringLiveTables: "false"}, managedSchema, false, false},
		{"retained reader", map[string]string{OptionStringPartitionReaderOnly: "true"}, managedSchema, false, false},
		{"unmanaged", map[string]string{OptionStringForeignIndexesMode: "unmanaged"}, unmanagedSchema, true, true},
		{"unmanaged with managed ownership", map[string]string{OptionStringForeignIndexesMode: "unmanaged", OptionStringSchemaOwnership: "managed"}, unmanagedSchema, true, false},
		{"explicit unmanaged schema", map[string]string{OptionStringForeignIndexesMode: "unmanaged", OptionStringDefaultSchema: "custom"}, "custom", true, true},
		{"explicit schema", map[string]string{OptionStringDefaultSchema: "custom"}, "custom", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(ctx, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if db.schema != tc.schema || db.liveTables != tc.live || db.schemaOwnershipLive != tc.ownership {
				t.Fatalf("schema=%q live=%v ownership=%v; want %q %v %v", db.schema, db.liveTables, db.schemaOwnershipLive, tc.schema, tc.live, tc.ownership)
			}
		})
	}
}

// Exercise the public constructor with no ownership/schema options; the shared
// snapshot fixture only provides an isolated, emptied Software database.
func TestLiveDefaultSQLAndArrow(t *testing.T) {
	_, raw, _ := newSnapshotHarness(t)
	ctx := context.Background()
	db, err := NewDriver(memory.DefaultAllocator).NewDatabaseWithContext(ctx, testUsageOptions(unmanagedArrowDatabaseOptions()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	conn, err := db.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	h := &sqlHarness{t: t, ctx: ctx, conn: conn}
	h.exec("CREATE TABLE default_live (n BIGINT) WITH (prefix = 'default-live:')")
	h.exec("INSERT INTO default_live (__key,n) VALUES ('default-live:one',1)")
	if err := raw.HSet(ctx, "default-live:one", "n", "2").Err(); err != nil {
		t.Fatal(err)
	}
	h.expectRows("SELECT n FROM default_live", "2")
	b := array.NewInt64Builder(memory.DefaultAllocator)
	b.Append(3)
	values := b.NewArray()
	defer values.Release()
	b.Release()
	rec := array.NewRecordBatch(arrow.NewSchema([]arrow.Field{{Name: "n", Type: arrow.PrimitiveTypes.Int64, Nullable: true}}, nil), []arrow.Array{values}, 1)
	defer rec.Release()
	st, err := conn.NewStatement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(ctx)
	for k, v := range map[string]string{adbc.OptionKeyIngestTargetTable: "default_live", adbc.OptionKeyIngestMode: adbc.OptionValueIngestModeAppend} {
		if err := st.SetOption(ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Bind(ctx, rec); err != nil {
		t.Fatal(err)
	}
	if n, err := st.ExecuteUpdate(ctx); err != nil || n != 1 {
		t.Fatalf("append %d: %v", n, err)
	}
	h.expectRows("SELECT n FROM default_live ORDER BY n", "2", "3")
	h.exec("CREATE SCHEMA default_live_schema")
	h.exec("CREATE TABLE default_live_schema.t (n BIGINT)")
	h.exec("INSERT INTO default_live_schema.t (n) VALUES (4)")
	h.expectRows("SELECT n FROM default_live_schema.t", "4")
	h.exec("DROP TABLE default_live")
	if raw.HGet(ctx, "default-live:one", "n").Val() != "2" {
		t.Fatal("DROP removed application HASH")
	}
}

func TestLiveDefaultsWithDeferredOptions(t *testing.T) {
	ctx := context.Background()
	for _, order := range [][][2]string{
		{{OptionStringLiveTables, "false"}, {OptionStringSchemaOwnership, "managed"}},
		{{OptionStringSchemaOwnership, "managed"}, {OptionStringLiveTables, "false"}},
		{{OptionStringDefaultSchema, "custom"}, {OptionStringLiveTables, "false"}},
		{{OptionStringLiveTables, "false"}, {OptionStringDefaultSchema, "custom"}},
		{{OptionStringPartitionReaderOnly, "true"}},
	} {
		db, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		wantSchema := managedSchema
		for _, opt := range order {
			if err := db.SetOption(ctx, opt[0], opt[1]); err != nil {
				t.Fatal(err)
			}
			if opt[0] == OptionStringDefaultSchema {
				wantSchema = opt[1]
			}
		}
		if db.liveTables || db.schemaOwnershipLive || db.schema != wantSchema {
			t.Fatalf("order %v: live=%v ownership=%v schema=%q", order, db.liveTables, db.schemaOwnershipLive, db.schema)
		}
	}
}

// HASH import/check APIs retain their managed-catalog contract even when the
// ordinary ADBC default is live. Use URI-only options, as the CLI and ACL clients
// do, so managed fixture options cannot mask a regression here.
func TestHashToolDefaultsRemainManaged(t *testing.T) {
	h, raw, _ := newSnapshotHarness(t)
	ctx := h.ctx
	opts := unmanagedArrowDatabaseOptions()
	before := len(opts)
	const prefix = "live-default-tools:"
	if err := raw.HSet(ctx, prefix+"one", "n", "42").Err(); err != nil {
		t.Fatal(err)
	}
	report, err := InspectHashes(ctx, opts, HashInspectOptions{Prefix: prefix, Table: "default_tool_adopt"})
	if err != nil {
		t.Fatal(err)
	}
	if report.Schema != managedSchema {
		t.Fatalf("inspection default schema %q", report.Schema)
	}
	adopted, err := AdoptHashes(ctx, opts, HashAdoptOptions{Prefix: prefix, Table: "default_tool_adopt", Apply: true})
	if err != nil || !adopted.Applied || adopted.Table != "redis_managed.default_tool_adopt" {
		t.Fatalf("adopt %+v: %v", adopted, err)
	}
	copied, err := CopyHashes(ctx, opts, HashCopyOptions{Prefix: prefix, Table: "default_tool_copy"})
	if err != nil || copied.Table != "redis_managed.default_tool_copy" {
		t.Fatalf("copy %+v: %v", copied, err)
	}
	h.expectRows("SELECT n FROM redis_managed.default_tool_adopt", "42")
	h.expectRows("SELECT n FROM redis_managed.default_tool_copy", "42")
	if err := raw.Do(ctx, "FT.CREATE", "default-tools-idx", "ON", "HASH", "PREFIX", "1", prefix, "SCHEMA", "n", "NUMERIC").Err(); err != nil {
		t.Fatal(err)
	}
	unmanaged, err := AdoptHashes(ctx, opts, HashAdoptOptions{Mode: "unmanaged", Prefix: prefix, Index: "default-tools-idx", Table: "default_tool_unmanaged", Apply: true})
	if err != nil || !unmanaged.Applied || unmanaged.Table != "redis_unmanaged.default_tool_unmanaged" {
		t.Fatalf("unmanaged adopt %+v: %v", unmanaged, err)
	}
	h.expectRows("SELECT n FROM redis_unmanaged.default_tool_unmanaged", "42")
	for _, mode := range []string{"managed", "unmanaged"} {
		defaults := unmanagedArrowDatabaseOptions()
		defaults[OptionStringSchemaOwnership] = "managed"
		defaults[OptionStringLiveTables] = "false"
		defaults[OptionStringForeignIndexesMode] = mode
		db, err := NewDriver(memory.DefaultAllocator).NewDatabaseWithContext(ctx, testUsageOptions(defaults))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close(ctx)
		conn, err := db.Open(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(ctx)
		modeHarness := &sqlHarness{t: t, ctx: ctx, conn: conn}
		modeHarness.expectRows("SELECT current_schema()", "redis_"+mode)
		if mode == "managed" {
			modeHarness.exec("CREATE TABLE default_sql (n BIGINT)")
			modeHarness.exec("INSERT INTO default_sql VALUES (7)")
			modeHarness.expectRows("SELECT n FROM redis_managed.default_sql", "7")
		} else {
			modeHarness.expectRows("SELECT n FROM default_tool_unmanaged", "42")
		}
		modeHarness.exec("SET search_path TO public")
		modeHarness.exec("RESET search_path")
		modeHarness.expectRows("SELECT current_schema()", "redis_"+mode)
	}

	h.expectRows("SELECT schema_name FROM information_schema.schemata WHERE schema_name IN ('redis_managed', 'redis_unmanaged') ORDER BY schema_name", "redis_managed", "redis_unmanaged")

	if raw.HGet(ctx, prefix+"one", "n").Val() != "42" {
		t.Fatal("managed tools modified source HASH")
	}
	if len(opts) != before {
		t.Fatal("managed tools mutated caller options")
	}
	if _, ok := opts[OptionStringDefaultSchema]; ok {
		t.Fatal("managed tools wrote default schema into caller options")
	}
}

func TestModeSchemaDeferredOptions(t *testing.T) {
	ctx := context.Background()
	for _, explicit := range []bool{false, true} {
		db, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		if explicit {
			if err := db.SetOption(ctx, OptionStringDefaultSchema, "custom"); err != nil {
				t.Fatal(err)
			}
		}
		for _, step := range []struct{ key, value, want string }{
			{OptionStringSchemaOwnership, "managed", managedSchema},
			{OptionStringForeignIndexesMode, "unmanaged", unmanagedSchema},
			{OptionStringLiveTables, "false", unmanagedSchema},
			{OptionStringForeignIndexesMode, "managed", managedSchema},
			{OptionStringLiveTables, "true", managedSchema},
			{OptionStringSchemaOwnership, "live", liveSchema},
		} {
			if err := db.SetOption(ctx, step.key, step.value); err != nil {
				t.Fatal(err)
			}
			want := step.want
			if explicit {
				want = "custom"
			}
			if db.schema != want || db.newSession().currentSchema() != want {
				t.Fatalf("%s=%s: schema %q, want %q", step.key, step.value, db.schema, want)
			}
		}
	}
}
