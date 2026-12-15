// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/big"
	"strconv"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

type nativeTypedSumTestRow struct {
	key   *string
	count int64
	sum   *big.Int
}

func nativeTypedSumTestBatch(rows []nativeTypedSumTestRow) arrow.RecordBatch {
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "group_0", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "count_0", Type: arrow.PrimitiveTypes.Int64},
		{Name: "value_0", Type: &arrow.Decimal128Type{Precision: 38}, Nullable: true},
	}, nil)
	builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer builder.Release()
	for _, row := range rows {
		if row.key == nil {
			builder.Field(0).AppendNull()
		} else {
			builder.Field(0).(*array.BinaryBuilder).Append([]byte(*row.key))
		}
		builder.Field(1).(*array.Int64Builder).Append(row.count)
		if row.sum == nil {
			builder.Field(2).AppendNull()
		} else {
			builder.Field(2).(*array.Decimal128Builder).Append(decimal128.FromBigInt(row.sum))
		}
	}
	return builder.NewRecordBatch()
}

func mergeNativeTypedSumForTest(ctx context.Context, bound arrowFixedBinding, aggs []*Func, result ColType,
	read func(func(arrow.RecordBatch, int) error) (bool, error)) ([]aggGroup, bool, error) {
	groups, used, err := readNativeTypedSum(ctx, bound, read)
	if err != nil || !used {
		return nil, used, err
	}
	out, err := finishNativeTypedSumGroups(ctx, bound.groups[0], aggs, result, groups)
	return out, true, err
}

func TestNativeTypedSumSharesRepeatedHavingAggregate(t *testing.T) {
	t.Setenv("REDIS_ARROW_NATIVE_TYPED_SUM_MERGE", "1")
	_, plan := deferredTestPlan(t, `WITH sales(k, cost, qty) AS
		(VALUES (1, CAST(2 AS DECIMAL(15,2)), CAST(3 AS BIGINT)))
		SELECT k, SUM(cost*qty) FROM sales
		GROUP BY k HAVING SUM(cost*qty) > 0`)
	aggs := plan.aggregateCalls()
	if len(aggs) != 2 || aggs[0] == aggs[1] {
		t.Fatalf("expected two distinct SUM nodes, got %v", aggs)
	}
	typ, err := inferType(aggs[0], plan.meta.types(), nil)
	if err != nil {
		t.Fatal(err)
	}
	bound := arrowFixedBinding{
		groups: []columnMeta{{Name: "k", Type: typeInt64}},
		types:  []arrowFixedShape{{kind: KindDecimal, scale: typ.Scale}, {kind: KindDecimal, scale: typ.Scale}},
		spec:   arrowFixedPlan{Reductions: []arrowFixedReduction{{Op: "sum"}, {Op: "sum"}}},
	}
	if result, ok := nativeTypedSumType(context.Background(), bound, aggs, plan.meta.types()); !ok || result != typ {
		t.Fatalf("repeated exact SUM declined: %v", result)
	}
	different := *aggs[1]
	different.Args = []Expr{&ColumnRef{Name: "cost"}}
	if _, ok := nativeTypedSumType(context.Background(), bound, []*Func{aggs[0], &different}, plan.meta.types()); ok {
		t.Fatal("different SUM operands were merged")
	}
	stage := bound
	stage.types = stage.types[:1]
	key := "12"
	batch := nativeTypedSumTestBatch([]nativeTypedSumTestRow{{&key, 1, big.NewInt(600)}})
	defer batch.Release()
	out, used, err := mergeNativeTypedSumForTest(t.Context(), stage, aggs, typ, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		return true, consume(batch, 1)
	})
	if err != nil || !used || len(out) != 1 || len(out[0].results) != 2 ||
		out[0].results[aggs[0]].Text() != "6.00" || out[0].results[aggs[1]].Text() != "6.00" {
		t.Fatalf("shared partial did not satisfy both SQL nodes: %v %t %v", out, used, err)
	}
}

func TestNativeTypedSumMergeKeepsNullableGroupsAndWideCoefficients(t *testing.T) {
	typ := decimalType(38, 2)
	agg := &Func{Name: "SUM", Args: []Expr{&ColumnRef{Name: "amount"}}}
	bound := arrowFixedBinding{
		groups: []columnMeta{{Name: "k", Type: typeInt64}},
		types:  []arrowFixedShape{{kind: KindDecimal, scale: 2}},
	}
	negative, zero := "-1", "0"
	wide := new(big.Int).Sub(pow10(38), big.NewInt(1))
	pages := []arrow.RecordBatch{
		nativeTypedSumTestBatch([]nativeTypedSumTestRow{
			{&negative, 1, wide}, {nil, 0, nil}, {&zero, 1, big.NewInt(0)},
		}),
		nativeTypedSumTestBatch([]nativeTypedSumTestRow{
			{&negative, 1, wide}, {&zero, 1, big.NewInt(-12)}, {nil, 0, nil},
		}),
	}
	for _, page := range pages {
		defer page.Release()
	}
	read := func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		for _, page := range pages {
			if err := consume(page, 3); err != nil {
				return true, err
			}
		}
		return true, nil
	}
	groups, used, err := mergeNativeTypedSumForTest(t.Context(), bound, []*Func{agg}, typ, read)
	if err != nil || !used || len(groups) != 3 {
		t.Fatalf("groups=%v used=%t err=%v", groups, used, err)
	}
	if groups[0].rep["k"].I != -1 || !groups[1].rep["k"].Null || groups[2].rep["k"].Null ||
		groups[2].rep["k"].I != 0 || !groups[1].results[agg].Null ||
		groups[0].results[agg].D.Cmp(new(big.Int).Lsh(wide, 1)) != 0 ||
		groups[0].results[agg].T != typ || groups[2].results[agg].Text() != "-0.12" {
		t.Fatalf("group order, exact sums or NULLs changed: %v", groups)
	}
}

