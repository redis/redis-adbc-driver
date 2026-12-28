// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Only a Flex plain index's integer columns get a TAG key mirror, on their
// own HASH field; other kinds, aliased, encoded or application columns and
// unsafe or reserved field names keep their single attribute.
func TestKeyTagAttrEligibility(t *testing.T) {
	plain := func(c columnMeta) columnMeta { c.Indexed, c.PlainIndex = true, true; return c }
	for _, typ := range []ColType{typeInt16, typeInt32, typeInt64} {
		c := plain(columnMeta{Name: "o.o_orderkey", Field: "o_orderkey", Type: typ})
		if attr, ok := keyTagAttr(c); !ok || attr != "__adbc_ktag_o_orderkey" {
			t.Fatalf("%v: %q %v", typ, attr, ok)
		}
		want := []any{"o_orderkey", "NUMERIC", "o_orderkey", "AS", "__adbc_ktag_o_orderkey", "TAG", "SEPARATOR", tagSeparator, "CASESENSITIVE"}
		if got := indexAttrArgs(c); !slices.Equal(got, want) {
			t.Fatalf("%v: %v", typ, got)
		}
		// On RAM (#677) the column is eligible too, but only a new managed
		// layout (indexCreateArgs) adds its mirror: indexAttrArgs also builds
		// live, adopted and FT.ALTER attributes, which keep NUMERIC alone.
		ram := columnMeta{Name: "o.o_orderkey", Field: "o_orderkey", Type: typ, Indexed: true}
		if attr, ok := keyTagAttr(ram); !ok || attr != "__adbc_ktag_o_orderkey" {
			t.Fatalf("RAM %v: %q %v", typ, attr, ok)
		}
		if got := indexAttrArgs(ram); !slices.Equal(got, []any{"o_orderkey", "NUMERIC", "SORTABLE"}) {
			t.Fatalf("RAM %v: %v", typ, got)
		}
		want = []any{"o_orderkey", "NUMERIC", "SORTABLE", "o_orderkey", "AS", "__adbc_ktag_o_orderkey", "TAG", "SEPARATOR", tagSeparator, "CASESENSITIVE"}
		if got := indexAttrArgsMirror(ram, true); !slices.Equal(got, want) {
			t.Fatalf("RAM %v: %v", typ, got)
		}
	}
	date := ColType{Kind: KindDate}
	float := ColType{Kind: KindFloat64}
	for name, c := range map[string]columnMeta{
		"string":         plain(columnMeta{Name: "a", Type: typeString}),
		"date":           plain(columnMeta{Name: "a", Type: date}),
		"float":          plain(columnMeta{Name: "a", Type: float}),
		"alias":          plain(columnMeta{Name: "a", Type: typeInt64, SearchAlias: "x"}),
		"encoding":       plain(columnMeta{Name: "a", Type: typeInt64, Encoding: "text"}),
		"reserved field": plain(columnMeta{Name: "a", Field: "__a", Type: typeInt64}),
		"unsafe field":   plain(columnMeta{Name: "a", Field: "a-b", Type: typeInt64}),
	} {
		if attr, ok := keyTagAttr(c); ok {
			t.Fatalf("%s mirrored as %q", name, attr)
		}
		if strings.Contains(fmt.Sprint(indexAttrArgs(c)), keyTagPrefix) {
			t.Fatalf("%s: %v", name, indexAttrArgs(c))
		}
	}
}

// FT.INFO's attributes identify a mirror only as a TAG attribute named for
// its own HASH field.
func TestKeyTagAttrsOf(t *testing.T) {
	attr := func(identifier, name, typ string) any {
		return map[any]any{"identifier": identifier, "attribute": name, "type": typ, "SEPARATOR": tagSeparator, "flags": []any{"CASESENSITIVE"}}
	}
	reply := map[any]any{"attributes": []any{
		attr("__rowid", "__rowid", "NUMERIC"),
		attr("a", "a", "NUMERIC"),
		attr("a", "__adbc_ktag_a", "TAG"),
		attr("b", "__adbc_ktag_c", "TAG"),     // another field's name
		attr("d", "__adbc_ktag_d", "NUMERIC"), // not TAG
		attr("e", "e", "TAG"),
	}}
	got := keyTagAttrsOf(indexInfoOf(reply))
	if len(got) != 1 || !got["__adbc_ktag_a"] {
		t.Fatal(got)
	}
}

func keyTagTestTable() *tableMeta {
	rows := int64(1_000_000)
	return &tableMeta{Schema: "s", Name: "f", KeyPrefix: "adbc:s:f:", IndexName: "idx:f", PlainIndex: true, SnapshotRows: &rows,
		Columns: []columnMeta{{Name: "f.a", Field: "a", Type: typeInt64, Indexed: true, PlainIndex: true}}}
}

