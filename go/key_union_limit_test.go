// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// The limit scales with the table's row images, never below the NUMERIC
// union's maxUnionTerms and never above keyTagUnionTermsMax.
func TestKeyTagUnionLimit(t *testing.T) {
	for _, c := range []struct {
		rows int64
		want int
	}{
		{0, maxUnionTerms},
		{-5, maxUnionTerms},
		{maxUnionTerms * keyTagUnionRowsPerTerm, maxUnionTerms},
		{(maxUnionTerms + 1) * keyTagUnionRowsPerTerm, maxUnionTerms + 1},
		{(maxUnionTerms+1)*keyTagUnionRowsPerTerm - 1, maxUnionTerms},
		{100_000, 100_000 / keyTagUnionRowsPerTerm},
		{1_000_000, min(keyTagUnionTermsMax, 1_000_000/keyTagUnionRowsPerTerm)},
		{1 << 40, keyTagUnionTermsMax},
	} {
		if got := keyTagUnionLimit(c.rows); got != c.want {
			t.Errorf("keyTagUnionLimit(%d) = %d, want %d", c.rows, got, c.want)
		}
	}
	// A unique key's union stays within the complete candidate read
	// (snapshotUnionCandidateCap).
	if keyTagUnionTermsMax > snapshotUnionCandidateCap {
		t.Errorf("keyTagUnionTermsMax %d exceeds the complete candidate read's %d", keyTagUnionTermsMax, snapshotUnionCandidateCap)
	}
	if keyTagUnionTermsMax <= maxUnionTerms || keyTagUnionRowsPerTerm < 1 {
		t.Errorf("keyTagUnionTermsMax %d, keyTagUnionRowsPerTerm %d", keyTagUnionTermsMax, keyTagUnionRowsPerTerm)
	}
}

// The row images are every segment's, the table's own included.
func TestSnapshotRowImages(t *testing.T) {
	m := keyTagTestTable()
	m.SnapshotSegments = []snapshotSegment{{Prefix: "adbc:s:a:", Index: "idx:a", Rows: 800_000}, {Prefix: "adbc:s:b:", Index: "idx:b", Rows: -1}}
	if got := snapshotRowImages(m); got != 1_800_000 {
		t.Fatal(got)
	}
	m.SnapshotRows = nil
	if got := snapshotRowImages(m); got != 800_000 {
		t.Fatal(got)
	}
}

// keyUnionLimit allows more than maxUnionTerms values only on RAM, on a
// column whose every published index has its TAG key mirror, and only for a
// table large enough. A small table reads no index attributes.
func TestKeyUnionLimitChoice(t *testing.T) {
	ctx := context.Background()
	m := keyTagTestTable() // 1,000,000 row images
	cm, _ := m.column("f.a")
	mirrored, plain, _ := mirroredStores()
	ram := &store{}
	ram.keyTags.indexes = mirrored.keyTags.indexes
	ramPlain := &store{}
	ramPlain.keyTags.indexes = plain.keyTags.indexes
	big := keyTagUnionLimit(snapshotRowImages(m))
	if big <= maxUnionTerms {
		t.Fatalf("a 1,000,000-row table's limit %d", big)
	}
	for name, c := range map[string]struct {
		s    *store
		want int
	}{
		"RAM mirrored":    {ram, big},
		"RAM unmirrored":  {ramPlain, maxUnionTerms},
		"Flex mirrored":   {mirrored, maxUnionTerms},
		"Flex unmirrored": {plain, maxUnionTerms},
		"no store":        {nil, maxUnionTerms},
	} {
		e := &executor{store: c.s}
		if got, err := e.keyUnionLimit(ctx, m, cm); err != nil || got != c.want {
			t.Errorf("%s: %d %v, want %d", name, got, err, c.want)
		}
	}
	// An unmirrored segment keeps the NUMERIC limit.
	old := *m
	old.SnapshotSegments = []snapshotSegment{{Prefix: "adbc:s:old:", Index: "idx:old", Rows: 5}}
	ram.keyTags.indexes["idx:old"] = map[string]bool{}
	if got, err := (&executor{store: ram}).keyUnionLimit(ctx, &old, cm); err != nil || got != maxUnionTerms {
		t.Fatal(got, err)
	}
	// A table too small for more: no FT.INFO (this store has no client and no
	// cached attributes).
	small := *m
	rows := int64(maxUnionTerms * keyTagUnionRowsPerTerm)
	small.SnapshotRows = &rows
	if got, err := (&executor{store: &store{}}).keyUnionLimit(ctx, &small, cm); err != nil || got != maxUnionTerms {
		t.Fatal(got, err)
	}
}

