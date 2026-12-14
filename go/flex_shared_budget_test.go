// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import "testing"

// A parallel reader's shared candidate budget grows with a large table, up to
// half of its rows and Search's default result limit, so a filter that keeps
// a fifth of TPC-DS SF1's store_sales (Q78's year 2000: about 576,000 rows)
// reads its candidates instead of the whole directory. Smaller tables, and
// tables of unknown size, keep flexSharedCandidates.
func TestFlexSharedFor(t *testing.T) {
	table := func(rows int64) *tableMeta { return &tableMeta{Schema: "s", Name: "t", SnapshotRows: &rows} }
	def, top := flexSharedCandidates, flexSharedCandidatesMax
	for _, c := range []struct {
		name string
		m    *tableMeta
		rows int64
	}{
		{"unknown size", &tableMeta{Schema: "s", Name: "t"}, def.rows},
		{"SF 0.1 store_sales", table(287997), def.rows},
		{"twice the default", table(2 * def.rows), def.rows},
		{"SF1 catalog_sales", table(1441548), 720774},
		{"SF1 store_sales", table(2880404), top.rows},
		{"SF1 inventory", table(11745000), top.rows},
	} {
		got := flexSharedFor(c.m)
		if got.rows != c.rows {
			t.Errorf("%s: %d rows, want %d", c.name, got.rows, c.rows)
		}
		if got.bytes < def.bytes || got.rows > def.rows && got.bytes < top.bytes/top.rows*got.rows {
			t.Errorf("%s: %d key bytes for %d rows", c.name, got.bytes, got.rows)
		}
	}
	// Q78's year 2000 of store_sales fits, with a long snapshot prefix.
	prefix := "adbc:{meta}:rows:0123456789abcdef0123456789abcdef:tpcds:store_sales:"
	budget := flexSharedFor(table(2880404))
	if _, _, refused := budget.add(prefix, 576000, 0, 0); refused {
		t.Fatal("576,000 candidates of 2.88M rows refused")
	}
	if _, _, refused := flexSharedCandidates.add(prefix, 576000, 0, 0); !refused {
		t.Fatal("the default budget admitted 576,000 candidates")
	}
	if _, _, refused := budget.add(prefix, top.rows+1, 0, 0); !refused {
		t.Fatal("over Search's default result limit admitted")
	}
	// A test that shrinks both budgets keeps its own.
	flexSharedCandidates, flexSharedCandidatesMax = flexCandidateBudget{rows: 100, bytes: def.bytes}, flexCandidateBudget{rows: 100, bytes: def.bytes}
	t.Cleanup(func() { flexSharedCandidates, flexSharedCandidatesMax = def, top })
	if got := flexSharedFor(table(2880404)); got.rows != 100 {
		t.Fatalf("shrunk budget: %d rows", got.rows)
	}
}

// A parallel reader's query with a splittable key union is read in batches
// under Search's result limit, so its budget is up to half of a large table,
// at most flexSharedCandidatesSplitMax: SSB SF1 Q3.1 keeps 1.23M of
// lineorder's 6.0M rows. A query without a splittable key union, a table
// whose half already fits flexSharedFor, and a table of unknown size keep
// flexSharedFor.
func TestFlexSharedSplitFor(t *testing.T) {
	table := func(rows int64) *tableMeta { return &tableMeta{Schema: "s", Name: "t", SnapshotRows: &rows} }
	union := "@lo_orderdate:[19920101 19971231] (@lo_suppkey:[3 3] | @lo_suppkey:[5 9])"
	top := flexSharedCandidatesSplitMax
	for _, c := range []struct {
		name  string
		m     *tableMeta
		query string
		rows  int64
	}{
		{"SF1 lineorder", table(6001171), union, top.rows},
		{"3M rows", table(3000000), union, 1500000},
		{"half fits the limit", table(2000000), union, 1000000},
		{"no key union", table(6001171), "@lo_suppkey:[3 9]", flexSharedCandidatesMax.rows},
		{"unknown size", &tableMeta{Schema: "s", Name: "t"}, union, flexSharedCandidates.rows},
	} {
		got := flexSharedSplitFor(c.m, c.query)
		if got.rows != c.rows {
			t.Errorf("%s: %d rows, want %d", c.name, got.rows, c.rows)
		}
		if want := flexSharedFor(c.m); got.bytes < want.bytes || got.rows > want.rows && got.bytes < top.bytes/top.rows*got.rows {
			t.Errorf("%s: %d key bytes for %d rows", c.name, got.bytes, got.rows)
		}
	}
	prefix := "adbc:{meta}:rows:0123456789abcdef0123456789abcdef:ssb:lineorder:"
	if _, _, refused := flexSharedFor(table(6001171)).add(prefix, 1227000, 0, 0); !refused {
		t.Fatal("flexSharedFor admitted 1.23M candidates")
	}
	if _, _, refused := flexSharedSplitFor(table(6001171), union).add(prefix, 1227000, 0, 0); refused {
		t.Fatal("1.23M split candidates of 6.0M rows refused")
	}
	if _, _, refused := flexSharedSplitFor(table(6001171), union).add(prefix, top.rows+1, 0, 0); !refused {
		t.Fatal("over flexSharedCandidatesSplitMax admitted")
	}
}
