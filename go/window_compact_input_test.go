// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"reflect"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/decimal128"
)

func TestCompactArmSumsMatchCompletePartitions(t *testing.T) {
	ctx := context.Background()
	makeGroup := func(item, day, coefficient int64, nullKeys uint8, missingSum bool) compactFixedWindowGroup {
		group := compactFixedWindowGroup{key: compactFixedWindowKey{values: [2]int64{item, day}, nulls: nullKeys}}
		if !missingSum {
			group.sum.add(decimal128.FromI64(coefficient))
		}
		return group
	}
	data := &compactWindowGroupResult{
		layout: compactFixedWindow{
			keys:      [2]columnMeta{{Type: typeInt64}, {Type: typeDate}},
			partition: 0, order: 1, result: ColType{Kind: KindDecimal, Precision: 38, Scale: 2}, output: []int{0, 1, 2},
			dateOrder: planOrder{desc: true, nullsLast: true},
		},
		groups: []compactFixedWindowGroup{
			makeGroup(8, 1, 50, 0, false),
			makeGroup(0, 4, 0, 1, true),
			makeGroup(8, 0, -200, 2, false),
			makeGroup(0, 5, 30, 1, false),
			makeGroup(8, 3, 100, 0, false),
			makeGroup(9, 1, 400, 0, false),
		},
	}
	all, _, err := data.layout.rows(ctx, data.groups)
	if err != nil {
		t.Fatal(err)
	}
	r, err := newCompactArmReader(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []int{2, 0, 4, 2} {
		v, err := r.sum(ctx, row)
		if err != nil || !reflect.DeepEqual(v, all[row][2]) {
			t.Fatalf("partition with NULL date at row %d: %v, %v; want %v", row, v, err, all[row][2])
		}
	}
	if r.rows != 3 {
		t.Fatalf("summed %d rows, expected only the first accessed partition", r.rows)
	}
	for _, row := range []int{1, 3} {
		v, err := r.sum(ctx, row)
		if err != nil || !reflect.DeepEqual(v, all[row][2]) {
			t.Fatalf("NULL partition at row %d: %v, %v; want %v", row, v, err, all[row][2])
		}
	}
	if r.rows != 5 {
		t.Fatalf("summed %d rows, expected only the two accessed partitions", r.rows)
	}
}
