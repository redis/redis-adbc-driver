// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/big"
	"reflect"
	"testing"
)

func TestPositionalNativeRollupRows(t *testing.T) {
	t.Setenv("REDIS_ROLLUP_INTERNED_KEYS", "1")
	typ := decimalType(15, 2)
	gp := &groupingPlan{
		slots: []groupingSlot{{name: "cat", typ: typeString}, {name: "day", typ: typeInt32}},
		sets:  [][]int{{0, 1}, {0}, {}},
		aggs:  []groupingAgg{{fn: &Func{Name: "SUM"}, name: "sum", typ: typ}},
	}
	e := &executor{}
	metrics := &arrowHashScanMetrics{}
	ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics)
	env := e.newEnv(ctx, nil, nil)
	group := func(a, b, v Value) *rollupGroup {
		g := newRollupGroup([]Value{a, b}, gp.aggs)
		g.accs[0].add(v)
		return g
	}
	children := []*rollupGroup{
		group(nullValue(typeString), intValue(typeInt32, 1), decimalValue(big.NewInt(501), 15, 2)),
		group(stringValue("east"), intValue(typeInt32, 2), nullValue(typ)),
		group(stringValue("east"), nullValue(typeInt32), decimalValue(big.NewInt(-175), 15, 2)),
	}
	for _, input := range [][]*rollupGroup{nil, children} {
		interned := internNativeRollupGroups(ctx, gp, input)
		want, err := finishPrefixRollupMode(ctx, gp, env, input, interned)
		if err != nil {
			t.Fatal(err)
		}
		p := &positionalPrefixRollup{}
		before := metrics.positionalNativeRollupRows.Load()
		if err := p.finish(ctx, gp, env, input, interned, positionalPrefixRollupMaxRows); err != nil {
			t.Fatal(err)
		}
		if len(p.rows) != len(want) || metrics.positionalNativeRollupRows.Load()-before != int64(len(want)) {
			t.Fatalf("positional output got %d rows, want %d", len(p.rows), len(want))
		}
		for i, row := range want {
			if got := p.rows[i]; !reflect.DeepEqual(got, []Value{row["cat"], row["day"], row["sum"]}) {
				t.Fatalf("row %d differs from the ordinary rollup", i)
			}
		}
	}
	before := metrics.positionalNativeRollupRows.Load()
	p := &positionalPrefixRollup{}
	if err := p.finish(ctx, gp, env, children, false, 4); err != errPositionalPrefixRollupBudget ||
		p.rows != nil || metrics.positionalNativeRollupRows.Load() != before {
		t.Fatalf("budget refusal exposed partial output: %v", err)
	}
}

func TestBindPositionalNativeRollup(t *testing.T) {
	typ := decimalType(15, 2)
	makePlan := func() *selectPlan {
		return &selectPlan{
			grouping: &groupingPlan{
				base:  &selectPlan{meta: &tableMeta{join: &joinPlan{}}},
				slots: []groupingSlot{{name: "cat", typ: typeString}, {name: "day", typ: typeInt32}},
				aggs:  []groupingAgg{{fn: &Func{Name: "SUM"}, name: "sum", typ: typ}},
			},
			sel: &SelectStmt{},
			items: []planItem{
				{expr: &ColumnRef{Name: "cat"}, typ: typeString},
				{expr: &ColumnRef{Name: "day"}, typ: typeInt32},
				{expr: &ColumnRef{Name: "sum"}, typ: typ},
			},
		}
	}
	if bindPositionalPrefixRollup(makePlan()) == nil {
		t.Fatal("plain native output refused")
	}
	for _, mutate := range []func(*selectPlan){
		func(p *selectPlan) { p.grouping.calls = []groupingCall{{name: "mask"}} },
		func(p *selectPlan) { p.items[2].expr = &Cast{X: p.items[2].expr, T: typeInt64} },
		func(p *selectPlan) { p.order = []planOrder{{expr: p.items[2].expr}} },
		func(p *selectPlan) { p.items[1].typ = typeInt64 },
		func(p *selectPlan) { p.items[0], p.items[1] = p.items[1], p.items[0] },
	} {
		plan := makePlan()
		mutate(plan)
		if bindPositionalPrefixRollup(plan) != nil {
			t.Fatal("unsupported output bypassed ordinary projection")
		}
	}
}
