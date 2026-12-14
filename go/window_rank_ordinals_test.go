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

func TestBoundedWindowRankOrdinalEligibility(t *testing.T) {
	p := &boundedRankPlan{
		partition:     &ColumnRef{Name: "cat"},
		order:         &ColumnRef{Name: "sum"},
		partitionType: typeString,
	}
	held := positionalRelation{names: []string{"cat", "sum"}}
	t.Setenv(boundedRankOrdinalsOption, "")
	if p.bindOrdinals(held) != nil {
		t.Fatal("ordinal reader must be disabled by default")
	}
	t.Setenv(boundedRankOrdinalsOption, "1")
	if p.bindOrdinals(held) == nil {
		t.Fatal("unambiguous unpadded binary string should be eligible")
	}
	p.partitionType.Fixed = true
	if p.bindOrdinals(held) != nil {
		t.Fatal("fixed-width text requires the ordinary comparison")
	}
	p.partitionType = typeString
	p.partitionType.Collation = "C"
	if p.bindOrdinals(held) != nil {
		t.Fatal("explicitly collated text must retain the ordinary route")
	}
}

func TestBoundedWindowRankOrdinalsOnPositionalRollup(t *testing.T) {
	t.Setenv("REDIS_POSITIONAL_SELECT", "1")
	typ := decimalType(15, 2)
	gp := &groupingPlan{
		slots: []groupingSlot{{name: "cat", typ: typeString}, {name: "day", typ: typeInt32}},
		sets:  [][]int{{0, 1}, {0}, {}},
		aggs:  []groupingAgg{{fn: &Func{Name: "SUM"}, name: "sum", typ: typ}},
	}
	e := &executor{cache: newExecCache()}
	ctx := t.Context()
	children := make([]*rollupGroup, 132)
	for i := range children {
		category := stringValue("east")
		amount := decimalValue(big.NewInt(25), 15, 2)
		if i >= 66 {
			category = nullValue(typeString)
		}
		if i%3 == 0 {
			amount = nullValue(typ)
		}
		g := newRollupGroup([]Value{category, intValue(typeInt32, int64(i))}, gp.aggs)
		g.accs[0].add(amount)
		children[i] = g
	}
	var held positionalPrefixRollup
	if err := held.finish(ctx, gp, e.newEnv(ctx, nil, nil), children, false, positionalPrefixRollupMaxRows); err != nil {
		t.Fatal(err)
	}
	source, err := heldMemTable("totals", []resultColumn{{Name: "cat", Type: typeString}, {Name: "day", Type: typeInt32}, {Name: "sum", Type: typ}}, held.rows, nil)
	if err != nil {
		t.Fatal(err)
	}
	cat, sum := &ColumnRef{Name: "cat"}, &ColumnRef{Name: "sum"}
	win := &WindowFunc{Func: &Func{Name: "RANK"}, Over: &WindowSpec{
		PartitionBy: []Expr{cat}, OrderBy: []OrderItem{{Expr: sum, Desc: true, Nulls: NullsLast}},
	}}
	plan := &selectPlan{
		meta: source, sel: &SelectStmt{},
		items: []planItem{
			{expr: cat, typ: typeString}, {expr: &ColumnRef{Name: "day"}, typ: typeInt32},
			{expr: sum, typ: typ}, {expr: win, typ: typeInt64},
		},
		windows: []windowCall{{fn: win, typ: typeInt64}},
		boundedRank: &boundedRankPlan{
			window: win, partition: cat, order: sum, partitionType: typeString, orderType: typ,
			ordering: planOrder{desc: true, nullsLast: true}, limit: 2,
		},
	}
	scan := selectScan{req: scanRequest{meta: source}}
	run := func(gate string) ([][]Value, *arrowHashScanMetrics) {
		t.Helper()
		t.Setenv(boundedRankOrdinalsOption, gate)
		metrics := &arrowHashScanMetrics{}
		runCtx := context.WithValue(ctx, arrowHashScanMetricsKey{}, metrics)
		rows, used, err := e.selectPositional(runCtx, plan, scan, nil)
		if err != nil || !used {
			t.Fatalf("held positional SELECT failed for gate %s: %v", gate, err)
		}
		return rows, metrics
	}
	want, off := run("0")
	got, on := run("1")
	if off.boundedRankOrdinalInputs.Load() != 0 || on.boundedRankOrdinalInputs.Load() != int64(len(held.rows)) ||
		len(got) <= 4 || len(got) >= len(held.rows) || !reflect.DeepEqual(got, want) ||
		on.boundedRankRows.Load() != off.boundedRankRows.Load() {
		t.Fatal("ordinal reader changed held rollup aggregates, tie survivors or first-seen ordering")
	}
}
