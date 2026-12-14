// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"math/big"
	"testing"
)

func testRoundedDecimalCall(left, right string, scale int64) *Func {
	return &Func{Name: "ROUND", Args: []Expr{
		&Binary{Op: "/", L: &ColumnRef{Name: left}, R: &ColumnRef{Name: right}},
		&Literal{V: intValue(typeInt64, scale)},
	}}
}

func sameRoundedValue(a, b Value) bool {
	if a.T != b.T || a.Null != b.Null {
		return false
	}
	if a.Null {
		return true
	}
	return a.D != nil && b.D != nil && a.D.Cmp(b.D) == 0
}

func TestRoundedDecimalProjectionExact(t *testing.T) {
	items := []planItem{
		{expr: testRoundedDecimalCall("x", "y", 2)},
		{expr: testRoundedDecimalCall("x2", "y", 2)},
		{expr: testRoundedDecimalCall("x", "y", 3)},
	}
	types := map[string]ColType{"x": decimalType(19, 0), "x2": decimalType(19, 0), "y": decimalType(19, 0)}
	p := bindRoundedDecimalProjection(items, types)
	if p == nil {
		t.Fatal("ordinary rounded decimal items did not bind")
	}
	env := &evalEnv{types: types, roundedDecimals: p}
	for _, pair := range []struct {
		x, y int64
	}{
		{2020049999999999999, 2010000000000000000},
		{-2020049999999999999, 2010000000000000000},
		{2020049999999999999, -2010000000000000000},
		{0, 2010000000000000000},
	} {
		env.row = map[string]Value{
			"x":  decimalValue(big.NewInt(pair.x), 19, 0),
			"x2": decimalValue(big.NewInt(pair.x), 19, 0),
			"y":  decimalValue(big.NewInt(pair.y), 19, 0),
		}
		for range 2 {
			got, err := evalItems(env, items)
			if err != nil {
				t.Fatal(err)
			}
			for i, it := range items {
				want, err := env.eval(it.expr)
				if err != nil || !sameRoundedValue(got[i], want) {
					t.Fatalf("item %d differed: %v", i, err)
				}
			}
		}
	}
	if p.hits != 16 || len(p.values) != 8 {
		t.Fatalf("cross-site memo produced %d hits and %d keys", p.hits, len(p.values))
	}
	// A runtime type change still follows ordinary arithmetic and cannot reuse
	// a coefficient that was evaluated with a different scale or precision.
	env.row["x"] = decimalValue(big.NewInt(0), 30, 2)
	got, err := evalItems(env, items)
	want, wantErr := env.eval(items[0].expr)
	if err != nil || wantErr != nil || !sameRoundedValue(got[0], want) || len(p.values) != 10 {
		t.Fatalf("runtime type was not isolated: %v, %v", err, wantErr)
	}
}

func TestRoundedDecimalProjectionFallback(t *testing.T) {
	item := planItem{expr: testRoundedDecimalCall("x", "y", 2)}
	types := map[string]ColType{"x": decimalType(38, 2), "y": decimalType(38, 2)}
	p := bindRoundedDecimalProjection([]planItem{item}, types)
	env := &evalEnv{types: types, roundedDecimals: p}
	for _, row := range []map[string]Value{
		{"y": decimalValue(big.NewInt(0), 38, 2)},
		{"x": nullValue(types["x"]), "y": decimalValue(big.NewInt(0), 38, 2)},
		{"x": decimalValue(big.NewInt(100), 38, 2), "y": decimalValue(big.NewInt(0), 38, 2)},
		{"x": decimalValue(new(big.Int).Lsh(big.NewInt(1), 120), 38, 2), "y": decimalValue(big.NewInt(100), 38, 2)},
	} {
		env.row = row
		for range 2 {
			want, wantErr := env.eval(item.expr)
			got, gotErr := evalItems(env, []planItem{item})
			if wantErr != nil {
				if gotErr == nil || gotErr.Error() != invalidArg(wantErr).Error() {
					t.Fatalf("ordinary error was replaced: %v, %v", gotErr, wantErr)
				}
			} else if gotErr != nil || len(got) != 1 || !sameRoundedValue(got[0], want) {
				t.Fatalf("ordinary fallback differed: %v", gotErr)
			}
		}
	}
	if p.attempts != 0 || len(p.values) != 0 {
		t.Fatal("fallback tried to cache an inadmissible value")
	}
	outer := testRoundedDecimalCall("x", "y", 2)
	outer.Args[0].(*Binary).L.(*ColumnRef).Outer = 1
	dynamicScale := testRoundedDecimalCall("x", "y", 2)
	dynamicScale.Args[1] = &ColumnRef{Name: "x"}
	alias := decimalType(38, 2)
	alias.Alias = "a_domain"
	for _, expr := range []Expr{outer, dynamicScale} {
		if bindRoundedDecimalProjection([]planItem{{expr: expr}}, types) != nil {
			t.Fatal("admitted an unsupported call")
		}
	}
	if bindRoundedDecimalProjection([]planItem{item}, map[string]ColType{"x": alias, "y": types["y"]}) != nil {
		t.Fatal("admitted a numeric alias")
	}
}

func TestRoundedDecimalProjectionCapacity(t *testing.T) {
	items := []planItem{{expr: testRoundedDecimalCall("x", "y", 2)}}
	types := map[string]ColType{"x": decimalType(38, 2), "y": decimalType(38, 2)}
	for _, fill := range []bool{false, true} {
		p := bindRoundedDecimalProjection(items, types)
		env := &evalEnv{types: types, roundedDecimals: p}
		for i := range roundedDecimalProjectionEntries + 7 {
			env.row = map[string]Value{
				"x": decimalValue(big.NewInt(200), 38, 2),
				"y": decimalValue(big.NewInt(int64(i+1)), 38, 2),
			}
			if _, err := evalItems(env, items); err != nil {
				t.Fatal(err)
			}
			if fill && i%16 == 0 {
				if _, err := evalItems(env, items); err != nil {
					t.Fatal(err)
				}
			}
		}
		if fill {
			if p.disabled || len(p.values) != roundedDecimalProjectionEntries {
				t.Fatal("repeated input did not cap the memo")
			}
		} else if !p.disabled || p.attempts != roundedDecimalProjectionTrial || len(p.values) != 0 {
			t.Fatal("unique input did not disable the memo at the trial bound")
		}
	}
}
