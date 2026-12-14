// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"maps"
	"math/big"
	"reflect"
	"strings"
	"testing"
)

func TestCompactJoinedScalarRowsStableValues(t *testing.T) {
	var h joinedScalarRows
	write := starRowSink(h.capture)
	quantityType := decimalType(20, 2)
	row := map[string]Value{
		"id":       intValue(typeInt64, 3),
		"quantity": decimalValue(big.NewInt(-125), 20, 2),
		"label":    stringValue("first"),
	}
	want := []map[string]Value{maps.Clone(row), maps.Clone(row)}
	if err := write(row); err != nil {
		t.Fatal(err)
	}
	if err := write(row); err != nil {
		t.Fatal(err)
	}
	row["id"] = intValue(typeInt64, 2)
	row["quantity"] = nullValue(quantityType)
	delete(row, "label")
	want = append(want, maps.Clone(row))
	if err := write(row); err != nil {
		t.Fatal(err)
	}
	clear(row)
	if h.promoted || h.store.n != len(want) {
		t.Fatal("plain retained values did not stay compact")
	}
	for _, i := range []int{0, 1, 2, 0, 2} {
		if got := h.rowAt(i); !reflect.DeepEqual(got, want[i]) {
			t.Fatalf("row %d changed: got %+v, want %+v", i, got, want[i])
		}
	}
}

func TestCompactJoinedScalarRowsMaterializeOnRefusal(t *testing.T) {
	var h joinedScalarRows
	row := map[string]Value{"id": intValue(typeInt64, 42)}
	for range compactJoinedScalarMaxRows {
		if err := h.capture(row); err != nil {
			t.Fatal(err)
		}
	}
	if h.promoted {
		t.Fatal("capture promoted before reaching its cap")
	}
	row["id"] = intValue(typeInt64, 43)
	row["late"] = nullValue(typeInt64)
	if err := h.capture(row); err != nil {
		t.Fatal(err)
	}
	delete(row, "late")
	row["id"] = intValue(typeInt64, 44)
	if err := h.capture(row); err != nil {
		t.Fatal(err)
	}
	materialized := h.materialize()
	if !h.promoted || len(materialized) != compactJoinedScalarMaxRows+2 || h.store.n != 0 {
		t.Fatal("cap fallback lost rows or kept speculative state")
	}
	for i, got := range materialized[:compactJoinedScalarMaxRows] {
		if got["id"].I != 42 {
			t.Fatalf("old row %d changed", i)
		}
	}
	if late := materialized[compactJoinedScalarMaxRows]; len(late) != 2 || late["id"].I != 43 || !late["late"].Null {
		t.Fatal("promotion lost the current row")
	}
	if last := materialized[compactJoinedScalarMaxRows+1]; len(last) != 1 || last["id"].I != 44 {
		t.Fatal("promotion did not retain the last row in order")
	}

	for _, invalid := range []Value{
		stringValue(strings.Repeat("x", 129)),
		decimalValue(new(big.Int).Lsh(big.NewInt(1), 256), 80, 0),
		{T: ColType{Kind: KindRecord}, rec: &[]Value{intValue(typeInt64, 1)}},
	} {
		candidate := &joinedScalarRows{}
		row = map[string]Value{"unsupported": invalid}
		if err := candidate.capture(row); err != nil {
			t.Fatal(err)
		}
		delete(row, "unsupported")
		if !candidate.promoted || len(candidate.maps) != 1 || candidate.maps[0]["unsupported"] != invalid {
			t.Fatal("unsafe value did not fall back to original map retention")
		}
	}
}

func TestCompactJoinedScalarRowsFilterClonesKeptOnly(t *testing.T) {
	var h joinedScalarRows
	keys := []int64{9, 2, 2, 5}
	for _, k := range keys {
		if err := h.capture(map[string]Value{"k": intValue(typeInt64, k)}); err != nil {
			t.Fatal(err)
		}
	}
	env := &evalEnv{ctx: context.Background(), types: map[string]ColType{"k": typeInt64}}
	predicate := &Binary{Op: "<", L: &ColumnRef{Name: "k"}, R: &Literal{V: intValue(typeInt64, 6)}}
	got, err := h.filter(env, predicate)
	if err != nil || len(got) != 3 {
		t.Fatalf("unexpected filter output: %+v %v", got, err)
	}
	h.rowAt(0)["k"] = intValue(typeInt64, -1)
	for i, row := range got {
		if row["k"].I != keys[i+1] {
			t.Fatalf("kept row %d lost its original value", i)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	env.ctx = ctx
	if rows, err := h.filter(env, predicate); rows != nil || err == nil {
		t.Fatalf("cancelled residual returned %+v %v", rows, err)
	}
}