func TestNativeTypedSumMergeRefusesInvalidReplyOrBudget(t *testing.T) {
	bound := arrowFixedBinding{
		groups: []columnMeta{{Name: "k", Type: typeInt64}},
		types:  []arrowFixedShape{{kind: KindDecimal, scale: 2}},
	}
	typ := decimalType(38, 2)
	agg := &Func{Name: "SUM"}
	valid := "1"
	invalid := nativeTypedSumTestBatch([]nativeTypedSumTestRow{{&valid, 0, big.NewInt(1)}})
	defer invalid.Release()
	rows := make([]nativeTypedSumTestRow, arrowFixedGroupLimit+1)
	for i := range rows {
		key := strconv.Itoa(i)
		rows[i] = nativeTypedSumTestRow{key: &key}
	}
	overBudget := nativeTypedSumTestBatch(rows)
	defer overBudget.Release()
	for _, tt := range []struct {
		name      string
		page      arrow.RecordBatch
		wantError bool
	}{
		{"invalid reply", invalid, true}, {"over budget", overBudget, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			read := func(consume func(arrow.RecordBatch, int) error) (bool, error) {
				return true, consume(tt.page, int(tt.page.NumRows()))
			}
			groups, used, err := mergeNativeTypedSumForTest(t.Context(), bound, []*Func{agg}, typ, read)
			if len(groups) != 0 || used != tt.wantError || (err != nil) != tt.wantError {
				t.Fatalf("partial groups=%d used=%t err=%v", len(groups), used, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err := mergeNativeTypedSumForTest(ctx, bound, []*Func{agg}, typ, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		return true, consume(invalid, 1)
	})
	if err == nil {
		t.Fatal("cancelled merge did not return an error")
	}
}

func TestNativeTypedSumFinishThresholdFloorsSignedCoefficients(t *testing.T) {
	for _, tc := range []struct {
		threshold string
		want      string
	}{
		{"-1.235", "-124"}, {"-1.230", "-123"}, {"-0.0001", "-1"},
		{"1.235", "123"}, {"1", "100"}, {"0", "0"},
	} {
		got, ok := nativeSumFloor(decimalLiteral(t, tc.threshold), 2)
		if !ok || got.String() != tc.want {
			t.Fatalf("threshold %s: floor = %v, want %s", tc.threshold, got, tc.want)
		}
	}
}

func TestNativeTypedSumFinishPreservesTiesNullsAndWideSort(t *testing.T) {
	e := &executor{}
	e.ensureCache()
	sq := &Subquery{}
	typ := decimalType(38, 2)
	finish := nativeTypedSumFinish{
		subtotal: groupedHavingSubtotal{subquery: sq, result: typ},
		keyType:  typeInt64, sumType: typ, keySlot: 0,
	}
	e.cache.sub[sq] = [][]Value{{decimalLiteral(t, "-1.235")}}
	amount := func(key, raw int64) nativeTypedSumGroup {
		group := nativeTypedSumGroup{key: nativeTypedSumKey{key: key}}
		group.sum.add(decimal128.FromI64(raw))
		return group
	}
	nullable := amount(0, 2)
	nullable.key.null = true
	wide := new(big.Int).Lsh(big.NewInt(1), 128)
	groups := []nativeTypedSumGroup{
		amount(7, 0), amount(2, 0), amount(1, -124), amount(3, -123), nullable,
		{key: nativeTypedSumKey{key: 90}, sum: compactFixedCoefficient{wide: wide, present: true}},
		{key: nativeTypedSumKey{key: 6}},
	}
	rows, used, err := finish.rows(t.Context(), e, groups, nil)
	if err != nil || !used || len(rows) != 5 {
		t.Fatalf("rows=%v used=%t err=%v", rows, used, err)
	}
	if rows[0][0].I != 90 || rows[0][1].D.Cmp(wide) != 0 || !rows[1][0].Null ||
		rows[2][0].I != 7 || rows[3][0].I != 2 || rows[4][1].Text() != "-1.23" {
		t.Fatalf("wide ordering, NULL, ties, or negative threshold changed: %v", rows)
	}
	e.cache.sub[sq] = [][]Value{{nullValue(typ)}}
	rows, used, err = finish.rows(t.Context(), e, groups, nil)
	if err != nil || !used || rows == nil || len(rows) != 0 {
		t.Fatalf("NULL threshold must reject every group: rows=%v used=%t err=%v", rows, used, err)
	}
	e.cache.sub[sq] = [][]Value{{stringValue("unexpected threshold")}}
	if _, used, err := finish.rows(t.Context(), e, groups, nil); used || err != nil {
		t.Fatal("unsupported threshold did not leave ordinary finishing available")
	}
}