// A mirror is used only when every published index of the table has it, on
// Flex and on RAM, and only for a managed table.
func TestKeyTagIndexedRequiresEverySegment(t *testing.T) {
	ctx := context.Background()
	m := keyTagTestTable()
	cm, _ := m.column("f.a")
	s := &store{flex: true}
	s.keyTags.indexes = map[string]map[string]bool{"idx:f": {"__adbc_ktag_a": true}, "idx:old": {}}
	if attr, ok, err := s.keyTagIndexed(ctx, m, cm); err != nil || !ok || attr != "__adbc_ktag_a" {
		t.Fatal(attr, ok, err)
	}
	m.SnapshotSegments = []snapshotSegment{{Prefix: "adbc:s:old:", Index: "idx:old", Rows: 5}}
	if _, ok, err := s.keyTagIndexed(ctx, m, cm); err != nil || ok {
		t.Fatal("an older unmirrored segment used the mirror", ok, err)
	}
	m.SnapshotSegments = nil
	// A DML statement's table ends with its own private output, whose index
	// is created only when it is sealed. The published indexes decide, with
	// no FT.INFO of the private one (this store has no client): on RAM its
	// refusal failed DML joins and MERGE (#677).
	private := snapshotRows(strings.Repeat("c", 32))
	owned := context.WithValue(ctx, snapshotContextKey{}, &snapshotScope{write: true, owned: map[string]bool{snapshotDataID(private): true}})
	staged := *m
	staged.SnapshotSegments = []snapshotSegment{{Prefix: m.KeyPrefix, Index: m.IndexName, Rows: 5}}
	staged.KeyPrefix, staged.IndexName = private, "idx:f_working"
	if attr, ok, err := s.keyTagIndexed(owned, &staged, cm); err != nil || !ok || attr != "__adbc_ktag_a" {
		t.Fatal("staged", attr, ok, err)
	}
	only := staged
	only.SnapshotSegments = nil
	if _, ok, err := s.keyTagIndexed(owned, &only, cm); err != nil || ok {
		t.Fatal("a table with only private output used the mirror", ok, err)
	}
	// Outside the statement that segment is published and counts.
	s.keyTags.indexes["idx:f_working"] = map[string]bool{}
	if _, ok, err := s.keyTagIndexed(ctx, &staged, cm); err != nil || ok {
		t.Fatal("an unmirrored published segment used the mirror", ok, err)
	}
	delete(s.keyTags.indexes, "idx:f_working")
	// A RAM table (#677) uses its mirror the same way.
	ram, ramStore := *m, &store{}
	ram.PlainIndex = false
	ram.Columns = []columnMeta{{Name: "f.a", Field: "a", Type: typeInt64, Indexed: true}}
	ramStore.keyTags.indexes = s.keyTags.indexes
	ramCol, _ := ram.column("f.a")
	if attr, ok, err := ramStore.keyTagIndexed(ctx, &ram, ramCol); err != nil || !ok || attr != "__adbc_ktag_a" {
		t.Fatal("RAM", attr, ok, err)
	}
	ramStore.keyTags.indexes = map[string]map[string]bool{"idx:f": {}}
	if _, ok, err := ramStore.keyTagIndexed(ctx, &ram, ramCol); err != nil || ok {
		t.Fatal("an unmirrored RAM index used the mirror", ok, err)
	}
	for name, change := range map[string]func(*tableMeta, *store){
		"live":      func(m *tableMeta, _ *store) { m.Live = true },
		"unmanaged": func(m *tableMeta, _ *store) { m.Unmanaged = true },
		"adopted":   func(m *tableMeta, _ *store) { m.Adopted = true },
		"key rows":  func(m *tableMeta, _ *store) { m.KeyRows = true },
		"foreign":   func(m *tableMeta, _ *store) { m.Foreign = true },
		"app index": func(m *tableMeta, _ *store) { m.AppIndex = true },
		"cleanup":   func(m *tableMeta, _ *store) { m.PendingCleanup = []string{"x"} },
	} {
		mm, ss := *m, &store{flex: true}
		ss.keyTags.indexes = s.keyTags.indexes
		change(&mm, ss)
		if _, ok, err := ss.keyTagIndexed(ctx, &mm, cm); err != nil || ok {
			t.Fatalf("%s used the mirror", name)
		}
	}
}

func keyValues(keys ...int64) []Value {
	out := make([]Value, len(keys))
	for i, k := range keys {
		out[i] = intValue(typeInt64, k)
	}
	return out
}

