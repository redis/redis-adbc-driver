// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"reflect"
	"sync"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestPartialDecimalScratchDifferential(t *testing.T) {
	rng := rand.New(rand.NewSource(899))
	var s partialDecimalScratch
	values := []Value{decimalValue(big.NewInt(0), 38, 0), decimalValue(big.NewInt(-15), 38, 1), decimalValue(big.NewInt(5), 38, -3), decimalValue(new(big.Int).Lsh(big.NewInt(1), 256), 76, 33), decimalValue(big.NewInt(1), 38, 5000), decimalValue(big.NewInt(-1), 38, -5000), intValue(typeInt64, math.MaxInt64), intValue(typeInt64, math.MinInt64), nullValue(decimalType(38, 2)), nullValue(typeInt64)}
	check := func(op string, l, r Value) {
		t.Helper()
		beforeL, beforeR := fmt.Sprint(l), fmt.Sprint(r)
		want, we := binaryOp(op, l, r, tzZone{})
		got, ge := s.eval(op, l, r)
		digitsEqual := got.D == nil && want.D == nil || got.D != nil && want.D != nil && got.D.Cmp(want.D) == 0
		gotShape, wantShape := got, want
		gotShape.D, wantShape.D = nil, nil
		if fmt.Sprint(we) != fmt.Sprint(ge) || ge == nil && (!digitsEqual || !reflect.DeepEqual(gotShape, wantShape)) {
			t.Fatalf("%s %s %s: got %+v/%v want %+v/%v", beforeL, op, beforeR, got, ge, want, we)
		}
		if fmt.Sprint(l) != beforeL || fmt.Sprint(r) != beforeR {
			t.Fatal("operand was mutated")
		}
	}
	for _, op := range []string{"+", "-", "*", "/"} {
		for _, l := range values {
			for _, r := range values {
				check(op, l, r)
			}
		}
	}
	for i := 0; i < 5000; i++ {
		a := new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(1+rng.Intn(350))))
		b := new(big.Int).Rand(rng, new(big.Int).Lsh(big.NewInt(1), uint(1+rng.Intn(350))))
		if i%2 == 0 {
			a.Neg(a)
		}
		if i%3 == 0 {
			b.Neg(b)
		}
		check([]string{"+", "-", "*"}[i%3], decimalValue(a, 76, int32(rng.Intn(81)-40)), decimalValue(b, 76, int32(rng.Intn(81)-40)))
	}
}

func TestPartialDecimalDAGOwnershipBudgetAndFallback(t *testing.T) {
	p, env := typedPartialFixture()
	x := p.argExprs[2]
	p.argExprs[1] = &Binary{Op: "+", L: x, R: x}
	p.args[1] = -1
	dag := compilePartialExpressions(p, env.types)
	defer dag.close()
	vals := []Value{intValue(typeInt64, 1), decimalValue(big.NewInt(123), 30, 2), intValue(typeInt64, 7)}
	dag.nextRow()
	first, err := dag.value(dag.roots[2], vals)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := new(big.Int).Set(first.D)
	rec, err := buildRecord(memory.DefaultAllocator, []resultColumn{{Name: "v", Type: first.T}}, [][]Value{{first}})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Release()
	retained := rec.Column(0).ValueStr(0)
	if _, err = dag.value(dag.roots[1], vals); err != nil {
		t.Fatal(err)
	}
	if first.D.Cmp(snapshot) != 0 || vals[1].D.Int64() != 123 {
		t.Fatal("parent mutated sibling/input")
	}
	// SUM owns its accumulated digits before nextRow reuses a child destination.
	var a typedPartialValue
	a.add(first, p.functions[2])
	saved := new(big.Int).Set(&a.sum)
	vals[1] = decimalValue(big.NewInt(456), 30, 2)
	dag.nextRow()
	if _, err = dag.value(dag.roots[1], vals); err != nil {
		t.Fatal(err)
	}
	if rec.Column(0).ValueStr(0) != retained {
		t.Fatal("retained Arrow batch changed after scratch reuse")
	}
	if a.sum.Cmp(saved) != 0 {
		t.Fatal("aggregate retained scratch digits")
	}
	// Force actual oversized capacity, then prove the per-worker retention gate.
	for i := range dag.nodes {
		if dag.nodes[i].scratch != nil {
			dag.nodes[i].scratch.result.Lsh(big.NewInt(1), partialDecimalRetainedBytes*8+64)
		}
	}
	dag.nextRow()
	bytes := 0
	for _, n := range dag.nodes {
		if n.scratch != nil {
			bytes += n.scratch.retainedBytes()
		}
		if n.value.D != nil {
			t.Fatal("retained row operand")
		}
	}
	if bytes > partialDecimalRetainedBytes {
		t.Fatalf("retained %d bytes", bytes)
	}
	dag.close()
	for _, n := range dag.nodes {
		if n.scratch != nil || n.value.D != nil {
			t.Fatal("close retained scratch")
		}
	}
	// Unknown literals, casts and divisions stay on the established evaluator.
	for _, expr := range []Expr{&Literal{Unknown: true, V: stringValue("1")}, &Binary{Op: "/", L: x, R: &Literal{V: intValue(typeInt64, 0)}}, &Cast{X: x, T: decimalType(30, 2)}} {
		p.argExprs[2] = expr
		if compilePartialExpressions(p, env.types).roots[2] >= 0 {
			t.Fatalf("unsupported expression bound: %T", expr)
		}
	}
}

func TestPartialDecimalScratchConcurrentGroupsAndFlush(t *testing.T) {
	p, baseEnv := typedPartialFixture()
	x := p.argExprs[2]
	p.argExprs[1] = &Binary{Op: "+", L: x, R: x}
	p.args[1] = -1
	var wg sync.WaitGroup
	for worker := 0; worker < 4; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			env := &evalEnv{ctx: context.Background(), types: baseEnv.types}
			c := newTypedPartialGroups(p, env, 7)
			defer c.inputs.close()
			got, want := map[string]*spillTuple{}, map[string]*spillTuple{}
			merge := func(dst map[string]*spillTuple, row spillTuple) error {
				if old := dst[row.key]; old != nil {
					return p.combine(old, row)
				}
				dst[row.key] = &row
				return nil
			}
			for i := 0; i < 2048; i++ {
				vals := []Value{intValue(typeInt64, int64(i%301)), decimalValue(big.NewInt(int64(i)-1024), 30, 2), intValue(typeInt64, int64(i))}
				ref, err := p.tuple(env, vals, 1)
				if err != nil {
					t.Error(err)
					return
				}
				if err = merge(want, ref); err != nil {
					t.Error(err)
					return
				}
				if err = c.add(context.Background(), vals, func(r spillTuple) error { return merge(got, r) }); err != nil {
					t.Error(err)
					return
				}
			}
			if err := c.flush(context.Background(), func(r spillTuple) error { return merge(got, r) }); err != nil {
				t.Error(err)
				return
			}
			if !reflect.DeepEqual(got, want) {
				t.Error("concurrent high-cardinality flush differs from scalar")
			}
		}()
	}
	wg.Wait()
}

func BenchmarkPartialDecimalScratch(b *testing.B) {
	l, r := decimalValue(big.NewInt(123456789), 30, 4), decimalValue(big.NewInt(99), 30, 2)
	for _, reuse := range []bool{false, true} {
		b.Run(fmt.Sprint(reuse), func(b *testing.B) {
			var s partialDecimalScratch
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				if reuse {
					_, _ = s.eval("*", l, r)
				} else {
					_, _ = binaryOp("*", l, r, tzZone{})
				}
			}
		})
	}
}
