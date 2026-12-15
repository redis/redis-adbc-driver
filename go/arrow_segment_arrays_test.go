// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"math"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestSegmentArraysOwnershipNarrowingAndNulls(t *testing.T) {
	mem := memory.NewCheckedAllocator(memory.DefaultAllocator)
	defer mem.AssertSize(t, 0)
	b := array.NewInt64Builder(mem)
	b.AppendValues([]int64{math.MinInt16, 0, math.MaxInt16}, []bool{true, false, true})
	src := b.NewInt64Array()
	b.Release()
	retained, err := segmentOutputArray(mem, src, arrow.PrimitiveTypes.Int64)
	if err != nil {
		t.Fatal(err)
	}
	src.Release()
	for _, typ := range []arrow.DataType{arrow.PrimitiveTypes.Int16, arrow.PrimitiveTypes.Int32, arrow.FixedWidthTypes.Date32} {
		a, err := segmentOutputArray(mem, retained, typ)
		if err != nil {
			t.Fatal(err)
		}
		if a.Len() != 3 || !a.IsNull(1) || a.IsNull(0) {
			t.Fatal("lost narrowing NULLs")
		}
		switch a := a.(type) {
		case *array.Int16:
			if a.Value(0) != math.MinInt16 || a.Value(2) != math.MaxInt16 {
				t.Fatal("smallint changed")
			}
		case *array.Int32:
			if a.Value(0) != math.MinInt16 || a.Value(2) != math.MaxInt16 {
				t.Fatal("integer changed")
			}
		case *array.Date32:
			if a.Value(0) != math.MinInt16 || a.Value(2) != math.MaxInt16 {
				t.Fatal("date changed")
			}
		}
		a.Release()
	}
	retained.Release()
	b = array.NewInt64Builder(mem)
	b.Append(math.MaxInt64)
	overflow := b.NewInt64Array()
	b.Release()
	for _, typ := range []arrow.DataType{arrow.PrimitiveTypes.Int16, arrow.PrimitiveTypes.Int32, arrow.FixedWidthTypes.Date32} {
		a, err := segmentOutputArray(mem, overflow, typ)
		if a != nil {
			a.Release()
		}
		if err == nil {
			t.Fatal("accepted narrowing overflow")
		}
	}
	overflow.Release()
	sb := array.NewStringBuilder(mem)
	sb.Append(string([]byte{'a', 0, 'b'}))
	sb.Append("")
	sb.AppendNull()
	values := sb.NewStringArray()
	sb.Release()
	ib := array.NewInt32Builder(mem)
	ib.AppendValues([]int32{0, 1, 2, 0}, []bool{true, true, true, false})
	indices := ib.NewInt32Array()
	ib.Release()
	dict := array.NewDictionaryArray(&arrow.DictionaryType{IndexType: arrow.PrimitiveTypes.Int32, ValueType: arrow.BinaryTypes.String}, indices, values)
	indices.Release()
	values.Release()
	out, err := segmentOutputArray(mem, dict, arrow.BinaryTypes.String)
	dict.Release()
	if err != nil {
		t.Fatal(err)
	}
	text := out.(*array.String)
	if text.Value(0) != string([]byte{'a', 0, 'b'}) || text.Value(1) != "" || !text.IsNull(2) || !text.IsNull(3) {
		t.Fatal("dictionary NULL/empty/NUL changed")
	}
	out.Release()
}
