// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestCompactWitnessGroupCounts(t *testing.T) {
	bound := arrowFixedBinding{
		groups: []columnMeta{{Name: "label", Type: typeString}, {Name: "k", Type: typeInt64}},
		types:  []arrowFixedShape{{}},
	}
	var result arrowWitnessCountGroups
	if !result.init(bound) {
		t.Fatal("count groups refused a text label and signed key")
	}
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "group_0", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "group_1", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "count_0", Type: arrow.PrimitiveTypes.Int64},
		{Name: "value_0", Type: &arrow.Decimal128Type{Precision: 38}, Nullable: true},
	}, nil)
	builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer builder.Release()
	batch := func(labels, keys [][]byte, counts []int64) arrow.RecordBatch {
		for i, n := range counts {
			for slot, text := range [][]byte{labels[i], keys[i]} {
				column := builder.Field(slot).(*array.BinaryBuilder)
				if text == nil {
					column.AppendNull()
				} else {
					column.Append(text)
				}
			}
			builder.Field(2).(*array.Int64Builder).Append(n)
			builder.Field(3).(*array.Decimal128Builder).AppendNull()
		}
		return builder.NewRecordBatch()
	}
	min := []byte("-9223372036854775808")
	first := batch([][]byte{nil, {}, {}, {}}, [][]byte{min, min, nil, []byte("0")}, []int64{1, 2, 1, 1})
	defer first.Release()
	second := batch([][]byte{{}}, [][]byte{min}, []int64{3})
	defer second.Release()
	if err := result.read(first, 5); err != nil {
		t.Fatal(err)
	}
	if err := result.read(second, 3); err != nil {
		t.Fatal(err)
	}
	if len(result.rows) != 4 || result.rows[1].count != 5 ||
		!result.value(0, "label").Null || result.value(1, "label").Null ||
		!result.value(2, "k").Null || result.value(3, "k").Null {
		t.Fatalf("incorrect typed group keys or counts: %+v", result.rows)
	}
	bad := batch([][]byte{{}, {}}, [][]byte{min, nil}, []int64{2, 2})
	defer bad.Release()
	if err := result.read(bad, 3); err == nil {
		t.Fatal("accepted a count larger than the reply's input bound")
	}
}
