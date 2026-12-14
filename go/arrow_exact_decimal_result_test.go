// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"math/big"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func TestArrowExactDecimalResultBoundaries(t *testing.T) {
	for _, precision := range []int32{1, 38, 39, 76} {
		for _, scale := range []int32{0, min(2, precision), -1} {
			typ := decimalType(precision, scale)
			power := pow10(precision)
			largest := new(big.Int).Sub(power, big.NewInt(1))
			minimum := new(big.Int).Neg(largest)
			for _, tc := range []struct {
				c        *big.Int
				overflow bool
			}{
				{new(big.Int).Sub(minimum, big.NewInt(2)), true},
				{new(big.Int).Sub(minimum, big.NewInt(1)), true},
				{minimum, false},
				{big.NewInt(0), false},
				{largest, false},
				{power, true},
			} {
				v := decimalValue(tc.c, precision, scale)
				original := tc.c.String()
				if got := exactArrowDecimalResult(v, typ); got != (!tc.overflow && scale >= 0) {
					t.Fatalf("numeric(%d,%d) coefficient %s uses shortcut=%t", precision, scale, tc.c, got)
				}
				cols := []resultColumn{{Name: "v", Type: typ}}
				rows := [][]Value{{nullValue(typ)}, {v}}
				var records [2]arrow.RecordBatch
				var errs [2]error
				for i, flag := range []string{"0", "1"} {
					t.Setenv(arrowExactDecimalResultOption, flag)
					records[i], errs[i] = buildRecord(memory.DefaultAllocator, cols, rows)
					if records[i] != nil {
						defer records[i].Release()
					}
				}
				if tc.overflow {
					if sqlState(errs[0]) != stateNumericRange || sqlState(errs[1]) != stateNumericRange ||
						errs[0].Error() != errs[1].Error() || records[0] != nil || records[1] != nil {
						t.Fatalf("numeric(%d,%d) overflow=%v", precision, scale, errs)
					}
					continue
				}
				if errs[0] != nil || errs[1] != nil || !records[0].Schema().Equal(records[1].Schema()) ||
					!array.Equal(records[0].Column(0), records[1].Column(0)) ||
					!records[1].Column(0).IsNull(0) {
					t.Fatalf("numeric(%d,%d) coefficient %s changed: %v", precision, scale, tc.c, errs)
				}
				if tc.c.String() != original {
					t.Fatalf("numeric(%d,%d) source coefficient %s changed during output", precision, scale, original)
				}
			}
		}
	}
}

func TestArrowExactDecimalResultUsesCoerceFallback(t *testing.T) {
	typ := decimalType(12, 2)
	alias := typ
	alias.Alias = "amount"
	aliased := decimalValue(big.NewInt(120), 12, 2)
	aliased.T = alias
	for _, tc := range []struct {
		v Value
		t ColType
	}{
		{aliased, alias},
		{aliased, typ},
		{nullValue(typ), typ},
		{decimalValue(nil, 12, 2), typ},
		{decimalValue(big.NewInt(125), 12, 3), typ},
		{decimalValue(big.NewInt(125), 0, 2), typ},
		{decimalValue(big.NewInt(125), 0, 2), decimalType(0, 2)},
		{decimalValue(big.NewInt(5), 2, 4), decimalType(2, 4)},
		{intValue(typeInt64, 5), typ},
	} {
		if exactArrowDecimalResult(tc.v, tc.t) {
			t.Fatalf("bypassed ordinary coercion from %v to %v", tc.v.T, tc.t)
		}
	}
	// The first overflowing value must still win over later conversion
	// errors, and a partial result must never escape the record builder.
	cols := []resultColumn{{Name: "v", Type: typ}, {Name: "later", Type: typeInt64}}
	rows := [][]Value{{decimalValue(big.NewInt(4), 12, 2), intValue(typeInt64, 5)},
		{decimalValue(pow10(12), 12, 2), stringValue("invalid integer")}}
	for _, flag := range []string{"0", "1"} {
		t.Setenv(arrowExactDecimalResultOption, flag)
		record, err := buildRecord(memory.DefaultAllocator, cols, rows)
		if record != nil {
			record.Release()
			t.Fatal("published a partial record after overflow")
		}
		if want := numericFieldOverflow(typ); sqlState(err) != sqlState(want) || err.Error() != want.Error() {
			t.Fatalf("mode %s returned %v, want %v", flag, err, want)
		}
	}
}
