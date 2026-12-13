// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"io"
	"strings"
	"testing"
)

func TestArrowDimensionReuseKeepsExactRead(t *testing.T) {
	base := &tableMeta{Schema: "public", Name: "dates", KeyPrefix: "dates:"}
	where := &Binary{Op: ">=", L: &ColumnRef{Name: "dates.k"}, R: &Literal{V: intValue(typeInt64, 42)}}
	page := &colStore{
		n: 3, ix: map[string]int{"dates.k": 0},
		cols: []storedCol{newStoredCol("dates.k", typeInt64)},
	}
	page.cols[0].put(0, intValue(typeInt64, 42))
	page.cols[0].put(1, nullValue(typeInt64))
	page.cols[0].put(2, intValue(typeInt64, 42))
	loaded := &arrowDimensionRead{table: base, where: where, query: "*"}
	if !loaded.capture(page) {
		t.Fatal("three integer rows exceeded the reuse limit")
	}
	var memo arrowDimensionMemo
	memo.save(loaded)
	get := func(table *tableMeta, pred Expr, pin *snapshotPin, schema *colStore) *arrowDimensionRead {
		got, _ := memo.find(&arrowDimensionRead{table: table, where: pred, pin: pin, query: "*"}, schema)
		return got
	}
	same := *base
	previous := get(&same, where, nil, page)
	if previous != loaded || previous.rows != 3 {
		t.Fatalf("identical read missed: %v", previous)
	}
	if err := previous.replay(context.Background(), func(got *colStore) error {
		for i := range got.n {
			v, ok := got.cols[0].value(i)
			if !ok || v.Null != (i == 1) || !v.Null && v.I != 42 {
				t.Errorf("row %d changed: %#v", i, v)
			}
		}
		return io.EOF
	}); err != io.EOF {
		t.Fatalf("consumer error changed: %v", err)
	}

	other := *base
	other.KeyPrefix = "other:"
	if get(&other, where, nil, page) != nil || get(base, nil, nil, page) != nil ||
		get(base, where, &snapshotPin{}, page) != nil ||
		get(base, where, nil, &colStore{cols: []storedCol{newStoredCol("dates.k", typeString)}}) != nil {
		t.Fatal("reuse accepted a different table, predicate, snapshot, or projected type")
	}
}

func TestArrowDimensionReuseRejectsOversizedRead(t *testing.T) {
	page := &colStore{n: 1, cols: []storedCol{newStoredCol("label", typeString)}}
	page.cols[0].put(0, stringValue(strings.Repeat("x", arrowDimensionReuseEntryBytes)))
	var read arrowDimensionRead
	if read.capture(page) || len(read.pages) != 0 || read.rows != 0 || read.bytes != 0 {
		t.Fatal("retained an over-budget page")
	}
}
