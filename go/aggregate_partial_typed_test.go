// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"math"
	"math/big"
	"math/rand"
	"reflect"
	"testing"
)

func typedPartialFixture() (*tupleAggregatePlan, *evalEnv) {
	cols := []columnMeta{{Name: "g", Type: typeInt64}, {Name: "d", Type: decimalType(30, 4)}, {Name: "n", Type: typeInt64}}
	x := &Binary{Op: "*", L: &ColumnRef{Name: "d"}, R: &Literal{V: intValue(typeInt64, 2)}}
	p := &tupleAggregatePlan{partialGroups: true, cols: cols, groupExprs: []Expr{&ColumnRef{Name: "g"}},
		functions: []*Func{{Name: "COUNT", Star: true}, {Name: "SUM"}, {Name: "AVG"}, {Name: "SUM"}, {Name: "MIN"}, {Name: "MAX"}},
		args:      []int{-1, 1, -1, 2, 2, 2}, argExprs: map[int]Expr{2: x},
		decimalSums: []bool{false, true, true, false, false, false},
		types:       []ColType{typeInt64, decimalType(38, 4), decimalType(38, 4), typeInt64, typeInt64, typeInt64}}
	types := map[string]ColType{}
	for _, c := range cols {
		types[c.Name] = c.Type
	}
	return p, &evalEnv{ctx: context.Background(), types: types}
}

func TestTypedPartialGroupsMatchEncoded(t *testing.T) {
	for _, limit := range []int{1, 3, 4096} {
		for _, byteLimit := range []int{256, spillBufferBytes} {
			p, env := typedPartialFixture()
			c := newTypedPartialGroups(p, env, limit)
			c.maxBytes = byteLimit
			want, got := map[string]*spillTuple{}, map[string]*spillTuple{}
			merge := func(dst map[string]*spillTuple, row spillTuple) error {
				if old := dst[row.key]; old != nil {
					return p.combine(old, row)
				}
				dst[row.key] = &row
				return nil
			}
			rng := rand.New(rand.NewSource(870))
			for i := 0; i < 2000; i++ {
				vals := []Value{intValue(typeInt64, int64(rng.Intn(9))), decimalValue(big.NewInt(rng.Int63n(2000000)-1000000), 30, int32(rng.Intn(5))), intValue(typeInt64, rng.Int63n(1000)-500)}
				if i%7 == 0 {
					vals[0].Null = true
				}
				if i%17 == 0 || vals[0].I == 8 {
					vals[1].Null, vals[2].Null = true, true
				}
				row, err := p.tuple(env, vals, 1)
				if err != nil {
					t.Fatal(err)
				}
				if err := merge(want, row); err != nil {
					t.Fatal(err)
				}
				if err := c.add(context.Background(), vals, func(row spillTuple) error { return merge(got, row) }); err != nil {
					t.Fatal(err)
				}
				if len(c.groups) > limit || c.bytes >= byteLimit {
					t.Fatalf("unbounded groups/bytes: %d/%d", len(c.groups), c.bytes)
				}
			}
			if err := c.flush(context.Background(), func(row spillTuple) error { return merge(got, row) }); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				for key, row := range want {
					if !reflect.DeepEqual(got[key], row) {
						t.Fatalf("limit %d bytes %d key %s:\ngot %+v\nwant %+v", limit, byteLimit, key, got[key], row)
					}
				}
			}
		}
	}
}

