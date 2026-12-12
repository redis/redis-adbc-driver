// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "testing"

func TestSegmentAverageBranchesPreserveUnionTypes(t *testing.T) {
	makeLeaf := func(quantity, price ColType) *selectPlan {
		return &selectPlan{
			items: []planItem{
				{expr: &ColumnRef{Name: "fact.quantity"}, typ: quantity},
				{expr: &ColumnRef{Name: "fact.price"}, typ: price},
			},
			meta: &tableMeta{join: &joinPlan{}},
		}
	}
	quantity, price := ColType{Kind: KindInt32}, decimalType(7, 2)
	left, right := makeLeaf(quantity, price), makeLeaf(quantity, price)
	union := &selectPlan{items: left.items, setop: &setOpPlan{op: "UNION", all: true, left: left, right: right}}
	var branches []*selectPlan
	if !segmentAverageBranches(union, union.items, &branches) || len(branches) != 2 {
		t.Fatal("the union with identical source types should be eligible")
	}
	right.items[1].typ = decimalType(8, 3)
	branches = nil
	if segmentAverageBranches(union, union.items, &branches) {
		t.Fatal("a branch that requires decimal rescaling must use the normal union")
	}
}
