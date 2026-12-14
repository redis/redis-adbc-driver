// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"fmt"
	"maps"
	"math"
	"math/big"
	"reflect"
	"slices"
	"testing"
)

// starDimRowsFromBuckets is the retained form of rows given by bucket key
// (starRowKey strings, or a test's bucket names), in key order.
func starDimRowsFromBuckets(buckets map[string][]map[string]Value) *starDimRows {
	d := newStarDimRows()
	for _, key := range slices.Sorted(maps.Keys(buckets)) {
		for _, row := range buckets[key] {
			d.addKeyed(starKeyFromRowKey(key), row, nil)
		}
	}
	return d
}

// starDimRowsBuckets is the inverse: new maps of the live rows by key text.
func starDimRowsBuckets(d *starDimRows) map[string][]map[string]Value {
	if d == nil {
		return nil
	}
	out := map[string][]map[string]Value{}
	_ = d.eachKey(func(k starKey, head int32) error {
		key := k.text()
		for r := head; r >= 0; r = d.next[r] {
			out[key] = append(out[key], d.rowMap(int(r)))
		}
		return nil
	})
	return out
}

// editStarDimRows rebuilds a dimension's rows after edit changes each one.
func editStarDimRows(dim *starDimension, edit func(map[string]Value)) {
	buckets := starDimRowsBuckets(dim.rows)
	for _, rows := range buckets {
		for _, row := range rows {
			edit(row)
		}
	}
	dim.rows = starDimRowsFromBuckets(buckets)
}

// Every value comes back exactly as it was added, typed or not, with its
// NULL flag, its row's missing columns and keep's column limit.
func TestStarDimRowsReturnExactValues(t *testing.T) {
	dec := decimalType(15, 2)
	ts := ColType{Kind: KindTimestamp, Unit: 3, TZ: "UTC"}
	nan := Value{T: typeFloat64, F: math.NaN()}
	negZero := Value{T: typeFloat64, F: math.Copysign(0, -1)}
	rows := []map[string]Value{
		{"k": intValue(typeInt64, 1), "i": intValue(typeInt32, 7), "s": stringValue("a"), "d": {T: dec, D: big.NewInt(1234)}, "f": {T: typeFloat64, F: 1.5}, "t": {T: ts, I: 99}, "drop": stringValue("x")},
		{"k": intValue(typeInt64, 2), "i": nullValue(typeInt32), "s": nullValue(typeString), "d": nullValue(dec), "f": nan, "t": nullValue(ts)},
		// A second type and an extra payload field turn columns into Values.
		{"k": intValue(typeInt64, 3), "i": intValue(typeInt64, 8), "s": {T: typeString, S: "b", I: 4}, "f": negZero, "late": boolValue(true)},
		{"k": intValue(typeInt64, 1), "i": intValue(typeInt32, 9), "s": stringValue(string([]byte{'a', 0, 'b'})), "d": {T: dec, D: big.NewInt(-5)}, "f": {T: typeFloat64, F: 2}, "t": {T: ts, I: -1}, "interval": {T: ColType{Kind: KindInterval}, Months: 1, Days: 2, I: 3}},
	}
	if !slices.Contains([]byte(rows[3]["s"].S), 0) {
		t.Fatal("fixture lacks a zero byte")
	}
	keep := map[string]bool{"k": true, "i": true, "s": true, "d": true, "f": true, "t": true, "late": true, "interval": true}
	d := newStarDimRows()
	for _, row := range rows {
		d.add(row, []string{"k"}, keep)
	}
	if d.n != len(rows) || d.live != len(rows) || d.keys() != 3 {
		t.Fatalf("rows %d live %d keys %d", d.n, d.live, d.keys())
	}
	for r, row := range rows {
		want := maps.Clone(row)
		delete(want, "drop")
		got := d.rowMap(r)
		if len(got) != len(want) || d.width(r) != len(want) {
			t.Fatalf("row %d columns: got %v want %v", r, got, want)
		}
		for k, w := range want {
			g, ok := got[k]
			same := ok && (g == w || k == "f" && math.IsNaN(w.F) && math.IsNaN(g.F) && g.T == w.T && !g.Null)
			if !same || k == "f" && math.Float64bits(g.F) != math.Float64bits(w.F) {
				t.Fatalf("row %d column %s: got %#v want %#v", r, k, g, w)
			}
		}
	}
	if c := d.column("i"); c.kind != colValues {
		t.Fatal("a second integer type kept the typed column")
	}
	if c := d.column("t"); c.kind != colInts || !rowBit(c.null, 1) || !rowBit(c.absent, 2) {
		t.Fatalf("timestamp column: kind %d", c.kind)
	}
	if c := d.column("drop"); c != nil {
		t.Fatal("keep's excluded column retained")
	}
	// Chains keep insertion order per key.
	var order []int32
	for r := d.lookup(map[string]Value{"f.k": intValue(typeInt16, 1)}, []string{"f.k"}); r >= 0; r = d.next[r] {
		order = append(order, r)
	}
	if !reflect.DeepEqual(order, []int32{0, 3}) {
		t.Fatalf("key 1 rows %v", order)
	}
}