// inListExpr is `ref IN (values…)` as the parser writes it: an OR chain of
// equalities sharing ref.
func inListExpr(ref Expr, values []Expr) Expr {
	var in Expr
	for _, v := range values {
		eq := &Binary{Op: "=", L: ref, R: v}
		if in == nil {
			in = eq
		} else {
			in = &Binary{Op: "OR", L: in, R: eq}
		}
	}
	return in
}

func intLiterals(keys []int64) []Expr {
	out := make([]Expr, len(keys))
	for i, k := range keys {
		out[i] = &Literal{V: intValue(typeInt64, k)}
	}
	return out
}

// longUnionTable is keyTagTestTable with rows row images: at most
// snapshotUnionCandidateCap, so longUnionFits counts nothing.
func longUnionTable(rows int64) *tableMeta {
	m := keyTagTestTable()
	m.SnapshotRows = &rows
	return m
}

// knownCaps gives s Search's default result caps, so that paginationCaps
// asks no server (these stores have no client).
func knownCaps(s *store) *store {
	s.searchCapsOnce.Do(func() {})
	s.searchCaps = [2]int64{1_000_000, 1 << 31}
	return s
}

// longUnionFits counts a long union's candidates only in a published segment
// holding more row images than a complete candidate read takes; a union of
// fewer than snapshotUnionCompleteTerms alternatives (read in row-ID windows)
// is never counted. These stores have no client, so a count would panic.
func TestLongUnionFitsWithoutCount(t *testing.T) {
	ctx := context.Background()
	if ok, err := (&executor{}).longUnionFits(ctx, keyTagTestTable(), "@a:[1 2000]"); err != nil || !ok {
		t.Fatal(ok, err)
	}
	m := longUnionTable(snapshotUnionCandidateCap)
	m.SnapshotSegments = []snapshotSegment{{Prefix: "adbc:s:old:", Index: "idx:old", Rows: 5}}
	q := "@__adbc_ktag_a:{" + strings.Repeat("1|", snapshotUnionCompleteTerms) + "2}"
	if ok, err := (&executor{store: knownCaps(&store{})}).longUnionFits(ctx, m, q); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

// A literal IN list longer than maxUnionTerms is pushed down on RAM as one
// union on the column's TAG key mirror, up to keyUnionLimit, NULLs left out
// and every value converted as the shorter list's are; it stays a residual
// either way. Without the mirror, on Flex, over the limit, or as NUMERIC
// ranges over maxUnionTerms, it is read whole as before.
func TestLongInListUsesTagMirror(t *testing.T) {
	ctx := context.Background()
	m := longUnionTable(snapshotUnionCandidateCap)
	limit := keyTagUnionLimit(snapshotRowImages(m))
	mirrored, plain, _ := mirroredStores()
	ram := knownCaps(&store{})
	ram.keyTags.indexes = mirrored.keyTags.indexes
	ramPlain := &store{}
	ramPlain.keyTags.indexes = plain.keyTags.indexes
	ref := &ColumnRef{Name: "f.a"}
	pushOn := func(m *tableMeta, s *store, in Expr) (string, bool) {
		t.Helper()
		e := &executor{store: s}
		q, ok, err := e.unionTerm(ctx, in, m, e.newEnv(ctx, m.types(), nil))
		if err != nil {
			t.Fatal(err)
		}
		return q, ok
	}
	push := func(s *store, in Expr) (string, bool) {
		t.Helper()
		return pushOn(m, s, in)
	}
	// Scattered keys (no runs), more than maxUnionTerms of them.
	scattered := func(n int) []int64 {
		keys := make([]int64, n)
		for i := range keys {
			keys[i] = int64(i) * 7
		}
		return keys
	}
	keys := scattered(maxUnionTerms + 1)
	values := append(intLiterals(keys), &Literal{V: nullValue(typeInt64)}, &Literal{V: floatValue(typeFloat64, 14)}, &Literal{V: floatValue(typeFloat64, 2.5)})
	q, ok := push(ram, inListExpr(ref, values))
	var want strings.Builder
	want.WriteString("@__adbc_ktag_a:{")
	for i, k := range append(keys[:1:1], append([]int64{2}, keys[1:]...)...) {
		if i > 0 {
			want.WriteByte('|')
		}
		fmt.Fprint(&want, k)
	}
	want.WriteByte('}')
	if !ok || q != want.String() {
		t.Fatalf("pushed %v, query %.120q…", ok, q)
	}
	if n := unionAlternatives(q); n < snapshotUnionCompleteTerms {
		t.Fatalf("%d union alternatives: not a complete candidate read", n)
	}
	for name, s := range map[string]*store{"RAM unmirrored": ramPlain, "Flex mirrored": mirrored, "no store": nil} {
		if q, ok := push(s, inListExpr(ref, values)); ok {
			t.Errorf("%s pushed %.80q…", name, q)
		}
	}
	// The limit itself, and one value over it: keyTagUnionTermsMax here, and
	// a smaller table's.
	if limit != keyTagUnionTermsMax {
		t.Fatalf("a %d-row table's limit %d", snapshotUnionCandidateCap, limit)
	}
	small := longUnionTable(100_000)
	for _, c := range []struct {
		m     *tableMeta
		limit int
	}{{m, limit}, {small, keyTagUnionLimit(100_000)}} {
		if _, ok := pushOn(c.m, ram, inListExpr(ref, intLiterals(scattered(c.limit)))); !ok {
			t.Errorf("a list of %d keys was not pushed", c.limit)
		}
		if _, ok := pushOn(c.m, ram, inListExpr(ref, intLiterals(scattered(c.limit+1)))); ok {
			t.Errorf("a list of %d keys, over the limit %d, was pushed", c.limit+1, c.limit)
		}
	}
	// Runs of consecutive keys are NUMERIC ranges (keyTagUnionQuery), at
	// most maxUnionTerms of them; more runs are TAG terms.
	runs := func(n int) []int64 {
		var keys []int64
		for r := 0; r < n; r++ {
			for i := 0; i < keyTagRunMin; i++ {
				keys = append(keys, int64(r)*1000+int64(i))
			}
		}
		return keys
	}
	if n := keyTagRunMin * (maxUnionTerms + 1); n > limit {
		t.Fatalf("%d keys in %d runs exceed the limit %d", n, maxUnionTerms+1, limit)
	}
	if q, ok := push(ram, inListExpr(ref, intLiterals(runs(maxUnionTerms/2)))); !ok || !strings.HasPrefix(q, "(@a:[0 15] | ") {
		t.Errorf("%d runs: pushed %v, %.80q…", maxUnionTerms/2, ok, q)
	}
	if q, ok := push(ram, inListExpr(ref, intLiterals(runs(maxUnionTerms+1)))); !ok || !strings.HasPrefix(q, "@__adbc_ktag_a:{0|1|2|") || strings.Contains(q, "[") {
		t.Errorf("%d runs: pushed %v, %.80q…", maxUnionTerms+1, ok, q)
	}
	// A key demand keeps its own limit (demandTermLimit).
	demand := inListExpr(ref, intLiterals(keys)).(*Binary)
	demand.keyDemand = true
	if q, ok := push(ram, demand); ok {
		t.Errorf("a key demand over its limit was pushed: %.80q…", q)
	}

	// The larger RAM limit belongs only to key demand derived from a
	// prepared, selective dimension of a large fact.
	rows := make([]map[string]Value, len(keys))
	for i, key := range keys {
		rows[i] = map[string]Value{"d.id": intValue(typeInt64, key)}
	}
	membership, err := starFactDimensionDemand(ctx, m, []starDimension{{
		factCols: []string{"f.a"}, dimCols: []string{"d.id"},
		rows:        starDimRowsFromBuckets(map[string][]map[string]Value{"dimension": rows}),
		demandLimit: len(keys), ramFactDemand: true,
	}}, maxUnionTerms)
	if err != nil {
		t.Fatal(err)
	}
	q, ok = push(ram, membership)
	if !ok || !strings.HasPrefix(q, "@__adbc_ktag_a:{") {
		t.Errorf("selective RAM fact demand pushed %v, query %.80q…", ok, q)
	}
}

// A long literal row IN list is a union on each item's TAG key mirror; an
// item without one is left to the residual, and with none the list is read
// whole as before.
func TestLongRowInListUsesTagMirror(t *testing.T) {
	ctx := context.Background()
	m := longUnionTable(snapshotUnionCandidateCap)
	m.Columns = append(m.Columns, columnMeta{Name: "f.b", Field: "b", Type: typeInt64, Indexed: true})
	ram := knownCaps(&store{})
	ram.keyTags.indexes = map[string]map[string]bool{"idx:f": {"__adbc_ktag_a": true}}
	a, b := &ColumnRef{Name: "f.a"}, &ColumnRef{Name: "f.b"}
	var or Expr
	n := maxUnionTerms + 1
	for i := 0; i < n; i++ {
		row := &Binary{Op: "AND", L: &Binary{Op: "=", L: a, R: &Literal{V: intValue(typeInt64, int64(i)*3)}},
			R: &Binary{Op: "=", L: b, R: &Literal{V: intValue(typeInt64, int64(i))}}}
		if or == nil {
			or = row
		} else {
			or = &Binary{Op: "OR", L: or, R: row}
		}
	}
	e := &executor{store: ram}
	q, ok, err := e.unionTerm(ctx, or, m, e.newEnv(ctx, m.types(), nil))
	if err != nil || !ok || !strings.HasPrefix(q, "@__adbc_ktag_a:{0|3|6|") || strings.Contains(q, "@b:") {
		t.Fatalf("pushed %v %v, query %.120q…", ok, err, q)
	}
	ram.keyTags.indexes = map[string]map[string]bool{"idx:f": {}}
	if q, ok, err := e.unionTerm(ctx, or, m, e.newEnv(ctx, m.types(), nil)); err != nil || ok {
		t.Fatalf("an unmirrored row IN list was pushed: %v %.80q…", err, q)
	}
	if q, ok := e.disjunctionTerm(or, m, e.newEnv(ctx, m.types(), nil)); ok {
		t.Fatalf("disjunctionTerm pushed %d disjuncts: %.80q…", n, q)
	}
}

// Binding checks a long IN list's OR chain for Map/Union values in one walk
// (checkRecords). A walk at each operator was quadratic: about 4 s for
// 10,000 values on the benchmark host, and far over this bound for 50,000.
func TestCheckRecordsLongOrChain(t *testing.T) {
	keys := make([]int64, 50_000)
	for i := range keys {
		keys[i] = int64(i)
	}
	in := inListExpr(&ColumnRef{Name: "f.a"}, intLiterals(keys))
	start := time.Now()
	if err := (&executor{}).checkRecords(in); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("checking an OR chain of %d equalities took %v", len(keys), d)
	}
}
