// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"slices"
	"strings"
	"testing"

	"github.com/adbc-drivers/driverbase-go/driverbase"
	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func acquireSharedReadView(t *testing.T, h *sqlHarness) {
	t.Helper()
	setter := h.conn.(adbc.GetSetOptionsWithContext)
	if err := setter.SetOption(h.ctx, OptionIntReadSnapshotRetention, "120000"); err != nil {
		t.Fatal(err)
	}
	if err := setter.SetOption(h.ctx, OptionStringReadSnapshotAction, "acquire"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := setter.SetOption(h.ctx, OptionStringReadSnapshotAction, "release"); err != nil {
			t.Error(err)
		}
	})
}

func hasObject(objects []string, prefix string) bool {
	return slices.ContainsFunc(objects, func(o string) bool { return strings.HasPrefix(o, prefix) })
}

// #813: enabling live tables must not stop discovery of the bound managed
// generation. Live registrations are application state outside that
// generation: discovery lists no live table, and describing or reading one is
// still refused.
func TestSharedSnapshotDiscoveryWithLiveTables(t *testing.T) {
	h, _ := liveSchemaHarness(t)
	setConnOption(t, h, OptionStringSchemaOwnership, "managed")
	h.exec("CREATE SCHEMA sales")
	h.exec("CREATE TABLE sales.orders (id BIGINT)")
	setConnOption(t, h, OptionStringSchemaOwnership, "live")
	h.exec("CREATE SCHEMA app")
	h.exec("CREATE TABLE app.users (name TEXT)")
	h.exec("INSERT INTO app.users (name) VALUES ('Ada')")
	h.exec("CREATE TABLE public.m (id BIGINT, label TEXT)")
	h.exec("INSERT INTO public.m VALUES (1, 'one')")
	h.exec("CREATE TABLE redis_live.l (id BIGINT, label TEXT) WITH (prefix = 'app:l:')")
	h.exec("INSERT INTO redis_live.l (id, label) VALUES (1, 'one')")
	// A foreign key makes depth-all discovery look up constraint targets in
	// every schema, live schemas included.
	h.exec("CREATE TABLE public.parent (id BIGINT, PRIMARY KEY (id))")
	h.exec("CREATE TABLE public.child (p BIGINT, CONSTRAINT child_fk FOREIGN KEY (p) REFERENCES public.parent (id))")
	liveTablesSQL := "SELECT table_schema, table_name FROM information_schema.tables WHERE table_schema IN ('redis_live', 'app') ORDER BY 1, 2"
	h.expectRows(liveTablesSQL, "app|users", "redis_live|l")
	// Unbound discovery lists live tables.
	unbound := h.objects(adbc.ObjectDepthTables, nil, nil)
	for _, want := range []string{"redis.public.m TABLE", "redis.sales.orders TABLE", "redis.redis_live.l TABLE", "redis.app.users TABLE"} {
		if !hasObject(unbound, want) {
			t.Fatalf("unbound discovery omitted %q: %v", want, unbound)
		}
	}
	managed, err := h.conn.GetTableSchema(h.ctx, nil, nil, "m")
	if err != nil {
		t.Fatal(err)
	}

	acquireSharedReadView(t, h)
	public, live, named := "public", liveSchema, "app"
	for _, depth := range []adbc.ObjectDepth{adbc.ObjectDepthTables, adbc.ObjectDepthAll} {
		for _, schema := range []*string{nil, &public, &live, &named} {
			got := h.objects(depth, schema, nil)
			if schema == nil || *schema == public {
				if !hasObject(got, "redis.public.m TABLE") {
					t.Fatalf("depth %d schema %v omitted the managed table: %v", depth, schema, got)
				}
			}
			if schema == nil && !hasObject(got, "redis.sales.orders TABLE") {
				t.Fatalf("depth %d omitted the named managed schema's table: %v", depth, got)
			}
			if hasObject(got, "redis.redis_live.") || hasObject(got, "redis.app.") {
				t.Fatalf("depth %d schema %v listed live tables: %v", depth, schema, got)
			}
		}
	}
	if got := h.objects(adbc.ObjectDepthAll, &public, nil); !slices.Contains(got, "redis.public.m TABLE id label") || !hasObject(got, "redis.public.child TABLE p") {
		t.Fatalf("managed columns: %v", got)
	}
	// Live schemas are still listed, without tables.
	if got := h.objects(adbc.ObjectDepthDBSchemas, nil, nil); !slices.Contains(got, "redis.redis_live") || !slices.Contains(got, "redis.app") || !slices.Contains(got, "redis.sales") {
		t.Fatalf("bound schemas: %v", got)
	}
	h.expectRows(liveTablesSQL)
	h.expectRows("SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_name IN ('m', 'child') ORDER BY 1", "child", "m")
	if got, err := h.conn.GetTableSchema(h.ctx, nil, nil, "m"); err != nil || !got.Equal(managed) {
		t.Fatalf("managed schema %v, %v", got, err)
	}
	for _, schema := range []string{liveSchema, "app"} {
		table := map[string]string{liveSchema: "l", "app": "users"}[schema]
		if _, err := h.conn.GetTableSchema(h.ctx, nil, &schema, table); err == nil || !strings.Contains(err.Error(), "live tables do not participate in shared read snapshots") {
			t.Fatalf("shared view described live table %s.%s: %v", schema, table, err)
		}
		h.expectError("SELECT * FROM "+schema+"."+table, "shared read snapshots")
	}
	h.expectRows("SELECT id, label FROM public.m", "1|one")
}

