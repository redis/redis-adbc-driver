// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"testing"
	"unsafe"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestCompactGroupedJoinMergesNumericPartials(t *testing.T) {
	integer, decimal := typeInt64, decimalType(38, 2)
	layout := compactGroupedJoinLayout{outputs: []int{3, 1, 0, 2}, results: []ColType{integer, decimal}}
	bound := arrowFixedBinding{groups: []columnMeta{{Name: "left", Type: integer}, {Name: "right", Type: integer}},
		types: []arrowFixedShape{{kind: KindInt64}, {kind: KindDecimal, scale: 2}}}
	coefficient := &arrow.Decimal128Type{Precision: 38}
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "group_0", Type: arrow.BinaryTypes.Binary},
		{Name: "group_1", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "count_0", Type: arrow.PrimitiveTypes.Int64},
		{Name: "value_0", Type: coefficient, Nullable: true},
		{Name: "count_1", Type: arrow.PrimitiveTypes.Int64},
		{Name: "value_1", Type: coefficient, Nullable: true},
	}, nil)
	batch := func(first string, second *string, numbers ...int64) arrow.RecordBatch {
		builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
		defer builder.Release()
		builder.Field(0).(*array.BinaryBuilder).Append([]byte(first))
		if second == nil {
			builder.Field(1).AppendNull()
		} else {
			builder.Field(1).(*array.BinaryBuilder).Append([]byte(*second))
		}
		for i := range 2 {
			count := builder.Field(2 + 2*i).(*array.Int64Builder)
			value := builder.Field(3 + 2*i).(*array.Decimal128Builder)
			if len(numbers) == 0 {
				count.Append(0)
				value.AppendNull()
			} else {
				count.Append(1)
				value.Append(decimal128.FromI64(numbers[i]))
			}
		}
		return builder.NewRecordBatch()
	}
	zero := "0"
	pages := []arrow.RecordBatch{batch("15", nil, 5, 125), batch("15", nil, -2, 225), batch("0", &zero)}
	for _, page := range pages {
		defer page.Release()
	}
	rows, used, err := layout.run(context.Background(), bound, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		for _, page := range pages {
			if err := consume(page, 1); err != nil {
				return true, err
			}
		}
		return true, nil
	})
	if err != nil || !used || len(rows) != 2 {
		t.Fatalf("rows=%v used=%t err=%v", rows, used, err)
	}
	if rows[0][0].Text() != "3.50" || !rows[0][1].Null || rows[0][2].I != 15 || rows[0][3].I != 3 ||
		!rows[1][0].Null || rows[1][1].Null || rows[1][1].I != 0 || !rows[1][3].Null {
		t.Fatalf("group values or output order changed: %v", rows)
	}
}

func TestCompactGroupedJoinSumChecksIntegerOverflow(t *testing.T) {
	var sum compactFixedCoefficient
	sum.add(decimal128.FromI64(math.MaxInt64))
	sum.add(decimal128.FromI64(1))
	if _, err := compactGroupedJoinSum(&sum, typeInt64); err == nil {
		t.Fatal("expected bigint SUM overflow")
	}
	sum.add(decimal128.FromI64(-1))
	got, err := compactGroupedJoinSum(&sum, typeInt64)
	if err != nil || got.I != math.MaxInt64 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestCompactSharedDecimalGroupPayloadBudget(t *testing.T) {
	// Fixed payload only. Map bucket overhead and the exact decimal
	// coefficient's backing words are accounted for in execution allocation.
	perGroup := unsafe.Sizeof(compactGroupedJoinState{}) + unsafe.Sizeof(compactGroupedJoinKey{}) +
		unsafe.Sizeof(int(0)) + unsafe.Sizeof([]Value(nil)) + 3*unsafe.Sizeof(Value{})
	if compactSharedDecimalGroupLimit*perGroup > 2*1024*1024 {
		t.Fatalf("compact shared decimal group payload grew to %d bytes", compactSharedDecimalGroupLimit*perGroup)
	}
}
