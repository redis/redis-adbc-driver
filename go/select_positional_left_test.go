// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"reflect"
	"slices"
	"testing"
)

func TestPositionalLeftJoinOrdinals(t *testing.T) {
	row := func(year, item, customer int64) []Value {
		return []Value{intValue(typeInt64, year), intValue(typeInt64, item), intValue(typeInt64, customer)}
	}
	null := row(2000, 1, 1)
	null[1] = nullValue(typeInt64)
	side := func(rows ...[]Value) positionalRelation {
		return positionalRelation{names: []string{"y", "i", "c"}, rows: rows}
	}
	key := [2][3]int{{0, 1, 2}, {0, 1, 2}}
	source := positionalLeftJoinSource{
		sides: [3]positionalRelation{
			side(row(2000, 1, 1), row(2000, 2, 1), null, row(2001, 1, 1), row(2000, 3, 1)),
			side(row(2000, 1, 1), row(2000, 1, 1), null, row(2000, 3, 1)),
			side(row(2000, 1, 1), row(2000, 1, 1), row(2000, 2, 1), null),
		},
		leftKeys: key, rightKeys: key, filterSlot: 0, filterValue: 2000,
	}
	want := [][3]int32{{0, 0, 0}, {0, 0, 1}, {0, 1, 0}, {0, 1, 1}, {1, -1, 2}, {2, -1, -1}, {4, 3, -1}}
	ctx := context.Background()
	if got, err := source.ordinals(ctx, len(want)); err != nil || !slices.Equal(got, want) {
		t.Fatalf("ordinals = %v, %v; want %v", got, err, want)
	}
	if got, err := source.ordinals(ctx, len(want)-1); err != nil || got != nil {
		t.Fatalf("over-limit join did not decline: %v, %v", got, err)
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if got, err := source.ordinals(cancelCtx, len(want)); err == nil || got != nil {
		t.Fatalf("canceled join = %v, %v", got, err)
	}
	source.sides[2].rows[0][1] = stringValue("1")
	if got, err := source.ordinals(ctx, len(want)); err != nil || got != nil {
		t.Fatalf("unsupported key type did not decline: %v, %v", got, err)
	}
}

func TestPositionalLeftJoinHeldDifferential(t *testing.T) {
	ctx := context.Background()
	row := func(year, item, id int64) []Value {
		return []Value{intValue(typeInt64, year), intValue(typeInt64, item), intValue(typeInt64, 1), intValue(typeInt64, id)}
	}
	item := func(alias string, rows ...[]Value) *joinItem {
		t.Helper()
		cols := []resultColumn{{Name: "y", Type: typeInt64}, {Name: "i", Type: typeInt64},
			{Name: "c", Type: typeInt64}, {Name: "id", Type: typeInt64}}
		base, err := heldMemTable(alias, cols, rows, nil)
		if err != nil {
			t.Fatal(err)
		}
		return &joinItem{base: base, alias: alias, prefix: alias + ".", tag: "present_" + alias}
	}
	s, w, c := item("s", row(2000, 1, 10), row(2000, 9, 11), row(2001, 1, 12)),
		item("w", row(2000, 1, 20), row(2000, 1, 21)), item("c", row(2000, 1, 30), row(2000, 1, 31))
	for _, right := range []*joinItem{w, c} {
		right.kind, right.nullable = "LEFT", true
	}
	on := func(left, right *joinItem) (Expr, []equiPair) {
		var terms []Expr
		var pairs []equiPair
		for _, key := range []string{"y", "i", "c"} {
			l := &ColumnRef{Name: left.prefix + key}
			r := &ColumnRef{Name: right.prefix + key}
			terms = append(terms, &Binary{Op: "=", L: l, R: r})
			pairs = append(pairs, equiPair{left: l, right: r})
		}
		return andAll(terms), pairs
	}
	var webPairs, catalogPairs []equiPair
	w.on, webPairs = on(s, w)
	c.on, catalogPairs = on(s, c)
	s.pushed = []Expr{&Binary{Op: "=", L: &ColumnRef{Name: "s.y"}, R: &Literal{V: intValue(typeInt64, 2000)}}}
	jp := &joinPlan{items: []*joinItem{s, w, c}}
	n, read, inputs, err := positionalLeftJoin(ctx, jp)
	if err != nil || read == nil || n != 5 || inputs != 7 {
		t.Fatalf("held LEFT join returned rows=%d, reader=%t, input=%d, err=%v", n, read != nil, inputs, err)
	}
	if s.base.memPos.built || w.base.memPos.built || c.base.memPos.built {
		t.Fatal("positional preparation built alias row maps")
	}

	var cols []columnMeta
	for _, rel := range jp.items {
		cols = append(cols, rel.view().Columns...)
	}
	meta := &tableMeta{isMem: true, join: jp, Columns: cols}
	e := &executor{}
	maps := func(rel *joinItem) []map[string]Value {
		held, ok := positionalJoinInput(rel, false)
		if !ok {
			t.Fatal("test relation was not held")
		}
		out := make([]map[string]Value, held.len())
		for i := range out {
			out[i] = make(map[string]Value)
			fillPositionalJoinRow(out[i], held, i)
		}
		return out
	}
	left := *s
	left.pushed = nil
	env := e.newEnv(ctx, meta.types(), nil)
	first, err := e.joinRows(env, "LEFT", maps(&left)[:2], maps(w), webPairs, nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := e.joinRows(env, "LEFT", first, maps(c), catalogPairs, nil)
	if err != nil || len(want) != n {
		t.Fatalf("ordinary LEFT chain returned %d, %v", len(want), err)
	}
	for i := range want {
		if got := read(i); !reflect.DeepEqual(got, want[i]) {
			t.Fatalf("row %d differs: %v, want %v", i, got, want[i])
		}
	}
	plan := &selectPlan{sel: &SelectStmt{}, meta: meta, items: []planItem{{expr: &ColumnRef{Name: "w.id"}, typ: typeInt64}}}
	sc := selectScan{req: scanRequest{meta: meta}}
	t.Setenv(positionalLeftJoinOption, "")
	if _, handled, err := e.selectPositional(ctx, plan, sc, nil); err != nil || handled {
		t.Fatalf("default-off plan handled=%t, err=%v", handled, err)
	}
	t.Setenv(positionalLeftJoinOption, "1")
	metrics := &arrowHashScanMetrics{}
	got, handled, err := e.selectPositional(context.WithValue(ctx, arrowHashScanMetricsKey{}, metrics), plan, sc, nil)
	if err != nil || !handled || len(got) != n || metrics.positionalLeftJoinPlans.Load() != 1 ||
		!got[4][0].Null || got[4][0].T != typeInt64 {
		t.Fatalf("normal-entry JOIN handled=%t, rows=%v, err=%v, plans=%d", handled, got, err, metrics.positionalLeftJoinPlans.Load())
	}
	// Check that the shared finish preserves checked Decimal expressions
	// and input order for ties against the original materialized rows.
	limit := int64(3)
	plan.sel.Limit = &limit
	toDecimal := func(name string) *Cast { return &Cast{X: &ColumnRef{Name: name}, T: decimalType(15, 2)} }
	quotient := &Binary{Op: "/", L: toDecimal("c.id"), R: toDecimal("w.id")}
	plan.items = []planItem{{expr: quotient, typ: decimalType(38, 12)}, {expr: &ColumnRef{Name: "w.id"}, typ: typeInt64}}
	plan.order = []planOrder{{expr: &ColumnRef{Name: "w.id"}, desc: true}}
	sc.req.where.residual = &Binary{Op: ">", L: &ColumnRef{Name: "w.id"}, R: &Literal{V: intValue(typeInt64, 0)}}
	expected, err := e.selectRows(ctx, plan, sc, want[:4], nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, handled, err = e.selectPositional(ctx, plan, sc, nil)
	if err != nil || !handled || len(expected) != 3 || !reflect.DeepEqual(got, expected) {
		t.Fatalf("checked ORDER/LIMIT: handled=%t, rows=%v, want %v, err=%v", handled, got, expected, err)
	}
	c.on, _ = on(w, c)
	if _, read, _, err := positionalLeftJoin(ctx, jp); err != nil || read != nil {
		t.Fatalf("dependent right join did not decline: %v", err)
	}
}