func TestKeyTagUnionQuery(t *testing.T) {
	cm := columnMeta{Name: "a", Type: typeInt64, Indexed: true, PlainIndex: true}
	// Sorted, without duplicates or NULLs; a negative key's minus escaped.
	values := append(keyValues(30, -7, 10, 30, 0, -9223372036854775808), nullValue(typeInt64))
	q, ok := keyTagUnionQuery(cm, "__adbc_ktag_a", values, utcZone)
	if want := `@__adbc_ktag_a:{\-9223372036854775808|\-7|0|10|30}`; !ok || q != want {
		t.Fatalf("%v %s", ok, q)
	}
	if _, ok := keyTagUnionQuery(cm, "__adbc_ktag_a", append(keyValues(1), intValue(typeInt32, 2)), utcZone); ok {
		t.Fatal("accepted a value of another type")
	}
	if _, ok := keyTagUnionQuery(cm, "__adbc_ktag_a", []Value{nullValue(typeInt64)}, utcZone); ok {
		t.Fatal("accepted a demand without keys")
	}
	// Long runs of consecutive keys stay NUMERIC ranges.
	var dense []int64
	for i := int64(0); i < 2*keyTagRunMin; i++ {
		dense = append(dense, 100+i, 1000+i)
	}
	want := fmt.Sprintf("(@a:[100 %d] | @a:[1000 %d])", 100+2*keyTagRunMin-1, 1000+2*keyTagRunMin-1)
	if q, ok := keyTagUnionQuery(cm, "__adbc_ktag_a", keyValues(dense...), utcZone); !ok || q != want {
		t.Fatalf("%v %s", ok, q)
	}
	// Shorter runs are TAG keys: two runs averaging just under the minimum.
	short := dense[:2*keyTagRunMin-2]
	if q, ok := keyTagUnionQuery(cm, "__adbc_ktag_a", keyValues(short...), utcZone); !ok || !strings.HasPrefix(q, "@__adbc_ktag_a:{100|101|") {
		t.Fatalf("%v %s", ok, q)
	}
	// A column with missing values is widened as its NUMERIC union is.
	missing := cm
	missing.Missing, missing.MissingThrough = "10", 42
	if q, ok := keyTagUnionQuery(missing, "__adbc_ktag_a", keyValues(10, 20), utcZone); !ok || q != `(@__adbc_ktag_a:{10|20} | @__rowid:[-inf 42])` {
		t.Fatalf("%v %s", ok, q)
	}
	if q, ok := keyTagUnionQuery(missing, "__adbc_ktag_a", keyValues(11, 20), utcZone); !ok || q != `@__adbc_ktag_a:{11|20}` {
		t.Fatalf("%v %s", ok, q)
	}
}

// A mirror's union counts each of its keys as an alternative, as a NUMERIC
// union does, so a mirrored lookup of snapshotUnionCompleteTerms keys or more
// gets the complete candidate read instead of row-ID windows (#677).
func TestUnionAlternativesCountsTagMirrors(t *testing.T) {
	cm := columnMeta{Name: "a", Type: typeInt64, Indexed: true}
	var keys []int64
	for i := range int64(snapshotUnionCompleteTerms) {
		keys = append(keys, 3*i-50) // no runs, some negative
	}
	numeric, ok := unionQuery(cm, keyValues(keys...), utcZone)
	if !ok {
		t.Fatal("no NUMERIC union")
	}
	mirror, ok := keyTagUnionQuery(cm, "__adbc_ktag_a", keyValues(keys...), utcZone)
	if !ok || !strings.HasPrefix(mirror, "@__adbc_ktag_a:{") {
		t.Fatalf("%v %s", ok, mirror)
	}
	want := snapshotUnionCompleteTerms - 1
	for _, q := range []string{numeric, mirror} {
		if n := unionAlternatives(q); n != want {
			t.Fatalf("%d alternatives in %s, want %d", n, q, want)
		}
	}
	for q, want := range map[string]int{
		"@__adbc_ktag_a:{1}":                             0,
		"@__adbc_ktag_a:{1|2|3} @k2:{b | c}":             3,
		"(@__adbc_ktag_a:{10|20} | @__rowid:[-inf 42])":  2,
		"@__adbc_ktag_a:{1|2} @__adbc_ktag_b:{\\-3|4|5}": 3,
		"(@a:[1 1] | @a:[2 2]) @s:{x}":                   1,
		// Escaped TAG text that spells a mirror's union is not one.
		"@s:{\\@__adbc_ktag_a\\:\\{1\\|2\\}}": 0,
		// A mirror name without a TAG union, and an unclosed one.
		"@__adbc_ktag_a:[1 1]": 0,
		"@__adbc_ktag_a:{1|2":  0,
	} {
		if n := unionAlternatives(q); n != want {
			t.Errorf("unionAlternatives(%s) = %d, want %d", q, n, want)
		}
	}
}

