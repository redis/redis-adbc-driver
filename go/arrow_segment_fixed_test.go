// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"reflect"
	"testing"
)

func TestManagedSegmentFixedTPCQ6Binding(t *testing.T) {
	stmts, err := ParseScript(`
SELECT SUM(l_extendedprice * l_discount) AS revenue
FROM lineitem
WHERE l_shipdate >= CAST('1994-01-01' AS date)
  AND l_shipdate < CAST('1995-01-01' AS date)
  AND l_discount BETWEEN 0.05 AND 0.07
  AND l_quantity < 24`)
	if err != nil {
		t.Fatal(err)
	}
	sel := stmts[0].Stmt.(*SelectStmt)
	dec := ColType{Kind: KindDecimal, Precision: 15, Scale: 2}
	meta := &tableMeta{Columns: []columnMeta{
		{Name: "l_shipdate", Type: typeDate},
		{Name: "l_extendedprice", Type: dec},
		{Name: "l_discount", Type: dec},
		{Name: "l_quantity", Type: dec},
	}, SnapshotArrow: &arrowSegmentProjection{
		Filter: "l_shipdate",
		Scales: map[string]int32{"l_shipdate": 0, "l_extendedprice": 2, "l_discount": 2, "l_quantity": 2},
	}}
	plan := &selectPlan{sel: sel, meta: meta}
	e := &executor{}
	env := e.newEnv(context.Background(), meta.types(), nil)
	aggs := []*Func{sel.Items[0].Expr.(*Func)}
	wp := wherePlan{original: sel.Where}
	b, ok := bindManagedSegmentFixed(plan, wp, aggs, env)
	if !ok {
		t.Fatalf("Q6 was refused: %+v", b)
	}
	lo, hi, bounded := managedSegmentFixedBounds(meta.SnapshotArrow, b)
	if !bounded || lo != 8766 || hi != 9130 {
		t.Fatalf("unexpected DATE bounds (%d,%d,%t)", lo, hi, bounded)
	}
	got := map[string]string{}
	for _, filter := range b.spec.Filters {
		got[b.fields[filter.Field]+":"+filter.Op] = filter.Value
	}
	want := map[string]string{
		"l_shipdate:ge": "8766", "l_shipdate:lt": "9131",
		"l_discount:ge": "5", "l_discount:le": "7", "l_quantity:lt": "2400",
	}
	if !reflect.DeepEqual(got, want) || b.types[0].scale != 4 {
		t.Fatalf("filters = %v, SUM scale = %d", got, b.types[0].scale)
	}
	delete(meta.SnapshotArrow.Scales, "l_quantity")
	if _, ok := bindManagedSegmentFixed(plan, wp, aggs, env); ok {
		t.Fatal("admitted Q6 without the projected quantity predicate")
	}
}
