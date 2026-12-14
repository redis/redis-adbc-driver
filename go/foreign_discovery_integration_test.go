// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

// With foreign_indexes_discovery=reference, a connection registers (or, in
// managed mode, imports) only the redis_foreign tables that its statements,
// GetTableSchema calls or ingestions name (#811).
func TestForeignDiscoveryReference(t *testing.T) {
	for _, mode := range []string{"unmanaged", "managed"} {
		t.Run(mode, func(t *testing.T) {
			h, raw, _ := newSnapshotHarness(t)
			if mode == "managed" && h.isFlex() {
				t.Skip("Flex mode refuses managed foreign copies")
			}
			for i, name := range []string{"a_idx", "b_idx", "c_idx", "d_idx", "e_idx", "f_idx", "g_idx", "h_idx"} {
				createAppIndex(t, raw, name, i+1)
			}
			options := map[string]string{OptionStringForeignIndexesMode: mode, OptionStringForeignIndexes: "true"}
			listing := map[string]string{OptionStringForeignIndexesDiscovery: "existing"}
			reference := map[string]string{OptionStringForeignIndexesDiscovery: "reference"}
			for key, value := range options {
				listing[key], reference[key] = value, value
			}
			l, err := openForeignHarness(t, openForeignDB(t, listing))
			if err != nil {
				t.Fatal(err)
			}
			r, err := openForeignHarness(t, openForeignDB(t, reference))
			if err != nil {
				t.Fatal(err)
			}
			if got, err := r.conn.(adbc.GetSetOptionsWithContext).GetOption(r.ctx, OptionStringForeignIndexesDiscovery); err != nil || got != "reference" {
				t.Fatalf("discovery option %q, %v", got, err)
			}
			if got := foreignTables(l); got != "" {
				t.Fatalf("opening registered %q", got)
			}

			r.expectRows("SELECT n FROM redis_foreign.a_idx", "1")
			if got := foreignTables(l); got != "a_idx" {
				t.Fatalf("after one SELECT: %q", got)
			}
			// A subquery in an expression names its table too.
			r.expectRows("SELECT (SELECT n FROM redis_foreign.b_idx)", "2")
			// So do GetTableSchema and ExecuteSchema.
			schema := foreignSchema
			s, err := r.conn.GetTableSchema(r.ctx, nil, &schema, "c_idx")
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := s.FieldsByName("n"); !ok {
				t.Fatalf("c_idx schema %v has no n", s)
			}
			stmt, err := r.conn.NewStatement(r.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if err := stmt.SetSqlQuery(r.ctx, "SELECT n FROM redis_foreign.d_idx"); err != nil {
				t.Fatal(err)
			}
			if s, err := stmt.(adbc.StatementExecuteSchema).ExecuteSchema(r.ctx); err != nil || s.NumFields() != 1 {
				t.Fatalf("ExecuteSchema: %v, %v", s, err)
			}
			_ = stmt.Close(r.ctx)
			// DROP of a table with no registration registers nothing.
			r.exec("DROP TABLE IF EXISTS redis_foreign.e_idx")
			// A name that is not an index registers nothing either.
			r.expectError("SELECT n FROM redis_foreign.missing_idx", "does not exist")
			// Unqualified names resolve in the current schema; WITH queries
			// are not tables.
			if err := r.setConnOption(adbc.OptionKeyCurrentDbSchema, foreignSchema); err != nil {
				t.Fatal(err)
			}
			r.expectRows("SELECT n FROM f_idx", "6")
			r.expectRows("WITH g_idx AS (SELECT 70 AS n) SELECT n FROM g_idx", "70")
			if err := r.setConnOption(adbc.OptionKeyCurrentDbSchema, "public"); err != nil {
				t.Fatal(err)
			}
			if got, want := foreignTables(l), "a_idx b_idx c_idx d_idx f_idx"; got != want {
				t.Fatalf("registered %q, want %q", got, want)
			}
			// A registered table is read without registering it again.
			root := raw.HGet(r.ctx, snapshotCatalogKey, "root").Val()
			r.expectRows("SELECT n FROM redis_foreign.a_idx", "1")
			if got := raw.HGet(r.ctx, snapshotCatalogKey, "root").Val(); got != root {
				t.Fatal("reading a registered table published a catalog generation")
			}
			// The default discovery still handles every new index at open.
			o, err := openForeignHarness(t, openForeignDB(t, options))
			if err != nil {
				t.Fatal(err)
			}
			if got, want := foreignTables(o), "a_idx b_idx c_idx d_idx e_idx f_idx g_idx h_idx"; got != want {
				t.Fatalf("open discovery registered %q, want %q", got, want)
			}
		})
	}
}

// A reference-discovery statement that names a registration in the other
// ownership mode fails, and registers nothing else in its place (#811).
func TestForeignDiscoveryReferenceOtherMode(t *testing.T) {
	h, raw, _ := newSnapshotHarness(t)
	createAppIndex(t, raw, "own_idx", 1)
	createAppIndex(t, raw, "other_idx", 2)
	// Register other_idx unmanaged, then read in managed mode (or, on Flex,
	// where managed copies are refused, the reverse is not possible).
	if h.isFlex() {
		t.Skip("Flex mode refuses managed foreign copies")
	}
	u, err := openForeignHarness(t, openForeignDB(t, map[string]string{OptionStringForeignIndexesMode: "unmanaged", OptionStringForeignIndexes: "true", OptionStringForeignIndexesDiscovery: "reference"}))
	if err != nil {
		t.Fatal(err)
	}
	u.expectRows("SELECT n FROM redis_foreign.other_idx", "2")
	m, err := openForeignHarness(t, openForeignDB(t, map[string]string{OptionStringForeignIndexes: "true", OptionStringForeignIndexesDiscovery: "reference"}))
	if err != nil {
		t.Fatal(err)
	}
	m.expectRows("SELECT n FROM redis_foreign.own_idx", "1")
	m.expectError("SELECT n FROM redis_foreign.other_idx", "ownership mode differs")
	m.expectError("SELECT o.n FROM redis_foreign.own_idx o JOIN redis_foreign.other_idx x USING (n)", "ownership mode differs")
	if got, want := foreignTables(m), "other_idx own_idx"; got != want {
		t.Fatalf("registered %q, want %q", got, want)
	}
}

// With foreign_indexes_discovery=existing, a connection reads existing
// registrations and never registers, imports or publishes anything (#811).
func TestForeignDiscoveryExisting(t *testing.T) {
	h, raw, _ := newSnapshotHarness(t)
	createAppIndex(t, raw, "old_idx", 1)
	if err := h.setConnOption(OptionStringForeignIndexesMode, "unmanaged"); err != nil {
		t.Fatal(err)
	}
	if err := h.setConnOption(OptionStringForeignIndexes, "true"); err != nil {
		t.Fatal(err)
	}
	createAppIndex(t, raw, "new_idx", 2)
	root := raw.HGet(h.ctx, snapshotCatalogKey, "root").Val()
	e, err := openForeignHarness(t, openForeignDB(t, map[string]string{OptionStringForeignIndexesMode: "unmanaged", OptionStringForeignIndexes: "true", OptionStringForeignIndexesDiscovery: "existing"}))
	if err != nil {
		t.Fatal(err)
	}
	e.expectRows("SELECT n FROM redis_foreign.old_idx", "1")
	e.expectError("SELECT n FROM redis_foreign.new_idx", "does not exist")
	schema := foreignSchema
	if _, err := e.conn.GetTableSchema(e.ctx, nil, &schema, "new_idx"); err == nil {
		t.Fatal("GetTableSchema found an unregistered index")
	}
	// Enabling foreign indexes on the connection again discovers nothing.
	if err := e.setConnOption(OptionStringForeignIndexes, "true"); err != nil {
		t.Fatal(err)
	}
	if got := foreignTables(e); got != "old_idx" {
		t.Fatalf("redis_foreign tables %q, want only old_idx", got)
	}
	if got := raw.HGet(h.ctx, snapshotCatalogKey, "root").Val(); got != root {
		t.Fatal("existing discovery published a catalog generation")
	}
	// Explicit refresh still registers, as requested.
	if err := e.setConnOption(OptionStringForeignIndexesRefresh, "true"); err != nil {
		t.Fatal(err)
	}
	e.expectRows("SELECT n FROM redis_foreign.new_idx", "2")
}

// The connection option switches discovery for later enabling, and rejects
// unknown values.
func TestForeignDiscoveryConnectionOption(t *testing.T) {
	h, raw, _ := newSnapshotHarness(t)
	createAppIndex(t, raw, "a_idx", 1)
	createAppIndex(t, raw, "b_idx", 2)
	if err := h.setConnOption(OptionStringForeignIndexesDiscovery, "lazy"); err == nil || !strings.Contains(err.Error(), "open, reference or existing") {
		t.Fatalf("invalid value: %v", err)
	}
	for _, option := range [][2]string{{OptionStringForeignIndexesMode, "unmanaged"}, {OptionStringForeignIndexesDiscovery, "reference"}, {OptionStringForeignIndexes, "true"}} {
		if err := h.setConnOption(option[0], option[1]); err != nil {
			t.Fatal(err)
		}
	}
	if got := foreignTables(h); got != "" {
		t.Fatalf("enabling with reference discovery registered %q", got)
	}
	h.expectRows("SELECT n FROM redis_foreign.b_idx", "2")
	if got := foreignTables(h); got != "b_idx" {
		t.Fatalf("registered %q, want b_idx", got)
	}
	if err := h.setConnOption(OptionStringForeignIndexesDiscovery, "open"); err != nil {
		t.Fatal(err)
	}
	if err := h.setConnOption(OptionStringForeignIndexes, "true"); err != nil {
		t.Fatal(err)
	}
	if got := foreignTables(h); got != "a_idx b_idx" {
		t.Fatalf("open discovery registered %q, want a_idx b_idx", got)
	}
}
