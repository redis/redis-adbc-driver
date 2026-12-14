// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/big"
	"reflect"
	"strconv"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestNativeGroupedDecimalSumEligibility(t *testing.T) {
	types := map[string]ColType{"price": decimalType(15, 2), "discount": decimalType(15, 2)}
	expr := &Binary{Op: "*", L: &ColumnRef{Name: "price"}, R: &Binary{
		Op: "-", L: &Literal{V: intValue(typeInt32, 1)}, R: &ColumnRef{Name: "discount"},
	}}
	sum := &Func{Name: "SUM", Args: []Expr{expr}}
	bound := arrowFixedBinding{
		groups: make([]columnMeta, 7),
		types:  []arrowFixedShape{{kind: KindDecimal, scale: 4}},
		spec:   arrowFixedPlan{Reductions: []arrowFixedReduction{{Op: "sum"}}},
	}
	if typ, ok := nativeGroupedDecimalSumType(bound, []*Func{sum}, types); !ok || typ.Scale != 4 {
		t.Fatalf("grouped price times one minus discount: %+v, %t", typ, ok)
	}
	bound.types[0].scale = 2
	if _, ok := nativeGroupedDecimalSumType(bound, []*Func{sum}, types); ok {
		t.Fatal("accepted mismatched SQL and native scales")
	}
	bound.types[0].scale = 4
	sum.Distinct = true
	if _, ok := nativeGroupedDecimalSumType(bound, []*Func{sum}, types); ok {
		t.Fatal("accepted DISTINCT")
	}
}

type nativeGroupedDecimalTestRow struct {
	keys  [4]string
	nulls uint8
	count int64
	sum   *big.Int
}

func nativeGroupedDecimalTestBatch(rows []nativeGroupedDecimalTestRow) arrow.RecordBatch {
	fields := []arrow.Field{
		{Name: "group_0", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "group_1", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "group_2", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "group_3", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "count_0", Type: arrow.PrimitiveTypes.Int64},
		{Name: "value_0", Type: &arrow.Decimal128Type{Precision: 38}, Nullable: true},
	}
	builder := array.NewRecordBuilder(memory.DefaultAllocator, arrow.NewSchema(fields, nil))
	defer builder.Release()
	for _, row := range rows {
		for j, key := range row.keys {
			col := builder.Field(j).(*array.BinaryBuilder)
			if row.nulls&(1<<j) != 0 {
				col.AppendNull()
			} else {
				col.Append([]byte(key))
			}
		}
		builder.Field(4).(*array.Int64Builder).Append(row.count)
		if row.sum == nil {
			builder.Field(5).AppendNull()
		} else {
			builder.Field(5).(*array.Decimal128Builder).Append(decimal128.FromBigInt(row.sum))
		}
	}
	return builder.NewRecordBatch()
}