// A large fact's key demand on a mirrored column is pushed as a TAG union
// beyond flexDemandTermsMax; without the mirror it is refused, as before.
func TestFlexKeyDemandUsesTagMirror(t *testing.T) {
	ctx := context.Background()
	m := keyTagTestTable()
	values := map[string]Value{}
	for i := int64(0); i < flexDemandTermsMax+100; i++ {
		v := intValue(typeInt64, 4*i+1)
		k, _ := joinKey(v)
		values[k] = v
	}
	demand := keyDemandExpr("f.a", values)
	mirrored := &store{flex: true}
	mirrored.keyTags.indexes = map[string]map[string]bool{"idx:f": {"__adbc_ktag_a": true}}
	plain := &store{flex: true}
	plain.keyTags.indexes = map[string]map[string]bool{"idx:f": {}}
	for _, s := range []*store{mirrored, plain} {
		e := &executor{store: s}
		q, pushed, err := e.unionTerm(ctx, demand, m, e.newEnv(ctx, m.types(), nil))
		if err != nil {
			t.Fatal(err)
		}
		if s == plain {
			if pushed {
				t.Fatal("pushed a NUMERIC demand over flexDemandTermsMax")
			}
			continue
		}
		if !pushed || !strings.HasPrefix(q, "@__adbc_ktag_a:{1|5|9|") || strings.Count(q, "|") != len(values)-1 {
			t.Fatalf("%v %.80s", pushed, q)
		}
		// Its 16,484 keys would be 3 batches of flexTagUnionBatchTerms; they
		// are read as one even batch per worker (flexTagUnionParts).
		batches := flexUnionBatches(q, flexUnionBatchTerms)
		if len(batches) != flexUnionWorkers || strings.Count(batches[0], "|") != len(values)/flexUnionWorkers-1 {
			t.Fatal(len(batches))
		}
	}
	// A correlated subquery's join keeps its limit, but uses the mirror.
	small := map[string]Value{}
	for i := int64(1); i <= 10; i++ {
		v := intValue(typeInt64, 3*i)
		k, _ := joinKey(v)
		small[k] = v
	}
	e := &executor{store: mirrored, outer: &evalEnv{}}
	if q, pushed, err := e.unionTerm(ctx, keyDemandExpr("f.a", small), m, e.newEnv(ctx, m.types(), nil)); err != nil || !pushed || q != "@__adbc_ktag_a:{3|6|9|12|15|18|21|24|27|30}" {
		t.Fatal(q, pushed, err)
	}
	if _, pushed, err := e.unionTerm(ctx, demand, m, e.newEnv(ctx, m.types(), nil)); err != nil || pushed {
		t.Fatal("correlated join pushed a demand over maxUnionTerms", err)
	}
}

// A dimension's demand on a mirrored fact column may hold keyTagLimits keys;
// its other columns, and an unfiltered dimension, keep their caps.
func TestFactDemandKeyTagLimits(t *testing.T) {
	ctx := context.Background()
	fact := &tableMeta{Columns: []columnMeta{{Name: "f.a", Field: "a", Type: typeInt64, Indexed: true}, {Name: "f.b", Field: "b", Type: typeInt64, Indexed: true}}}
	rows := make([]map[string]Value, 6000)
	for i := range rows {
		rows[i] = map[string]Value{"d.a": intValue(typeInt64, int64(i+1)), "d.b": intValue(typeInt64, int64(i+1))}
	}
	dim := starDimension{factCols: []string{"f.a", "f.b"}, dimCols: []string{"d.a", "d.b"}, demandLimit: flexDemandTerms,
		keyTagLimits: []int{8192, 0}, rows: starDimRowsFromBuckets(map[string][]map[string]Value{"all": rows})}
	demand, err := starFactDimensionDemand(ctx, fact, []starDimension{dim}, flexDemandTerms)
	if err != nil || demand == nil {
		t.Fatal(demand, err)
	}
	refs := map[string]bool{}
	walkExpr(demand, func(x Expr) {
		if r, ok := x.(*ColumnRef); ok {
			refs[r.Name] = true
		}
	})
	if !refs["f.a"] || refs["f.b"] {
		t.Fatal(refs)
	}
	dim.unfiltered = true
	if demand, err := starFactDimensionDemand(ctx, fact, []starDimension{dim}, flexDemandTerms); err != nil || demand != nil {
		t.Fatal("unfiltered dimension used its mirror limit", demand, err)
	}
}

func TestFlexKeyTagDemandLimit(t *testing.T) {
	rows := func(n int64) *tableMeta { return &tableMeta{SnapshotRows: &n, KeyPrefix: "adbc:s:t:"} }
	lineitem := rows(6_001_215)
	// TPC-H SF1: five lineitem rows per order (rounded up) fit a 1M budget
	// 200,000 times, above Q3's 147,126 orders and Q10's 57,069.
	if got := flexKeyTagDemandLimit(lineitem, 6_001_215, 1_500_000); got != 200_000 {
		t.Fatal(got)
	}
	if got := flexKeyTagDemandLimit(lineitem, 6_001_215, 6_001_215); got != flexKeyTagTermsMax {
		t.Fatal(got)
	}
	small := rows(10_000)
	if got := flexKeyTagDemandLimit(small, 10_000, 100); got != flexDemandTerms {
		t.Fatal(got)
	}
	if got := flexKeyTagDemandLimit(small, 0, 100); got != flexDemandTerms {
		t.Fatal(got)
	}
}

