// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"math/big"
	"reflect"
	"strings"
	"testing"
)

func rollupProduct(coalesce bool, reverse bool) Expr {
	var left, right Expr = &ColumnRef{Name: "price"}, &ColumnRef{Name: "units"}
	if reverse {
		left, right = right, left
	}
	var expr Expr = &Binary{Op: "*", L: left, R: right}
	if coalesce {
		expr = &Func{Name: "COALESCE", Args: []Expr{expr, &Literal{V: intValue(typeInt32, 0)}}}
	}
	return expr
}

func TestRollupPreparedInputMatchesScalarNumericSemantics(t *testing.T) {
	for _, typ := range []ColType{decimalType(18, 2), decimalType(76, 17), decimalType(0, 0), typeInt16, typeInt32, typeInt64} {
		for _, coalesce := range []bool{false, true} {
			for _, reverse := range []bool{false, true} {
				expr := rollupProduct(coalesce, reverse)
				types := map[string]ColType{"price": typ, "units": typeInt64}
				p := compileRollupInput(expr, types)
				if p == nil {
					t.Fatalf("not prepared: %v coalesce=%v reverse=%v", typ, coalesce, reverse)
				}
				for _, n := range []int64{0, 125, -125, math.MaxInt64, math.MinInt64} {
					price := intValue(typ, n)
					if typ.Kind == KindDecimal {
						price = decimalValue(big.NewInt(n), typ.Precision, typ.Scale)
					}
					for _, row := range []map[string]Value{
						{"price": price, "units": intValue(typeInt64, 3)},
						{"price": price, "units": intValue(typeInt64, -1)},
						{"price": price, "units": nullValue(typeInt64)},
						{"price": nullValue(typ), "units": intValue(typeInt64, 2)},
						{"units": intValue(typeInt64, 2)}, {},
					} {
						env := &evalEnv{ctx: context.Background(), exec: &executor{cache: newExecCache()}, row: row, types: types}
						before := price.Text()
						want, wantErr := env.eval(expr)
						got, err := p.value(env)
						if (err == nil) != (wantErr == nil) || err != nil && err.Error() != wantErr.Error() {
							t.Fatalf("%v: errors %v / %v", row, err, wantErr)
						}
						if err == nil && !reflect.DeepEqual(got, want) {
							t.Fatalf("%v: prepared=%#v scalar=%#v", row, got, want)
						}
						if price.Text() != before {
							t.Fatal("prepared arithmetic mutated its source")
						}
					}
				}
			}
		}
	}
}

func TestRollupPreparedInputRuntimeScaleAndPromotedPrecision(t *testing.T) {
	expr := rollupProduct(true, false)
	types := map[string]ColType{"price": decimalType(18, 2), "units": typeInt64}
	p := compileRollupInput(expr, types)
	large, _ := new(big.Int).SetString(strings.Repeat("9", 70), 10)
	for _, price := range []Value{decimalValue(large, 76, 9), decimalValue(big.NewInt(-12345), 76, 4)} {
		env := &evalEnv{types: types, row: map[string]Value{"price": price, "units": intValue(typeInt64, -17)}}
		got, err := p.value(env)
		want, wantErr := env.eval(expr)
		if (err == nil) != (wantErr == nil) || err != nil && err.Error() != wantErr.Error() || err == nil && !reflect.DeepEqual(got, want) {
			t.Fatalf("runtime precision/scale: %#v %v / %#v %v", got, err, want, wantErr)
		}
	}
}

func TestRollupPreparedInputsConservativeFallback(t *testing.T) {
	types := map[string]ColType{"price": decimalType(18, 2), "units": typeInt64, "float": typeFloat64}
	unsupported := []Expr{
		&Binary{Op: "/", L: &ColumnRef{Name: "price"}, R: &ColumnRef{Name: "units"}},
		&Binary{Op: "*", L: &ColumnRef{Name: "float"}, R: &ColumnRef{Name: "units"}},
		&Binary{Op: "*", L: &ColumnRef{Name: "price", Outer: 1}, R: &ColumnRef{Name: "units"}},
		&Binary{Op: "*", L: &ColumnRef{Name: "missing"}, R: &ColumnRef{Name: "units"}},
		&Binary{Op: "*", L: &ColumnRef{Name: "price"}, R: &Param{Index: 0}},
		&Func{Name: "COALESCE", Args: []Expr{rollupProduct(false, false), &Literal{V: intValue(typeInt32, 1)}}},
		&Func{Name: "COALESCE", Args: []Expr{rollupProduct(false, false), &Func{Name: "RANDOM"}}},
		&Func{Name: "COALESCE", Args: []Expr{rollupProduct(false, false), &Literal{V: nullValue(typeInt32)}}},
		&Func{Name: "RANDOM"},
	}
	for _, expr := range unsupported {
		if compileRollupInput(expr, types) != nil {
			t.Fatalf("unsupported expression compiled: %#v", expr)
		}
	}
	for _, f := range []*Func{
		{Name: "SUM", Args: []Expr{rollupProduct(true, false)}, Distinct: true},
		{Name: "SUM", Args: []Expr{rollupProduct(true, false)}, Filter: &Literal{V: boolValue(false)}},
		{Name: "MIN", Args: []Expr{rollupProduct(true, false)}},
		{Name: "COUNT", Star: true},
	} {
		if compileRollupInputs([]groupingAgg{{fn: f}}, types)[0] != nil {
			t.Fatalf("unsupported aggregate compiled: %#v", f)
		}
	}
}

func TestRollupPreparedInputRetainsExecutionBudgetAndCancellation(t *testing.T) {
	expr := rollupProduct(true, false)
	types := map[string]ColType{"price": decimalType(18, 2), "units": typeInt64}
	p := compileRollupInput(expr, types)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	env := &evalEnv{ctx: ctx, exec: &executor{retained: &retainedExecution{}}, types: types}
	_, got := p.value(env)
	_, want := env.eval(expr)
	if got == nil || want == nil || got.Error() != want.Error() {
		t.Fatalf("cancellation changed: %v / %v", got, want)
	}
	env.ctx = context.Background()
	env.exec.retained.working = newRetainedBudget(0)
	_, got = p.value(env)
	_, want = env.eval(expr)
	if got == nil || want == nil || got.Error() != want.Error() {
		t.Fatalf("retained budget changed: %v / %v", got, want)
	}
}
