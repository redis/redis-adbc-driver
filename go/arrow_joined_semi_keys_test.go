// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"maps"
	"os"
	"testing"
)

func TestJoinedExistsDemandBooleanSets(t *testing.T) {
	left := joinedExistsDemand{"c.key", map[int64]struct{}{1: {}, 2: {}}}
	right := joinedExistsDemand{"c.key", map[int64]struct{}{2: {}, 3: {}}}
	other := joinedExistsDemand{"d.key", map[int64]struct{}{5: {}}}
	for _, tc := range []struct {
		op    string
		right joinedExistsDemand
		want  joinedExistsDemand
	}{
		{"AND", right, joinedExistsDemand{"c.key", map[int64]struct{}{2: {}}}},
		{"OR", right, joinedExistsDemand{"c.key", map[int64]struct{}{1: {}, 2: {}, 3: {}}}},
		{"AND", other, other},
		{"OR", other, joinedExistsDemand{}},
		{"AND", joinedExistsDemand{}, left},
		{"OR", joinedExistsDemand{}, joinedExistsDemand{}},
	} {
		got := combineJoinedExistsDemands(tc.op, left, tc.right)
		if got.column != tc.want.column || !maps.Equal(got.keys, tc.want.keys) {
			t.Fatalf("%s %v: demand = %v, want %v", tc.op, tc.right, got, tc.want)
		}
	}
}

func TestProjectedJoinedExistsKeys(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with the Arrow segment module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_joined_exists_facts:k,d;public.it_joined_exists_dates:d,yr")
	for _, table := range []string{"it_joined_exists_customers", "it_joined_exists_facts", "it_joined_exists_dates"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_joined_exists_customers AS
		SELECT * FROM (VALUES (1),(2),(3),(4),(5),(NULL)) t(k)`)
	h.exec(`CREATE TABLE it_joined_exists_facts AS SELECT * FROM
		(VALUES (1,10),(1,10),(2,10),(3,11),(4,NULL),(NULL,10),(5,99)) t(k,d)`)
	h.exec(`CREATE TABLE it_joined_exists_dates AS SELECT * FROM
		(VALUES (10,2002),(10,2002),(11,2001),(NULL,2002)) t(d,yr)`)
	const query = `SELECT c.k FROM it_joined_exists_customers c
		WHERE EXISTS (SELECT * FROM it_joined_exists_facts f, it_joined_exists_dates d
			WHERE f.k=c.k AND f.d=d.d AND d.yr=2002)
		OR EXISTS (SELECT * FROM it_joined_exists_facts f, it_joined_exists_dates d
			WHERE f.k=c.k AND f.d=d.d AND d.yr=2001)
		ORDER BY c.k`
	t.Setenv("REDIS_ARROW_PROJECTED_JOINED_EXISTS", "0")
	h.expectRows(query, "1", "2", "3")
	t.Setenv("REDIS_ARROW_PROJECTED_JOINED_EXISTS", "1")
	h.expectRows(query, "1", "2", "3")
	if count := projectedJoinMetrics(t, h, query)["managed_projected_joined_exists"]; count != 2 {
		t.Fatalf("expected one native key set per EXISTS, got %d", count)
	}
}
