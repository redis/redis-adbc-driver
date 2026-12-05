// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

import (
	"math"
	"math/big"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
)

// Issue #823: the declared SUM and AVG types, and the Arrow width they get.
func TestAggregateNumericResultTypes(t *testing.T) {
	for _, c := range []struct {
		fn   string
		arg  ColType
		want ColType
		id   arrow.Type
	}{
		{"SUM", typeInt64, decimalType(38, 0), arrow.DECIMAL128},
		{"SUM", typeInt32, typeInt64, arrow.INT64},
		{"SUM", decimalType(12, 2), decimalType(38, 2), arrow.DECIMAL128},
		{"SUM", decimalType(19, 0), decimalType(38, 0), arrow.DECIMAL128},
		{"SUM", decimalType(38, 9), decimalType(57, 9), arrow.DECIMAL256},
		{"AVG", typeInt16, decimalType(21, 16), arrow.DECIMAL128},
		{"AVG", typeInt32, decimalType(26, 16), arrow.DECIMAL128},
		{"AVG", typeInt64, decimalType(35, 16), arrow.DECIMAL128},
		{"AVG", decimalType(12, 2), decimalType(26, 16), arrow.DECIMAL128},
		{"AVG", decimalType(38, 16), decimalType(38, 16), arrow.DECIMAL128},
		{"AVG", decimalType(38, 20), decimalType(38, 20), arrow.DECIMAL128},
		{"AVG", decimalType(38, 15), decimalType(39, 16), arrow.DECIMAL256},
		{"AVG", decimalType(30, 4), decimalType(42, 16), arrow.DECIMAL256},
		{"AVG", decimalType(76, 0), decimalType(76, 16), arrow.DECIMAL256},
		{"AVG", decimalType(5, -3), decimalType(24, 16), arrow.DECIMAL128},
		{"AVG", decimalType(3, 5), decimalType(14, 16), arrow.DECIMAL128},
		// An unconstrained input keeps the widest declared type.
		{"AVG", decimalType(0, 0), decimalType(76, 16), arrow.DECIMAL256},
		{"SUM", decimalType(0, 0), decimalType(0, 0), arrow.DECIMAL256},
	} {
		got := inferFuncType(&Func{Name: c.fn}, []ColType{c.arg})
		if got != c.want {
			t.Errorf("%s(%s) = %s, want %s", c.fn, c.arg.SQLName(), got.SQLName(), c.want.SQLName())
		}
		if id := got.ArrowType().ID(); id != c.id {
			t.Errorf("%s(%s) is Arrow %s, want %s", c.fn, c.arg.SQLName(), id, c.id)
		}
	}
}

// The extreme results fit the declared precision.
func TestAggregateNumericResultBounds(t *testing.T) {
	// Fewer than 2^63 values of at most 2^63 in magnitude: below 2^126.
	if d := decimalDigits(new(big.Int).Lsh(big.NewInt(1), 126)); d > 38 {
		t.Fatalf("2^126 has %d digits", d)
	}
	mean := func(arg ColType, values ...Value) Value {
		t.Helper()
		var s exactSum
		for _, v := range values {
			s.add(v)
		}
		typ := inferFuncType(&Func{Name: "AVG"}, []ColType{arg})
		v, err := s.meanValue(typ)
		if err != nil {
			t.Fatal(err)
		}
		if v.T.Scale != typ.Scale || decimalDigits(v.D) > typ.Precision {
			t.Errorf("AVG(%s) = %s (%d digits, scale %d) exceeds %s", arg.SQLName(), v.Text(), decimalDigits(v.D), v.T.Scale, typ.SQLName())
		}
		return v
	}
	for _, c := range []struct {
		arg ColType
		v   []Value
	}{
		{typeInt64, []Value{intValue(typeInt64, math.MaxInt64), intValue(typeInt64, math.MaxInt64)}},
		{typeInt64, []Value{intValue(typeInt64, math.MinInt64)}},
		{typeInt64, []Value{intValue(typeInt64, math.MaxInt64), intValue(typeInt64, math.MaxInt64-1)}},
		{typeInt32, []Value{intValue(typeInt32, math.MinInt32)}},
		{typeInt16, []Value{intValue(typeInt16, math.MinInt16), intValue(typeInt16, math.MinInt16+1)}},
		// 9999999999.99, the largest NUMERIC(12,2), and a mean that rounds
		// up to it at scale 16.
		{decimalType(12, 2), []Value{decimalValue(big.NewInt(999999999999), 12, 2)}},
		{decimalType(12, 2), []Value{decimalValue(big.NewInt(999999999999), 12, 2), decimalValue(big.NewInt(999999999999), 12, 2), decimalValue(big.NewInt(999999999998), 12, 2)}},
		{decimalType(38, 20), []Value{decimalValue(new(big.Int).Sub(pow10(38), big.NewInt(1)), 38, 20)}},
	} {
		mean(c.arg, c.v...)
	}
}
