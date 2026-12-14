// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"math/big"
	"reflect"
	"testing"
)

func TestBoundedWindowRankOrdinals(t *testing.T) {
	t.Setenv(boundedRankOrdinalsOption, "1")
	for _, partitionType := range []ColType{typeString, typeInt64} {
		p := &boundedRankPlan{
			window: &WindowFunc{}, partition: &ColumnRef{Name: "p"}, order: &ColumnRef{Name: "v"},
			partitionType: partitionType, orderType: decimalType(20, 2), limit: 2,
			ordering: planOrder{desc: true, nullsLast: true},
		}
		var a, b Value
		if partitionType == typeString {
			a, b = stringValue(""), stringValue("N\x00:group")
		} else {
			a, b = intValue(typeInt64, 0), intValue(typeInt64, math.MinInt64)
		}
		money := func(n int64) Value { return decimalValue(big.NewInt(n), 20, 2) }
		nullNumber, nullKey := nullValue(p.orderType), nullValue(partitionType)
		rows := [][]Value{
			{money(9007199254740993), a}, {money(-8), a}, {money(-8), a}, {nullNumber, a},
			{money(9), nullKey}, {money(7), nullKey}, {money(7), nullKey},
			{nullNumber, b}, {nullNumber, b}, {nullNumber, b},
		}
		held := positionalRelation{names: []string{"v", "p"}, rows: rows}
		input := p.bindOrdinals(held)
		if input == nil || input.partition != 1 || input.order != 0 {
			t.Fatal("direct column names did not resolve in physical order")
		}
		m := &arrowHashScanMetrics{}
		ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, m)
		baseline := &evalEnv{ctx: ctx, win: make(map[*WindowFunc][]Value)}
		scratch := make(map[string]Value)
		want, ok, err := p.ranks(baseline, len(rows), func(i int) {
			scratchMemRow(scratch, held.names, held.rows[i])
			baseline.row = scratch
		}, nil)
		if err != nil || !ok {
			t.Fatalf("ordinary bounded rank failed: %v", err)
		}
		env := &evalEnv{ctx: ctx, win: make(map[*WindowFunc][]Value)}
		got, ok, err := p.ranks(env, len(rows), func(int) { t.Fatal("rebuilt a row map") }, input)
		if err != nil || !ok || len(got) != 9 || !reflect.DeepEqual(got, want) ||
			!reflect.DeepEqual(env.win[p.window], baseline.win[p.window]) {
			t.Fatalf("ordinal rank changed signed, NULL or peer ordering: %v, want %v, %v", got, want, err)
		}
		if m.boundedRankOrdinalInputs.Load() != int64(len(rows)) {
			t.Fatal("ordinal work was not recorded")
		}

		rows[1][1] = intValue(typeInt16, 0)
		if _, used, err := p.ranks(env, len(rows), func(int) { t.Fatal("rebuilt a row map") }, input); used || err != nil {
			t.Fatalf("mismatched typed partition must fall back, used=%t error=%v", used, err)
		}
		held.names = []string{"p", "p", "v"}
		if p.bindOrdinals(held) != nil {
			t.Fatal("duplicate names would disagree with scratch-map lookup")
		}
	}
}
