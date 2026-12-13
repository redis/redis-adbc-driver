// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"reflect"
	"testing"
)

func TestPreparedAggregateTupleLayoutMatchesLegacy(t *testing.T) {
	text := ColType{Kind: KindString, Fixed: true, Length: 12}
	cols := []columnMeta{{Name: "g", Type: typeInt64}, {Name: "s", Type: text}, {Name: "v", Type: typeInt64}}
	for _, mode := range []string{"distinct", "count", "partial", "expression"} {
		t.Run(mode, func(t *testing.T) {
			p := &tupleAggregatePlan{cols: cols, groupExprs: []Expr{&ColumnRef{Name: "g"}}, groupKeyMask: []bool{true}}
			switch mode {
			case "distinct":
				p.distinct = cols[1:2]
			case "count":
				p.countGroups = true
			case "partial":
				p.partialGroups = true
			case "expression":
				p.groupExprs = append(p.groupExprs, &Binary{Op: "+", L: &ColumnRef{Name: "g"}, R: &Literal{V: intValue(typeInt64, 1)}})
				p.groupKeyMask = append(p.groupKeyMask, false)
			}
			metrics := &arrowHashScanMetrics{}
			env := &evalEnv{ctx: context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics), types: map[string]ColType{"g": typeInt64, "s": text, "v": typeInt64}}
			for _, values := range [][]Value{
				{intValue(typeInt64, -3), {T: text, S: string([]byte{'x', 0, ':', ' '})}, intValue(typeInt64, 9)},
				{nullValue(typeInt64), {T: text, S: "x   "}, nullValue(typeInt64)},
			} {
				p.preparedLayout = nil
				want, err := p.tuple(env, values, 3)
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("REDIS_AGGREGATE_PREPARED_TUPLES", "1")
				p.prepareTupleLayout()
				if p.preparedLayout == nil {
					t.Fatal("missing prepared layout")
				}
				got, err := p.tuple(env, values, 3)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("got %+v/%v want %+v", got, err, want)
				}
			}
			if metrics.preparedAggregateTuples.Load() != 2 {
				t.Fatal("prepared receipt missing")
			}
			t.Setenv("REDIS_AGGREGATE_PREPARED_TUPLES", "0")
			p.prepareTupleLayout()
			if p.preparedLayout != nil {
				t.Fatal("disabled layout installed")
			}
		})
	}
}

func TestPreparedAggregateTuplePreservesExpressionErrors(t *testing.T) {
	p := &tupleAggregatePlan{cols: []columnMeta{{Name: "g", Type: typeInt64}}, groupExprs: []Expr{
		&Binary{Op: "+", L: &ColumnRef{Name: "g"}, R: &Literal{V: intValue(typeInt64, 1)}}}, countGroups: true}
	env := &evalEnv{ctx: context.Background(), types: map[string]ColType{"g": typeInt64}}
	for _, flag := range []string{"0", "1"} {
		t.Setenv("REDIS_AGGREGATE_PREPARED_TUPLES", flag)
		p.prepareTupleLayout()
		if _, err := p.tuple(env, []Value{intValue(typeInt64, math.MaxInt64)}, 1); err == nil {
			t.Fatal("suppressed integer overflow")
		}
	}
}

func TestPreparedAggregateTuplePreservesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := &tupleAggregatePlan{cols: []columnMeta{{Name: "g", Type: typeInt64}}, groupExprs: []Expr{&ColumnRef{Name: "g"}}, countGroups: true}
	p.prepareTupleLayout()
	if _, err := p.tuple(&evalEnv{ctx: ctx}, []Value{intValue(typeInt64, 1)}, 1); err == nil {
		t.Fatal("suppressed cancellation")
	}
}

func TestOptionalBuildCountDoesNotMultiplyPartialReplies(t *testing.T) {
	var count int64
	for _, raw := range []string{"17", "17", "17", "0", "-1", "invalid", "99999999999999999999999", "101"} {
		count = arrowOptionalBuildCount(raw, count, 100)
	}
	if count != 17 {
		t.Fatalf("got%d logical build rows want17", count)
	}
}

func BenchmarkPreparedAggregateTupleLayout(b *testing.B) {
	for _, flag := range []string{"0", "1"} {
		b.Run(flag, func(b *testing.B) {
			b.Setenv("REDIS_AGGREGATE_PREPARED_TUPLES", flag)
			p := &tupleAggregatePlan{cols: []columnMeta{{Name: "g", Type: typeInt64}, {Name: "d", Type: typeInt64}}, groupExprs: []Expr{&ColumnRef{Name: "g"}}, distinct: []columnMeta{{Name: "d", Type: typeInt64}}}
			p.prepareTupleLayout()
			env := &evalEnv{ctx: context.Background(), types: map[string]ColType{"g": typeInt64, "d": typeInt64}}
			values := []Value{intValue(typeInt64, 13), intValue(typeInt64, 27)}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := p.tuple(env, values, 1); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestPreparedAggregateTupleReprepareClearsOldSlots(t *testing.T) {
	t.Setenv("REDIS_AGGREGATE_PREPARED_TUPLES", "1")
	p := &tupleAggregatePlan{cols: []columnMeta{{Name: "g", Type: typeInt64}}, distinct: []columnMeta{{Name: "g", Type: typeInt64}}}
	p.prepareTupleLayout()
	if p.preparedLayout == nil {
		t.Fatal("missing initial layout")
	}
	p.distinct[0].Name = "missing"
	p.prepareTupleLayout()
	if p.preparedLayout != nil {
		t.Fatal("unsupported reprepare retained stale positions")
	}
}

func TestPreparedAggregateTupleRetainsWorkingBudget(t *testing.T) {
	p := &tupleAggregatePlan{cols: []columnMeta{{Name: "g", Type: typeInt64}}, groupExprs: []Expr{&ColumnRef{Name: "g"}}, countGroups: true}
	var want string
	for _, flag := range []string{"0", "1"} {
		t.Setenv("REDIS_AGGREGATE_PREPARED_TUPLES", flag)
		p.prepareTupleLayout()
		env := &evalEnv{ctx: context.Background(), types: map[string]ColType{"g": typeInt64}, exec: &executor{retained: &retainedExecution{working: newRetainedBudget(0)}}}
		_, err := p.tuple(env, []Value{intValue(typeInt64, 1)}, 1)
		if err == nil {
			t.Fatal("working budget bypassed")
		}
		if flag == "0" {
			want = err.Error()
		} else if err.Error() != want {
			t.Fatalf("budget error changed: %v want%s", err, want)
		}
	}
}
