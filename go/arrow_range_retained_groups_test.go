// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestArrowRetainedGroupCountReplyBudget(t *testing.T) {
	schema := arrow.NewSchema([]arrow.Field{
		{Name: "group_0", Type: arrow.BinaryTypes.Binary, Nullable: true},
		{Name: "count_0", Type: arrow.PrimitiveTypes.Int64},
		{Name: "value_0", Type: &arrow.Decimal128Type{Precision: 38}, Nullable: true},
	}, nil)
	builder := array.NewRecordBuilder(memory.DefaultAllocator, schema)
	defer builder.Release()
	builder.Field(0).(*array.BinaryBuilder).AppendValues([][]byte{[]byte("1"), []byte("2")}, nil)
	builder.Field(1).(*array.Int64Builder).AppendValues([]int64{7, 5}, nil)
	builder.Field(2).(*array.Decimal128Builder).AppendNulls(2)
	batch := builder.NewRecordBatch()
	defer batch.Release()
	binding := arrowFixedBinding{
		groups: []columnMeta{{Type: typeInt64}}, types: []arrowFixedShape{{}},
		strictCountBatch: true,
	}
	read := func(b arrowFixedBinding, limit int) (int64, error) {
		acc := &accumulator{fn: &Func{Name: "COUNT", Star: true}}
		err := b.read(batch, limit, nil, func([]Value) []*accumulator { return []*accumulator{acc} })
		return acc.count, err
	}
	var status adbc.Error
	if _, err := read(binding, 10); !errors.As(err, &status) || status.Code != adbc.StatusInvalidData {
		t.Fatalf("impossible COUNT total returned %v", err)
	}
	if got, err := read(binding, 12); err != nil || got != 12 {
		t.Fatalf("valid retained count reply returned %d, %v", got, err)
	}
	binding.strictCountBatch = false
	if got, err := read(binding, 10); err != nil || got != 12 {
		t.Fatalf("legacy count reply behavior changed: %d, %v", got, err)
	}
}

func TestArrowRetainedGroupUnknownPlanFallsBack(t *testing.T) {
	ctx := context.Background()
	missing := errors.New("ERR unknown command 'ARROW.SEGMENT.TABLEJOIN.PLAN.V4'")
	if used, err := arrowTableJoinError(ctx, arrowTableJoinProjectionCommand, missing); !used || err == nil {
		t.Fatalf("ordinary caller must keep its error: %v, %v", used, err)
	}
	ctx = context.WithValue(ctx, arrowRetainedRangeCountKey{}, true)
	if used, err := arrowTableJoinError(ctx, arrowTableJoinProjectionCommand, missing); used || err != nil {
		t.Fatalf("optional V4 must decline stale capability: %v, %v", used, err)
	}
	invalid := errorf(adbc.StatusInvalidData, "invalid plan response")
	if used, err := arrowTableJoinError(ctx, arrowTableJoinProjectionCommand, invalid); !used || err == nil {
		t.Fatalf("optional V4 swallowed invalid data: %v, %v", used, err)
	}
}