// TAG mirror unions split into disjoint batches of whole keys, keeping the
// rest of the query around each; other TAG unions and malformed keys don't.
func TestFlexTagUnionBatches(t *testing.T) {
	defer func(n int) { flexTagUnionBatchTerms = n }(flexTagUnionBatchTerms)
	flexTagUnionBatchTerms = 3
	q := `@l_shipdate:[(9204 +inf] @__adbc_ktag_l_orderkey:{\-5|1|2|3|7|9|11} @x:{a\|b}`
	// Its 7 keys, 3 at a time, would be 3 batches, fewer than flexUnionWorkers:
	// they are 3 even batches, flexTagUnionMinBatchTerms permitting no more.
	batches := flexUnionBatches(q, flexUnionBatchTerms)
	want := []string{
		`@l_shipdate:[(9204 +inf] @__adbc_ktag_l_orderkey:{\-5|1} @x:{a\|b}`,
		`@l_shipdate:[(9204 +inf] @__adbc_ktag_l_orderkey:{2|3} @x:{a\|b}`,
		`@l_shipdate:[(9204 +inf] @__adbc_ktag_l_orderkey:{7|9|11} @x:{a\|b}`,
	}
	if !slices.Equal(batches, want) {
		t.Fatalf("%q", batches)
	}
	if !flexUnionSplittable(q) {
		t.Fatal("not splittable")
	}
	// An exclusive range bound beside a NUMERIC key union stays as it is. Its
	// 600 ranges make 19 batches (flexUnionBatchSize).
	numeric := "@l_shipdate:[(9204 +inf] " + keyUnion("k", sparseKeys(600))
	if b := flexUnionBatches(numeric, flexUnionBatchTerms); len(b) != 19 || !strings.HasPrefix(b[1], "@l_shipdate:[(9204 +inf] (@k:[") {
		t.Fatalf("%d batches", len(b))
	}
	// Under Search's result limit, smaller batches: about n/(limit/2) of them.
	defer func(n int) { flexSearchResultLimit = n }(flexSearchResultLimit)
	flexSearchResultLimit = 4
	if b := flexUnionBatchesFor(q, 8); len(b) != 4 || b[0] != `@l_shipdate:[(9204 +inf] @__adbc_ktag_l_orderkey:{\-5|1} @x:{a\|b}` {
		t.Fatalf("%q", b)
	}
	keys := "{1|2|3|4|5|6|7}"
	for _, q := range []string{
		"@x:" + keys,                                       // not a mirror
		"-@__adbc_ktag_a:" + keys,                          // negated
		"~@__adbc_ktag_a:" + keys,                          // optional
		"@__adbc_ktag_a:" + keys + " | @b:[1 1]",           // a top-level union
		"@__adbc_ktag_a:{1|2|3|4|5|6|07}",                  // leading zero
		"@__adbc_ktag_a:{1|2|3|4|5|6|\\-0}",                // minus zero
		"@__adbc_ktag_a:{1|2|3|4|5|6|-7}",                  // unescaped minus
		"@__adbc_ktag_a:{1|2|3|4|5|6|+7}",                  // sign
		"@__adbc_ktag_a:{1|2|3|4|5|6|x}",                   // not a number
		"@__adbc_ktag_a:{1|2|3|4|5|6|9223372036854775808}", // out of range
		"(@__adbc_ktag_a:" + keys + ")",                    // nested in a group
	} {
		if b := flexUnionBatches(q, flexUnionBatchTerms); b != nil {
			t.Fatalf("%s split: %q", q, b)
		}
	}
	// Duplicate keys are one alternative; the largest union is split.
	if b := flexUnionBatches("(@n:[1 1] | @n:[2 2]) @__adbc_ktag_a:{4|4|5|6|7|8|9|10}", flexUnionBatchTerms); len(b) != 3 ||
		b[0] != "(@n:[1 1] | @n:[2 2]) @__adbc_ktag_a:{4|5}" || b[2] != "(@n:[1 1] | @n:[2 2]) @__adbc_ktag_a:{8|9|10}" {
		t.Fatalf("%q", b)
	}
}

