// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestDriverIndexNameSkipsFlexProbes(t *testing.T) {
	probe := flexProbeName()
	for name, want := range map[string]bool{
		probe:                   true,
		strings.ToUpper(probe):  false, // not the driver's own spelling
		flexProbePrefix + "app": false, // an application may use the prefix
		flexProbePrefix:         false,
		flexProbePrefix + uuid.NewString() + ":x": false,
		liveIndexPrefix + "orders":                true,
		"app_idx":                                 false,
		"adbc:app":                                false,
	} {
		if got := driverIndexName(name); got != want {
			t.Errorf("driverIndexName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestParseForeignDiscovery(t *testing.T) {
	for value, want := range map[string]string{"": "open", "open": "open", "reference": "reference", "existing": "existing"} {
		if got, err := parseForeignDiscovery(value); err != nil || got != want {
			t.Errorf("parseForeignDiscovery(%q) = %q, %v; want %q", value, got, err, want)
		}
	}
	for _, value := range []string{"lazy", "Open", "none", "true"} {
		if _, err := parseForeignDiscovery(value); err == nil || !strings.Contains(err.Error(), OptionStringForeignIndexesDiscovery) {
			t.Errorf("parseForeignDiscovery(%q) error = %v", value, err)
		}
	}
}

func TestForeignReferencesNamedByStatements(t *testing.T) {
	for _, tc := range []struct {
		schema, sql string
		want        string
	}{
		{"public", `SELECT * FROM redis_foreign."idx:a" JOIN redis_foreign.c ON true`, "c idx:a"},
		{"public", `SELECT (SELECT count(*) FROM redis_foreign.s), x FROM t WHERE EXISTS (SELECT 1 FROM redis_foreign.e)`, "e s"},
		{"public", `SELECT x FROM t WHERE x IN (SELECT n FROM redis_foreign.i) UNION ALL SELECT n FROM redis_foreign.u`, "i u"},
		{"public", `INSERT INTO redis_foreign.i (n) SELECT n FROM redis_foreign.j`, "i j"},
		{"public", `WITH w AS (SELECT * FROM redis_foreign.k) SELECT * FROM w`, "k"},
		{"public", `UPDATE redis_foreign.u SET n = 1 FROM redis_foreign.v WHERE true`, "u v"},
		{"public", `DELETE FROM redis_foreign.d WHERE __key = 'x'`, "d"},
		{"public", `CREATE VIEW v AS SELECT * FROM redis_foreign.q`, "q"},
		{"public", `SELECT * FROM redis.redis_foreign.r`, "r"},
		{"public", `SELECT * FROM redis_foreign.a; SELECT * FROM redis_foreign.a`, "a"},
		{"public", `DROP TABLE redis_foreign.d; DROP TABLE IF EXISTS redis_foreign.e; SELECT 1`, ""},
		{"public", `SELECT * FROM t, public.redis_foreign`, ""},
		// Unqualified names resolve in the current schema, except WITH queries.
		{foreignSchema, `WITH q AS (SELECT 1) SELECT * FROM q, r`, "r"},
		{foreignSchema, `SELECT * FROM public.t`, ""},
	} {
		parsed, err := ParseScript(tc.sql)
		if err != nil {
			t.Fatalf("%s: %v", tc.sql, err)
		}
		e := &executor{store: &store{foreignIndexes: true}, schema: tc.schema}
		if got := strings.Join(e.foreignReferences(parsed), " "); got != tc.want {
			t.Errorf("%s (schema %s): references %q, want %q", tc.sql, tc.schema, got, tc.want)
		}
		e.store.foreignIndexes = false
		if got := e.foreignReferences(parsed); got != nil {
			t.Errorf("%s: references %q with foreign_indexes off", tc.sql, got)
		}
	}
}

func TestForeignReferencesIgnoreExecutionCaches(t *testing.T) {
	parsed, err := ParseScript(`SELECT (SELECT n FROM redis_foreign.a) FROM redis_foreign.b`)
	if err != nil {
		t.Fatal(err)
	}
	// A planned subquery caches its plan in unexported fields; planning
	// state must not change what the statement names.
	sub := parsed[0].Stmt.(*SelectStmt).Items[0].Expr.(*Subquery)
	sub.plan = &selectPlan{}
	e := &executor{store: &store{foreignIndexes: true}, schema: "public"}
	if got := strings.Join(e.foreignReferences(parsed), " "); got != "a b" {
		t.Fatalf("references %q, want %q", got, "a b")
	}
}