func TestNativeGroupedDecimalSumMatchesOrdinaryPartials(t *testing.T) {
	keys := [4]string{"1", "ab", "c", "1.50"}
	bigTerm := new(big.Int).Exp(big.NewInt(10), big.NewInt(37), nil)
	bigTerm.Mul(bigTerm, big.NewInt(9))
	negative := new(big.Int).Neg(bigTerm)
	waves := [][]nativeGroupedDecimalTestRow{{
		{keys, 0, 1, bigTerm},
		{[4]string{"1", "a", "bc", "1.50"}, 0, 1, big.NewInt(11)},
		{[4]string{"2", "", "x", "0.00"}, 1 << 0, 0, nil},
		{keys, 0, 1, bigTerm},
	}, {
		{keys, 0, 1, negative},
		{keys, 0, 1, negative},
		{[4]string{"1", "ab", "c", "1.5"}, 0, 1, big.NewInt(5)},
		{[4]string{"1", "", "c", "1.50"}, 0, 1, big.NewInt(13)},
		{[4]string{"1", "", "c", "1.50"}, 1 << 1, 1, big.NewInt(17)},
	}}
	read := func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		for _, wave := range waves {
			batch := nativeGroupedDecimalTestBatch(wave)
			err := consume(batch, len(wave))
			batch.Release()
			if err != nil {
				return true, err
			}
		}
		return true, nil
	}
	for _, scale := range []int32{0, 2, 4, 18} {
		types := map[string]ColType{"price": decimalType(30, scale)}
		agg := &Func{Name: "SUM", Args: []Expr{&ColumnRef{Name: "price"}}}
		bound := arrowFixedBinding{
			groups: []columnMeta{{Name: "key", Type: typeInt64}, {Name: "a", Type: typeString},
				{Name: "b", Type: typeString}, {Name: "balance", Type: decimalType(15, 2)}},
			types: []arrowFixedShape{{kind: KindDecimal, scale: scale}}, memoPartialGroups: true,
			spec: arrowFixedPlan{Reductions: []arrowFixedReduction{{Op: "sum"}}},
		}
		result, eligible := nativeGroupedDecimalSumType(bound, []*Func{agg}, types)
		if !eligible || result.Scale != scale {
			t.Fatalf("scale %d rejected", scale)
		}
		var exec executor
		want, used, err := exec.mergeArrowFixedGroups(t.Context(), bound, []*Func{agg}, types, &evalEnv{}, read)
		if err != nil || !used || len(want) != 5 {
			t.Fatalf("ordinary merge used=%t groups=%d err=%v", used, len(want), err)
		}
		metrics := &arrowHashScanMetrics{}
		ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics)
		got, used, err := mergeNativeGroupedDecimalSum(ctx, bound, agg, result, read, nil)
		if err != nil || !used || len(got) != len(want) {
			t.Fatalf("typed merge used=%t groups=%d err=%v", used, len(got), err)
		}
		for i, group := range got {
			g, w := group.results[agg], want[i].results[agg]
			if !reflect.DeepEqual(group.rep, want[i].rep) || g.T != w.T || g.Null != w.Null {
				t.Fatalf("scale %d group %d: different representative, result type or NULL state", scale, i)
			}
			if !g.Null && g.D.Cmp(w.D) != 0 {
				t.Fatalf("scale %d group %d: got %s, want %s", scale, i, g.Text(), w.Text())
			}
		}
		if metrics.nativeGroupedDecimalSumPlans.Load() != 1 || metrics.nativeGroupedDecimalSumPartials.Load() != 9 ||
			metrics.nativeGroupedDecimalSumGroups.Load() != 5 || metrics.managedFixedPartialGroupMemoHits.Load() != 3 {
			t.Fatal("missing typed partials, unique groups or verified tuple hits")
		}
	}
}

func TestNativeGroupedDecimalSumBudgetAndInvalidPartials(t *testing.T) {
	bound := arrowFixedBinding{
		groups: []columnMeta{{Type: typeInt64}, {Type: typeString}, {Type: typeString}, {Type: typeString}},
		types:  []arrowFixedShape{{kind: KindDecimal}},
	}
	rows := make([]nativeGroupedDecimalTestRow, arrowFixedGroupLimit+2)
	for i := range rows {
		rows[i] = nativeGroupedDecimalTestRow{keys: [4]string{strconv.Itoa(i), "1", "2", "3"}}
	}
	run := func() (bool, error) {
		batch := nativeGroupedDecimalTestBatch(rows)
		defer batch.Release()
		_, used, err := mergeNativeGroupedDecimalSum(t.Context(), bound, &Func{Name: "SUM"}, decimalType(38, 0),
			func(consume func(arrow.RecordBatch, int) error) (bool, error) { return true, consume(batch, len(rows)) }, nil)
		return used, err
	}
	if used, err := run(); used || err != nil {
		t.Fatalf("budget must fall back cleanly: used=%t err=%v", used, err)
	}
	rows[len(rows)-1].sum = big.NewInt(1)
	if used, err := run(); !used || err == nil {
		t.Fatalf("a malformed partial must remain an error at budget: used=%t err=%v", used, err)
	}
}