// A complete read accepts a query over snapshotQueryBytes only when it
// splits into batches that each fit; the per-page filter never does.
func TestSnapshotQueryFits(t *testing.T) {
	var b strings.Builder
	b.WriteString("@__adbc_ktag_l_orderkey:{")
	for i := 0; b.Len() <= snapshotQueryBytes+1024; i++ {
		if i > 0 {
			b.WriteByte('|')
		}
		b.WriteString(strconv.Itoa(1_000_000 + 4*i))
	}
	b.WriteByte('}')
	big := b.String()
	if !snapshotQueryFits("@a:[1 1]") || !snapshotQueryFits(big) {
		t.Fatal("refused a query that fits")
	}
	for _, q := range []string{
		"@x:{" + big[len("@__adbc_ktag_l_orderkey:{"):], // an unsplittable TAG union
		strings.Repeat("@a:[1 1] ", snapshotQueryBytes/9+1),
	} {
		if snapshotQueryFits(q) {
			t.Fatalf("accepted %d unsplittable bytes", len(q))
		}
	}
	defer func(n, least int) { flexTagUnionBatchTerms, flexTagUnionMinBatchTerms = n, least }(flexTagUnionBatchTerms, flexTagUnionMinBatchTerms)
	// Over twice snapshotQueryBytes of distinct keys: two batches of over
	// snapshotQueryBytes each are refused.
	b.Reset()
	b.WriteString("@__adbc_ktag_l_orderkey:{")
	keys := 0
	for ; b.Len() <= 2*snapshotQueryBytes+1024; keys++ {
		if keys > 0 {
			b.WriteByte('|')
		}
		b.WriteString(strconv.Itoa(1_000_000 + 4*keys))
	}
	b.WriteByte('}')
	twice := b.String()
	if !snapshotQueryFits(twice) {
		t.Fatal("refused a query that fits as batches")
	}
	flexTagUnionBatchTerms, flexTagUnionMinBatchTerms = keys/2+1, keys
	if parts := flexUnionBatches(twice, flexUnionBatchTerms); len(parts) != 2 || len(parts[0]) <= snapshotQueryBytes {
		t.Fatalf("%d batches", len(parts))
	}
	if snapshotQueryFits(twice) {
		t.Fatal("accepted a split query with an oversized batch")
	}
	flexTagUnionBatchTerms, flexTagUnionMinBatchTerms = 8192, 1024
	// 12,000 keys beside about snapshotQueryBytes-24 KiB of other conjuncts:
	// within the result limit, 6 batches of 2,000 keys fit. Over it, 3
	// batches of 4,000 would not, so the query is refused.
	alts := make([]int64, 12000)
	for i := range alts {
		alts[i] = 1_000_000 + 4*int64(i)
	}
	wide := strings.Repeat("@a:[1 1] ", (snapshotQueryBytes-24<<10)/9) + tagUnion("k", alts)
	within := flexUnionBatches(wide, flexUnionBatchTerms)
	if len(within) != flexUnionWorkers {
		t.Fatalf("%d batches within the limit", len(within))
	}
	for _, q := range within {
		if len(q) > snapshotQueryBytes {
			t.Fatalf("a batch of %d bytes within the limit", len(q))
		}
	}
	over := flexUnionBatchesFor(wide, flexSearchResultLimit+1)
	if len(over) != 3 || len(over[0]) <= snapshotQueryBytes {
		t.Fatalf("%d batches over the limit", len(over))
	}
	if snapshotQueryFits(wide) {
		t.Fatal("accepted a query whose batches over the result limit do not fit")
	}
	huge := strings.Replace(big, "}", strings.Repeat("|1", flexSplitQueryBytes/2)+"}", 1)
	if snapshotQueryFits(huge) {
		t.Fatal("accepted a query over flexSplitQueryBytes")
	}
	m := keyTagTestTable()
	if newSnapshotPageFilter(context.Background(), &store{flex: true}, m, big) != nil {
		t.Fatal("per-page filter accepted a query over snapshotQueryBytes")
	}
}

func mirroredStores() (mirrored, plain, ram *store) {
	mirrored = &store{flex: true}
	mirrored.keyTags.indexes = map[string]map[string]bool{"idx:f": {"__adbc_ktag_a": true}}
	plain = &store{flex: true}
	plain.keyTags.indexes = map[string]map[string]bool{"idx:f": {}}
	ram = &store{}
	ram.keyTags.indexes = map[string]map[string]bool{"idx:f": {}}
	return mirrored, plain, ram
}

