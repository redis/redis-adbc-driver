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

func TestManagedSegmentFixedTPCQ1Binding(t *testing.T) {
	stmts, err := ParseScript(`
SELECT l_returnflag, l_linestatus, SUM(l_quantity), SUM(l_extendedprice),
       SUM(l_extendedprice * (1 - l_discount)),
       SUM(l_extendedprice * (1 - l_discount) * (1 + l_tax)),
       AVG(l_quantity), AVG(l_extendedprice), AVG(l_discount), COUNT(*)
FROM lineitem WHERE l_shipdate <= CAST('1998-09-02' AS date)
GROUP BY l_returnflag, l_linestatus ORDER BY l_returnflag, l_linestatus`)
	if err != nil {
		t.Fatal(err)
	}
	sel := stmts[0].Stmt.(*SelectStmt)
	dec := ColType{Kind: KindDecimal, Precision: 15, Scale: 2}
	meta := &tableMeta{Columns: []columnMeta{
		{Name: "l_shipdate", Type: typeDate},
		{Name: "l_returnflag", Type: typeString}, {Name: "l_linestatus", Type: typeString},
		{Name: "l_extendedprice", Type: dec}, {Name: "l_discount", Type: dec},
		{Name: "l_quantity", Type: dec}, {Name: "l_tax", Type: dec},
	}, SnapshotArrow: &arrowSegmentProjection{
		Filter:  "l_shipdate",
		Scales:  map[string]int32{"l_shipdate": 0, "l_extendedprice": 2, "l_discount": 2, "l_quantity": 2, "l_tax": 2},
		Strings: map[string]bool{"l_returnflag": true, "l_linestatus": true},
	}}
	plan := &selectPlan{sel: sel, meta: meta}
	e := &executor{}
	env := e.newEnv(context.Background(), meta.types(), nil)
	var aggs []*Func
	for _, item := range sel.Items {
		collectAggregates(item.Expr, &aggs)
	}
	wp := wherePlan{original: sel.Where}
	b, ok := bindManagedSegmentFixed(plan, wp, aggs, env)
	if !ok || len(b.groups) != 2 || len(b.spec.Reductions) != 8 {
		t.Fatalf("incorrect Q1 binding: %+v", b)
	}
	for _, slot := range b.spec.Groups {
		if b.spec.Scales[slot] != nil || !meta.SnapshotArrow.Strings[b.fields[slot]] {
			t.Fatalf("group %q was not bound as text", b.fields[slot])
		}
	}
	if b.types[2].scale != 4 || b.types[3].scale != 6 {
		t.Fatalf("wrong exact SUM scales: %+v", b.types)
	}
	for _, reduction := range b.spec.Reductions[4:7] {
		if reduction.Op != "sum" || reduction.Input == nil {
			t.Fatalf("AVG did not bind to a null-aware exact SUM: %+v", reduction)
		}
	}
	delete(meta.SnapshotArrow.Strings, "l_linestatus")
	if _, ok := bindManagedSegmentFixed(plan, wp, aggs, env); ok {
		t.Fatal("admitted Q1 without both text group fields projected")
	}
}