// Canonical keys match exactly when starRowKey strings do, across integer,
// decimal, float, string, NULL and two-column keys, and text rebuilds them.
func TestStarKeyMatchesStarRowKey(t *testing.T) {
	dec := decimalType(10, 2)
	values := []Value{
		intValue(typeInt64, 1), intValue(typeInt16, 1), boolValue(true), {T: dec, D: big.NewInt(100)}, {T: dec, D: big.NewInt(150)},
		{T: typeFloat64, F: 1}, {T: typeFloat64, F: 1.5}, {T: typeFloat64, F: math.NaN()}, {T: typeFloat64, F: 1e16},
		intValue(typeInt64, math.MinInt64), intValue(typeInt64, math.MaxInt64), intValue(typeInt64, 0), {T: dec, D: big.NewInt(-0)},
		stringValue("n1"), stringValue("1:n1"), stringValue(""), stringValue(string([]byte{0})), nullValue(typeInt64),
		{T: typeDate, I: 19000}, {T: dec, D: new(big.Int).Lsh(big.NewInt(1), 70)},
	}
	type keyed struct {
		s  string
		k  starKey
		ok bool
	}
	for _, cols := range [][]string{{"a"}, {"a", "b"}, {"a", "b", "c"}} {
		var all []keyed
		for _, a := range values {
			for _, b := range values[:6] {
				row := map[string]Value{"a": a, "b": b, "c": a}
				s, ok := starRowKey(row, cols)
				k, kok := starKeyOf(row, cols)
				if ok != kok {
					t.Fatalf("%v %v: ok %v canonical ok %v", cols, row, ok, kok)
				}
				if !ok {
					continue
				}
				if k.text() != s || starKeyFromRowKey(s) != k {
					t.Fatalf("%v %v: text %q key %q parsed %+v canonical %+v", cols, row, k.text(), s, starKeyFromRowKey(s), k)
				}
				all = append(all, keyed{s, k, ok})
			}
		}
		for _, x := range all {
			for _, y := range all {
				if (x.s == y.s) != (x.k == y.k) {
					t.Fatalf("%q %q: string equality %v canonical %v", x.s, y.s, x.s == y.s, x.k == y.k)
				}
			}
		}
	}
	if k := starKeyFromRowKey("one"); k != (starKey{s: "one"}) {
		t.Fatalf("bucket name parsed as %+v", k)
	}
	if _, ok := starKeyOf(map[string]Value{}, []string{"a"}); ok {
		t.Fatal("missing column keyed")
	}
}

// drop unlinks dead rows from their chains, removes emptied keys and keeps
// the rest in order; each skips dead rows.
func TestStarDimRowsDrop(t *testing.T) {
	d := newStarDimRows()
	for i := range 6 {
		d.add(map[string]Value{"k": intValue(typeInt64, int64(i%2)), "v": intValue(typeInt64, int64(i))}, []string{"k"}, nil)
	}
	d.add(map[string]Value{"k": stringValue("x"), "v": intValue(typeInt64, 6)}, []string{"k"}, nil)
	if n := d.drop(func(r int) bool { return r == 0 || r == 3 || r == 6 }); n != 3 {
		t.Fatalf("dropped %d", n)
	}
	if d.live != 4 || d.keys() != 2 {
		t.Fatalf("live %d keys %d", d.live, d.keys())
	}
	var live []int
	d.each(func(r int) bool { live = append(live, r); return true })
	if !reflect.DeepEqual(live, []int{1, 2, 4, 5}) {
		t.Fatalf("live rows %v", live)
	}
	chain := func(k int64) (rows []int32) {
		for r := d.find(starKey{ints: 1, a: k}); r >= 0; r = d.next[r] {
			rows = append(rows, r)
		}
		return rows
	}
	if !reflect.DeepEqual(chain(0), []int32{2, 4}) || !reflect.DeepEqual(chain(1), []int32{1, 5}) || d.find(starKey{s: "1:sx"}) != -1 {
		t.Fatalf("chains %v %v", chain(0), chain(1))
	}
}

// Fact and dimension keys of different integer, decimal and float types
// join as the string buckets did.
func TestStarDimRowsLookupAcrossTypes(t *testing.T) {
	dec := decimalType(12, 2)
	for _, c := range []struct {
		dim, fact Value
		match     bool
	}{
		{intValue(typeInt32, 5), intValue(typeInt64, 5), true},
		{intValue(typeInt32, 5), Value{T: dec, D: big.NewInt(500)}, true},
		{intValue(typeInt32, 5), Value{T: typeFloat64, F: 5}, true},
		{intValue(typeInt32, 5), Value{T: dec, D: big.NewInt(501)}, false},
		{Value{T: dec, D: big.NewInt(150)}, Value{T: typeFloat64, F: 1.5}, true},
		{stringValue("n5"), intValue(typeInt64, 5), false},
		{intValue(typeInt32, 5), nullValue(typeInt64), false},
	} {
		d := newStarDimRows()
		d.add(map[string]Value{"d": c.dim}, []string{"d"}, nil)
		got := d.lookup(map[string]Value{"f": c.fact}, []string{"f"}) == 0
		want := false
		if a, ok := starRowKey(map[string]Value{"d": c.dim}, []string{"d"}); ok {
			b, ok := starRowKey(map[string]Value{"f": c.fact}, []string{"f"})
			want = ok && a == b
		}
		if got != c.match || want != c.match {
			t.Fatalf("%v ⋈ %v: got %v string buckets %v want %v", c.dim, c.fact, got, want, c.match)
		}
	}
}

