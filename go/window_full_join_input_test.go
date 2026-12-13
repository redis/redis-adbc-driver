// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"reflect"
	"testing"
)

func TestFullJoinOrdinalsPreserveNullsAndTies(t *testing.T) {
	k := func(v int64) Value { return intValue(typeInt64, v) }
	n := nullValue(typeInt64)
	left := [][]Value{{k(5), k(10)}, {n, k(11)}, {k(5), n}, {k(7), k(12)}}
	right := [][]Value{{k(5), k(20)}, {k(8), k(21)}, {k(5), k(22)}, {n, k(23)}}
	key := [2]fullProjectionColumn{{side: 0, slot: 0, typ: typeInt64}, {side: 1, slot: 0, typ: typeInt64}}
	p := fullJoinProjection{
		source: &positionalFullJoinSource{
			sides: [2]positionalRelation{{rows: left}, {rows: right}},
			keys:  [2][]positionalJoinColumn{{{slot: 0, kind: KindInt64}}, {{slot: 0, kind: KindInt64}}},
		},
		fields: []fullProjectionField{
			{first: key[0], fallback: key[1]},
			{first: fullProjectionColumn{side: 0, slot: 1, typ: typeInt64}, fallback: fullProjectionColumn{slot: -1}},
			{first: fullProjectionColumn{side: 1, slot: 1, typ: typeInt64}, fallback: fullProjectionColumn{slot: -1}},
		},
	}
	j, err := p.ordinals(context.Background())
	if err != nil || j == nil {
		t.Fatalf("missing full join ordinals: %v", err)
	}
	wantPairs := []positionalJoinPair{{0, 0}, {0, 2}, {1, -1}, {2, 0}, {2, 2}, {3, -1}, {-1, 1}, {-1, 3}}
	if !reflect.DeepEqual(j.pairs, wantPairs) {
		t.Fatalf("pairs = %v, want %v", j.pairs, wantPairs)
	}
	for i, want := range [][3]Value{
		{k(5), k(10), k(20)}, {k(5), k(10), k(22)}, {n, k(11), n}, {k(5), n, k(20)},
		{k(5), n, k(22)}, {k(7), k(12), n}, {k(8), n, k(21)}, {n, n, k(23)},
	} {
		got := [3]Value{j.value(i, 0), j.value(i, 1), j.value(i, 2)}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("values for pair %v = %+v, want %+v", j.pairs[i], got, want)
		}
	}
	invalid := append([][]Value{{}}, left...)
	p.source.sides[0].rows = invalid
	if j, err := p.ordinals(context.Background()); err != nil || j != nil {
		t.Fatalf("short physical row admitted: %v, %v", j, err)
	}
	p.source.sides[0].rows = left
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if j, err := p.ordinals(ctx); err == nil || j != nil {
		t.Fatalf("cancellation lost: %v, %v", j, err)
	}
}

func TestFullJoinOrdinalsDeclinesLargeFanout(t *testing.T) {
	key := []Value{intValue(typeInt64, 1)}
	rows := make([][]Value, 16)
	for i := range rows {
		rows[i] = key
	}
	plan := fullJoinProjection{source: &positionalFullJoinSource{
		sides: [2]positionalRelation{{rows: rows}, {rows: rows}},
		keys:  [2][]positionalJoinColumn{{{slot: 0, kind: KindInt64}}, {{slot: 0, kind: KindInt64}}},
	}}
	if joined, err := plan.ordinals(context.Background()); err != nil || joined != nil {
		t.Fatalf("unbounded fanout admitted: %v, %v", joined, err)
	}
}
