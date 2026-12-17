// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"errors"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
	"testing"
)

func TestSourceFallbackConversionRemainsBounded(t *testing.T) {
	b := array.NewInt64Builder(memory.DefaultAllocator)
	defer b.Release()
	for i := range 16384 {
		b.Append(int64(i))
	}
	a := b.NewArray()
	defer a.Release()
	rec := array.NewRecordBatch(arrow.NewSchema([]arrow.Field{{Name: "n", Type: arrow.PrimitiveTypes.Int64}}, nil), []arrow.Array{a}, 16384)
	defer rec.Release()
	for _, fail := range []bool{false, true} {
		calls := 0
		sentinel := errors.New("stop")
		n, e := convertSourceArrowSlices(rec, func(part arrow.RecordBatch) (int64, error) {
			calls++
			if part.NumRows() > 4096 {
				t.Fatal("generic row materialization grew")
			}
			if fail && calls == 2 {
				return -1, sentinel
			}
			if got := part.Column(0).(*array.Int64).Value(0); got != int64(calls-1)*4096 {
				t.Fatal("slice offset lost")
			}
			return part.NumRows(), nil
		})
		if fail {
			if n != 4096 || !errors.Is(e, sentinel) || calls != 2 {
				t.Fatalf("n=%d calls=%d err=%v", n, calls, e)
			}
		} else if n != 16384 || e != nil || calls != 4 {
			t.Fatalf("n=%d calls=%d err=%v", n, calls, e)
		}
	}
}