// Other key unions than a streamed join's demand use the mirror too (#677):
// values are converted to the column's type first, and one that cannot equal
// a stored value is left out. Without the mirror, on Flex or on RAM, the
// union is unionQuery's, as before.
func TestKeyUnionQueryUsesTagMirror(t *testing.T) {
	ctx := context.Background()
	m := keyTagTestTable()
	cm, _ := m.column("f.a")
	mirrored, plain, ram := mirroredStores()
	values := []Value{intValue(typeInt32, 9), intValue(typeInt64, 1), floatValue(typeFloat64, 5), nullValue(typeInt64), floatValue(typeFloat64, 2.5)}
	e := &executor{store: mirrored}
	q, ok, exact, err := e.keyUnionQuery(ctx, m, cm, values)
	// 2.5 converts as CAST does, to a key the predicate's recheck removes.
	if err != nil || !ok || !exact || q != "@__adbc_ktag_a:{1|2|5|9}" {
		t.Fatal(q, ok, exact, err)
	}
	if q, ok, exact, err := e.keyUnionQuery(ctx, m, cm, []Value{nullValue(typeInt64)}); err != nil || !ok || !exact || q != noMatchQuery {
		t.Fatal(q, ok, exact, err)
	}
	want, _ := unionQuery(cm, values, utcZone)
	for _, s := range []*store{plain, ram} {
		e := &executor{store: s}
		if q, ok, exact, err := e.keyUnionQuery(ctx, m, cm, values); err != nil || !ok || exact || q != want || !strings.HasPrefix(q, "(@a:[") {
			t.Fatal(q, ok, exact, err)
		}
	}
	// An IN list (an OR of equalities) on the mirrored column.
	var in Expr
	ref := &ColumnRef{Name: "f.a"}
	for _, k := range []int64{30, 10, 20} {
		eq := &Binary{Op: "=", L: ref, R: &Literal{V: intValue(typeInt64, k)}}
		if in == nil {
			in = eq
		} else {
			in = &Binary{Op: "OR", L: in, R: eq}
		}
	}
	for _, s := range []*store{mirrored, plain} {
		e := &executor{store: s}
		q, pushed, err := e.unionTerm(ctx, in, m, e.newEnv(ctx, m.types(), nil))
		want := "@__adbc_ktag_a:{10|20|30}"
		if s == plain {
			want = "(@a:[30 30] | @a:[10 10] | @a:[20 20])"
		}
		if err != nil || !pushed || q != want {
			t.Fatal(q, pushed, err)
		}
	}
}

// Keys outside ±2^53 keep TAG terms even in long runs: NUMERIC bounds there
// are rounded doubles.
func TestKeyTagUnionQueryWideKeysStayTags(t *testing.T) {
	cm := columnMeta{Name: "a", Type: typeInt64, Indexed: true, PlainIndex: true}
	var dense []int64
	for i := int64(0); i < 2*keyTagRunMin; i++ {
		dense = append(dense, exactDoubleLimit-keyTagRunMin+i)
	}
	q, ok := keyTagUnionQuery(cm, "__adbc_ktag_a", keyValues(dense...), utcZone)
	if first := strconv.FormatInt(dense[0], 10); !ok || !strings.HasPrefix(q, "@__adbc_ktag_a:{"+first+"|") || strings.Count(q, "|") != len(dense)-1 {
		t.Fatalf("%v %s", ok, q)
	}
	if q, ok := keyTagUnionQuery(cm, "__adbc_ktag_a", keyValues(dense[:len(dense)/2+1]...), utcZone); !ok || !strings.HasPrefix(q, "(@a:[") {
		t.Fatalf("keys within ±2^53 lost their range: %v %s", ok, q)
	}
}

// A native join lookup on a mirrored key accepts integer keys outside ±2^53,
// whose TAG terms are exact; without the mirror it still refuses them, and a
// non-integer key outside that range is refused either way.
func TestNativeLookupWideKeysUseTagMirror(t *testing.T) {
	ctx := context.Background()
	view := keyTagTestTable()
	mirrored, plain, _ := mirroredStores()
	pairs := []equiPair{{left: &ColumnRef{Name: "l"}, right: &ColumnRef{Name: "f.a"}}}
	wide := int64(9007199254740993)
	for _, s := range []*store{mirrored, plain} {
		e := &executor{store: s}
		env := e.newEnv(ctx, map[string]ColType{"l": typeInt64}, nil)
		left := []map[string]Value{{"l": intValue(typeInt64, wide)}, {"l": intValue(typeInt64, 7)}}
		got, err := e.nativeJoinLookups(ctx, env, pairs, left, view, wherePlan{query: "*"})
		if err != nil {
			t.Fatal(err)
		}
		if s == plain {
			if got.query != "*" {
				t.Fatal("unsafe large integer Search equality was introduced", got.query)
			}
			continue
		}
		if got.query != "@__adbc_ktag_a:{7|9007199254740993}" {
			t.Fatal(got.query)
		}
		env = e.newEnv(ctx, map[string]ColType{"l": typeFloat64}, nil)
		left = []map[string]Value{{"l": floatValue(typeFloat64, float64(wide+1))}}
		if got, err := e.nativeJoinLookups(ctx, env, pairs, left, view, wherePlan{query: "*"}); err != nil || got.query != "*" {
			t.Fatal("a wide DOUBLE key was looked up on the mirror", got.query, err)
		}
	}
}

// indexFields counts the attributes of FT.CREATE arguments and names the
// columns that have a TAG key mirror.
func indexFields(args []any) (fields int, mirrored []string) {
	for i, arg := range args {
		switch arg {
		case "NUMERIC", "TAG":
			fields++
		case "AS":
			if name, _ := args[i+1].(string); strings.HasPrefix(name, keyTagPrefix) {
				mirrored = append(mirrored, strings.TrimPrefix(name, keyTagPrefix))
			}
		}
	}
	return fields, mirrored
}