// Retained rows hold no map per row: adding a row of typed columns
// allocates only amortized column growth.
func TestStarDimRowsAddAllocation(t *testing.T) {
	d := newStarDimRows()
	row := map[string]Value{"k": intValue(typeInt64, 1), "v": {T: typeDate, I: 3}, "s": stringValue("x"), rowIDField: intValue(typeInt64, 9)}
	keep := map[string]bool{"k": true, "v": true, "s": true}
	i := int64(0)
	n := testing.AllocsPerRun(4096, func() {
		i++
		row["k"] = intValue(typeInt64, i%64)
		d.add(row, []string{"k"}, keep)
	})
	if n > 0.1 {
		t.Fatalf("%.2f allocations per retained row", n)
	}
	if d.column(rowIDField) != nil || len(d.skip) != 1 {
		t.Fatal("excluded column retained")
	}
}

func BenchmarkStarDimRowsRetain(b *testing.B) {
	rows := make([]map[string]Value, 4096)
	for i := range rows {
		rows[i] = map[string]Value{"o.key": intValue(typeInt64, int64(i)), "o.date": {T: typeDate, I: int64(i % 2400)}, rowIDField: intValue(typeInt64, int64(i))}
	}
	keep := map[string]bool{"o.key": true, "o.date": true}
	b.Run("maps", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			buckets := map[string][]map[string]Value{}
			for _, row := range rows {
				k, _ := starRowKey(row, []string{"o.key"})
				out := make(map[string]Value, 2)
				for name, v := range row {
					if keep[name] {
						out[name] = v
					}
				}
				buckets[k] = append(buckets[k], out)
			}
		}
	})
	b.Run("columns", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			d := newStarDimRows()
			for _, row := range rows {
				d.add(row, []string{"o.key"}, keep)
			}
		}
	})
}

// The probe over retained rows returns what the string-bucket chained merge
// returned, row for row, with duplicate keys, NULL keys and outer misses.
func TestStarDimRowsProbeMatchesBuckets(t *testing.T) {
	ctx := context.Background()
	dim := func(n, dup int, outer bool) (starDimension, map[string][]map[string]Value) {
		d := starDimension{factCols: []string{fmt.Sprintf("f.k%d", n)}, dimCols: []string{fmt.Sprintf("d%d.k", n)}, outer: outer}
		buckets := map[string][]map[string]Value{}
		for i := range 4 {
			for j := range dup {
				row := map[string]Value{d.dimCols[0]: intValue(typeInt64, int64(i)), fmt.Sprintf("d%d.v", n): intValue(typeInt64, int64(10*i+j))}
				if j == 1 {
					row[fmt.Sprintf("d%d.only", n)] = stringValue("second")
				}
				k, _ := starRowKey(row, d.dimCols)
				buckets[k] = append(buckets[k], row)
			}
		}
		d.rows = starDimRowsFromBuckets(buckets)
		return d, buckets
	}
	a, ab := dim(0, 2, false)
	b, bb := dim(1, 3, true)
	shape := &starShape{dims: []starDimension{a, b}}
	for _, fact := range []map[string]Value{
		{"f.k0": intValue(typeInt64, 1), "f.k1": intValue(typeInt64, 2)},
		{"f.k0": intValue(typeInt64, 1), "f.k1": intValue(typeInt64, 9)},
		{"f.k0": intValue(typeInt64, 1), "f.k1": nullValue(typeInt64)},
		{"f.k0": intValue(typeInt64, 7), "f.k1": intValue(typeInt64, 2)},
	} {
		var want []map[string]Value
		var probe func(int, map[string]Value)
		probe = func(d int, row map[string]Value) {
			if d == 2 {
				want = append(want, row)
				return
			}
			dim := shape.dims[d]
			k, ok := starRowKey(row, dim.factCols)
			matches := []map[string]Value(nil)
			if ok {
				matches = []map[string][]map[string]Value{ab, bb}[d][k]
			}
			if len(matches) == 0 && dim.outer {
				probe(d+1, maps.Clone(row))
				return
			}
			for _, r := range matches {
				probe(d+1, mergeRows(row, r))
			}
		}
		probe(0, fact)
		var got []map[string]Value
		if err := newStarRowProbe(shape).row(ctx, fact, func(row map[string]Value) error { got = append(got, row); return nil }); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("fact %v: got %v want %v", fact, got, want)
		}
	}
}