func TestTypedPartialErrorsAndOwnership(t *testing.T) {
	p, env := typedPartialFixture()
	c := newTypedPartialGroups(p, env, 1)
	vals := []Value{intValue(typeInt64, 1), decimalValue(big.NewInt(123), 30, 2), intValue(typeInt64, 5)}
	visit := func(spillTuple) error { return nil }
	if err := c.add(context.Background(), vals, visit); err != nil {
		t.Fatal(err)
	}
	// The positional scratch is reused by the scanner; retained representatives
	// and sum state must not borrow its slots or mutate its decimal values.
	if vals[1].D.Int64() != 123 {
		t.Fatal("mutated input decimal")
	}
	vals[1] = decimalValue(big.NewInt(456), 30, 2)
	if err := c.add(context.Background(), vals, visit); err != nil {
		t.Fatal(err)
	}
	if err := c.flush(context.Background(), func(row spillTuple) error {
		if row.raw[1] != "1.23" || row.raw[4] != "579:2" {
			t.Fatalf("borrowed input or wrong sum: %+v", row)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.add(ctx, vals, visit); err == nil {
		t.Fatal("cancellation lost")
	}
	p.argExprs[2] = &Binary{Op: "+", L: &ColumnRef{Name: "n"}, R: &Literal{V: intValue(typeInt64, 1)}}
	vals[2] = intValue(typeInt64, math.MaxInt64)
	c = newTypedPartialGroups(p, env, 1)
	if err := c.add(context.Background(), vals, visit); err == nil {
		t.Fatal("per-row overflow hidden by aggregation")
	}
	p, env = typedPartialFixture()
	c = newTypedPartialGroups(p, env, 1)
	if err := c.add(context.Background(), vals, visit); err != nil {
		t.Fatal(err)
	}
	want := errors.New("visitor failure")
	if err := c.flush(context.Background(), func(spillTuple) error { return want }); !errors.Is(err, want) {
		t.Fatalf("visitor error lost: %v", err)
	}
}

func TestPartialExpressionsMatchScalar(t *testing.T) {
	p, env := typedPartialFixture()
	x := p.argExprs[2]
	p.argExprs[1] = &Binary{Op: "+", L: x, R: &Literal{V: intValue(typeInt64, 1)}}
	dag := compilePartialExpressions(p, env.types)
	if dag.roots[1] < 0 || dag.roots[2] < 0 || len(dag.nodes) != 5 {
		t.Fatalf("shared expression was not interned: %+v", dag)
	}
	for _, unscaled := range []int64{0, -123, 123, math.MaxInt64} {
		for _, null := range []bool{false, true} {
			vals := []Value{intValue(typeInt64, 1), decimalValue(big.NewInt(unscaled), 30, 3), intValue(typeInt64, 7)}
			vals[1].Null = null
			env.row = p.row(vals)
			dag.nextRow()
			for _, i := range []int{1, 2} {
				got, err := dag.value(dag.roots[i], vals)
				want, werr := env.eval(p.argExprs[i])
				if (err == nil) != (werr == nil) || err != nil && err.Error() != werr.Error() || err == nil && !reflect.DeepEqual(got, want) {
					t.Fatalf("input %d null %v: got %v/%v want %v/%v", unscaled, null, got, err, want, werr)
				}
			}
		}
	}
}

// One operation is one decoded input row; transport and fixture setup excluded.
// Pair with complete-query EC2 runs before making end-to-end speedup claims.
func BenchmarkTypedPartialGroups(b *testing.B) {
	for _, typed := range []bool{false, true} {
		name := "encoded"
		if typed {
			name = "typed"
		}
		b.Run(name, func(b *testing.B) {
			p, env := typedPartialFixture()
			vals := []Value{intValue(typeInt64, 1), decimalValue(big.NewInt(12345), 30, 2), intValue(typeInt64, 5)}
			c := newTypedPartialGroups(p, env, 4096)
			var dst *spillTuple
			visit := func(row spillTuple) error { return nil }
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if typed {
					if err := c.add(context.Background(), vals, visit); err != nil {
						b.Fatal(err)
					}
				} else {
					row, err := p.tuple(env, vals, 1)
					if err != nil {
						b.Fatal(err)
					}
					if dst == nil {
						dst = &row
					} else if err := p.combine(dst, row); err != nil {
						b.Fatal(err)
					}
				}
			}
			if typed {
				if err := c.flush(context.Background(), visit); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
