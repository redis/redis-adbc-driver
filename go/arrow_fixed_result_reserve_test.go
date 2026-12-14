// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"math/big"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

type fixedResultAllocator struct {
	memory.Allocator
	reallocations int
}

func (a *fixedResultAllocator) Reallocate(size int, b []byte) []byte {
	a.reallocations++
	return a.Allocator.Reallocate(size, b)
}

func TestReserveFixedReaderKeepsRecords(t *testing.T) {
	mem := memory.NewCheckedAllocator(memory.DefaultAllocator)
	defer mem.AssertSize(t, 0)
	for _, p := range []int32{38, 57} {
		for i := range 2 {
			decimal := decimalType(p, 2)
			cols := make([]resultColumn, 2)
			cols[i], cols[1-i] = resultColumn{"k", typeInt64}, resultColumn{"amount", decimal}
			rows := make([][]Value, 2541)
			for j := range rows {
				rows[j] = make([]Value, 2)
				rows[j][i] = intValue(typeInt64, int64(j))
				rows[j][1-i] = decimalValue(big.NewInt(int64(20-j)), p, 2)
			}
			rows[0][i] = nullValue(typeInt64)
			rows[1][1-i] = nullValue(decimal)
			var readers [2]array.RecordReader
			var growth [2]int
			for n, flag := range []string{"0", "1"} {
				t.Setenv(reserveFixedReaderOption, flag)
				allocator := &fixedResultAllocator{Allocator: mem}
				reader, err := recordsReader(allocator, cols, rows)
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Release()
				readers[n], growth[n] = reader, allocator.reallocations
			}
			if !readers[0].Schema().Equal(readers[1].Schema()) ||
				!readers[0].Next() || !readers[1].Next() || !array.RecordEqual(readers[0].RecordBatch(), readers[1].RecordBatch()) ||
				readers[0].Next() || readers[1].Next() {
				t.Fatalf("changed batch shape or values for decimal(%d,2), key slot %d", p, i)
			}
			if growth[1] >= growth[0] {
				t.Fatalf("reservation did not reduce growth calls: %v", growth)
			}
		}
	}
}

func TestReserveFixedReaderPreservesFirstError(t *testing.T) {
	decimal := decimalType(57, 2)
	cols := []resultColumn{{"amount", decimal}, {"k", typeInt64}}
	rows := make([][]Value, 128)
	for i := range rows {
		rows[i] = []Value{decimalValue(big.NewInt(17), 57, 2), intValue(typeInt64, 3)}
	}
	rows[23] = []Value{decimalValue(pow10(57), 57, 2), stringValue("not an integer")}
	mem := memory.NewCheckedAllocator(memory.DefaultAllocator)
	defer mem.AssertSize(t, 0)
	for _, flag := range []string{"0", "1"} {
		t.Setenv(reserveFixedReaderOption, flag)
		reader, err := recordsReader(mem, cols, rows)
		if reader != nil {
			reader.Release()
			t.Fatal("returned a reader after conversion failed")
		}
		want := numericFieldOverflow(decimal)
		if err == nil || sqlState(err) != sqlState(want) || err.Error() != want.Error() {
			t.Fatalf("mode %s first error = %v, want %v", flag, err, want)
		}
	}
}

func TestReserveFixedReaderAdmission(t *testing.T) {
	t.Setenv(reserveFixedReaderOption, "1")
	cols := []resultColumn{{"k", typeInt64}, {"amount", decimalType(57, 2)}}
	if !reserveFixedReader(cols, 128) || !reserveFixedReader(cols, 8192) ||
		reserveFixedReader(cols, 127) || reserveFixedReader(cols, 8193) {
		t.Fatal("fixed reader reservation crossed a row limit")
	}
	cols[0].Type = typeString
	if reserveFixedReader(cols, 2541) {
		t.Fatal("variable-width output reached fixed reader reservation")
	}
}