// #862: TAG key mirrors fill a new Flex plain index only up to
// flexIndexFieldBudget attributes, on the leading eligible integer columns,
// so every layout of a table mirrors the same columns. A narrow table keeps
// a mirror on every integer column; a table already past the budget gets none.
func TestKeyTagMirrorFieldBudget(t *testing.T) {
	prefix := snapshotRows(strings.Repeat("a", 32))
	table := func(ints int, strs int) *tableMeta {
		meta := &tableMeta{PlainIndex: true, KeyPrefix: prefix}
		for i := range strs {
			meta.Columns = append(meta.Columns, columnMeta{Name: "s" + strconv.Itoa(i), Type: typeString, Indexed: true})
		}
		for i := range ints {
			meta.Columns = append(meta.Columns, columnMeta{Name: "p" + strconv.Itoa(i), Type: typeInt64, Indexed: true})
		}
		// An unindexed column takes no attribute.
		meta.Columns = append(meta.Columns, columnMeta{Name: "x", Type: typeInt64})
		return meta
	}
	names := func(n int) []string {
		var out []string
		for i := range n {
			out = append(out, "p"+strconv.Itoa(i))
		}
		return out
	}
	for _, tc := range []struct {
		name            string
		meta            *tableMeta
		fields, mirrors int
	}{
		// __rowid, the deletion marker and 17 columns, each mirrored: TPC-H's widest.
		{"narrow", table(16, 1), 2 + 17 + 16, 16},
		// TestSQLWideHashFetchBothAPIs: id, label and p0..p61 (63 integers).
		// Before the budget it had 129 attributes.
		{"wide", table(63, 1), flexIndexFieldBudget, flexIndexFieldBudget - 2 - 64},
		{"at the budget", table(44, 0), flexIndexFieldBudget, 44},
		{"one past", table(45, 0), flexIndexFieldBudget, 43},
		{"no room", table(88, 0), flexIndexFieldBudget, 0},
		{"past the budget", table(100, 0), 102, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			args := indexCreateArgs(tc.meta)
			fields, mirrored := indexFields(args)
			if fields != tc.fields || !slices.Equal(mirrored, names(tc.mirrors)) {
				t.Fatalf("%d attributes, mirrors %v; want %d and the first %d integer columns", fields, mirrored, tc.fields, tc.mirrors)
			}
			if keyTagMirrorBudget(tc.meta) < tc.mirrors {
				t.Fatalf("budget %d below %d mirrors", keyTagMirrorBudget(tc.meta), tc.mirrors)
			}
			// Another layout of the same table (a compaction output, a new
			// segment) mirrors the same columns.
			other := *tc.meta
			other.KeyPrefix = snapshotRows(strings.Repeat("b", 32))
			if _, again := indexFields(indexCreateArgs(&other)); !slices.Equal(again, mirrored) {
				t.Fatalf("another layout mirrors %v, want %v", again, mirrored)
			}
			// A RAM index of the table has the same attributes and mirrors (#677).
			ram := *tc.meta
			ram.PlainIndex = false
			if fields, again := indexFields(indexCreateArgs(&ram)); fields != tc.fields || !slices.Equal(again, mirrored) {
				t.Fatalf("RAM: %d attributes, mirrors %v; want %d and %v", fields, again, tc.fields, mirrored)
			}
		})
	}
	// The imported source key takes one attribute on RAM. Flex reads it
	// from HASHes and leaves the same mirror budget as a table without it.
	for _, plain := range []bool{false, true} {
		meta := table(63, 1)
		meta.SnapshotSourceKey, meta.PlainIndex = true, plain
		wantMirrors := flexIndexFieldBudget - 2 - 64
		if !plain {
			wantMirrors--
		}
		if fields, mirrored := indexFields(indexCreateArgs(meta)); fields != flexIndexFieldBudget || !slices.Equal(mirrored, names(wantMirrors)) {
			t.Fatalf("with a source key, plain=%v: %d attributes, mirrors %v", plain, fields, mirrored)
		}
	}
	// On RAM only managed tables get mirrors: the others' integer fields need
	// not hold the driver's canonical decimal text.
	for name, kind := range map[string]func(*tableMeta){
		"live":      func(m *tableMeta) { m.Live = true },
		"unmanaged": func(m *tableMeta) { m.Unmanaged = true },
		"adopted":   func(m *tableMeta) { m.Adopted = true },
		"key rows":  func(m *tableMeta) { m.KeyRows = true },
		"foreign":   func(m *tableMeta) { m.Foreign = true },
		"app index": func(m *tableMeta) { m.AppIndex = true },
	} {
		meta := table(16, 1)
		meta.PlainIndex = false
		kind(meta)
		if _, mirrored := indexFields(indexCreateArgs(meta)); len(mirrored) != 0 || keyTagMirrorBudget(meta) != 0 {
			t.Errorf("RAM %s table mirrors %v", name, mirrored)
		}
	}
}