// #814: an unmanaged registration's schema is catalog metadata in the bound
// generation, so discovery describes it from that generation. Its application
// rows are outside the view, and reading them is still refused.
func TestSharedSnapshotDescribesUnmanagedTables(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		t.Run(map[bool]string{false: "registration", true: "foreign"}[foreign], func(t *testing.T) {
			h, _, schema := unmanagedIngestFixture(t, foreign)
			table := map[bool]string{false: "live", true: "app_idx"}[foreign]
			h.exec("CREATE TABLE public.m (id BIGINT, label TEXT)")
			h.exec("INSERT INTO public.m VALUES (1, 'one')")
			wantSchema, err := h.conn.GetTableSchema(h.ctx, nil, &schema, table)
			if err != nil {
				t.Fatal(err)
			}
			wantObjects := h.objects(adbc.ObjectDepthAll, nil, nil)
			entry := "redis." + schema + "." + table + " TABLE"
			if !hasObject(wantObjects, entry) {
				t.Fatalf("unbound discovery omitted %q: %v", entry, wantObjects)
			}
			columnsSQL := "SELECT column_name FROM information_schema.columns WHERE table_schema = '" + schema + "' AND table_name = '" + table + "' ORDER BY ordinal_position"
			wantColumns, _ := h.query(columnsSQL)
			if len(wantColumns) == 0 {
				t.Fatal("unbound information_schema.columns listed no columns")
			}
			// Statistics omit unmanaged registrations.
			wantStats := statisticTables(t, h, schema)
			if slices.Contains(wantStats, table) || schema == "public" && !slices.Contains(wantStats, "m") {
				t.Fatalf("unbound statistics tables %v", wantStats)
			}

			acquireSharedReadView(t, h)
			if got, _ := h.query(columnsSQL); !slices.Equal(got, wantColumns) {
				t.Fatalf("bound information_schema.columns %v, want %v", got, wantColumns)
			}
			if got := statisticTables(t, h, schema); !slices.Equal(got, wantStats) {
				t.Fatalf("bound statistics tables %v, want %v", got, wantStats)
			}
			for _, depth := range []adbc.ObjectDepth{adbc.ObjectDepthTables, adbc.ObjectDepthAll} {
				if got := h.objects(depth, &schema, nil); !hasObject(got, entry) {
					t.Fatalf("depth %d omitted %q: %v", depth, entry, got)
				}
			}
			if got := h.objects(adbc.ObjectDepthAll, nil, nil); !slices.Equal(got, wantObjects) {
				t.Fatalf("bound discovery %v, want %v", got, wantObjects)
			}
			got, err := h.conn.GetTableSchema(h.ctx, nil, &schema, table)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Equal(wantSchema) {
				t.Fatalf("bound schema %v, want %v", got, wantSchema)
			}
			h.expectError("SELECT n FROM "+schema+"."+table, "not supported for unmanaged tables")
			st, err := h.conn.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close(h.ctx)
			if err := st.SetSqlQuery(h.ctx, "SELECT n FROM "+schema+"."+table); err != nil {
				t.Fatal(err)
			}
			if _, err := st.(adbc.StatementExecuteSchemaWithContext).ExecuteSchema(h.ctx); err == nil || !strings.Contains(err.Error(), "not supported for unmanaged tables") {
				t.Fatalf("ExecuteSchema planned unmanaged rows in the shared view: %v", err)
			}
			h.expectRows("SELECT id, label FROM public.m", "1|one")
			if foreign {
				return
			}
			// The description comes from the bound generation: another connection
			// drops the registration, and only an unbound lookup sees that.
			peer := openSnapshotPeer(t, h)
			peer.exec("DROP TABLE public." + table)
			if got, err := h.conn.GetTableSchema(h.ctx, nil, &schema, table); err != nil || !got.Equal(wantSchema) {
				t.Fatalf("bound schema after a concurrent DROP: %v, %v", got, err)
			}
			if got := h.objects(adbc.ObjectDepthAll, &schema, nil); !hasObject(got, entry) {
				t.Fatalf("bound discovery after a concurrent DROP omitted %q: %v", entry, got)
			}
			if err := h.conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringReadSnapshotAction, "release"); err != nil {
				t.Fatal(err)
			}
			if _, err := h.conn.GetTableSchema(h.ctx, nil, &schema, table); !isStatus(err, adbc.StatusNotFound) {
				t.Fatalf("unbound lookup of the dropped registration: %v", err)
			}
		})
	}
}

func statisticTables(t *testing.T, h *sqlHarness, schema string) []string {
	t.Helper()
	r, err := h.conn.(adbc.ConnectionGetStatistics).GetStatistics(h.ctx, nil, &schema, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Release()
	var out []string
	for r.Next() {
		schemas := r.RecordBatch().Column(1).(*array.List).ListValues().(*array.Struct)
		values := schemas.Field(1).(*array.List).ListValues().(*array.Struct)
		names := values.Field(0).(*array.String)
		for i := 0; i < values.Len(); i++ {
			if !slices.Contains(out, names.Value(i)) {
				out = append(out, names.Value(i))
			}
		}
	}
	if r.Err() != nil {
		t.Fatal(r.Err())
	}
	slices.Sort(out)
	return out
}

func openSnapshotPeer(t *testing.T, h *sqlHarness) *sqlHarness {
	t.Helper()
	impl, err := newDriverImpl(memory.DefaultAllocator).newDatabaseImpl(h.ctx, managedTestDatabaseOptions(testUsageOptions(unmanagedArrowDatabaseOptions())))
	if err != nil {
		t.Fatal(err)
	}
	db := driverbase.NewDatabase(impl)
	conn, err := db.Open(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(h.ctx); _ = db.Close(h.ctx) })
	return &sqlHarness{t: t, ctx: h.ctx, conn: conn}
}
