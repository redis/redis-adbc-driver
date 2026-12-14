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
	"math/big"
	"strings"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

func decimalLiteral(t *testing.T, s string) Value {
	t.Helper()
	d, scale, err := parseDecimal(s)
	if err != nil {
		t.Fatal(err)
	}
	return decimalValue(d, 0, scale) // an unconstrained NUMERIC's value
}

// appendDecimals appends values of the given type to a builder for its Arrow
// type and renders them at the builder's scale, or returns the first error.
func appendDecimals(t *testing.T, typ ColType, values ...Value) ([]string, error) {
	t.Helper()
	b := array.NewBuilder(memory.DefaultAllocator, typ.ArrowType())
	defer b.Release()
	for _, v := range values {
		v, err := Coerce(v, typ)
		if err != nil {
			t.Fatal(err)
		}
		if err := appendValue(b, typ, v); err != nil {
			return nil, err
		}
	}
	arr := b.NewArray()
	defer arr.Release()
	out := make([]string, arr.Len())
	for i := range out {
		out[i] = exactCell(arr, i)
	}
	return out, nil
}

// An unconstrained NUMERIC value keeps its computed scale through Coerce.
// Where its Arrow type isn't resolved from the values (decimal256(76,16)),
// appendValue rescales it exactly, or fails instead of losing digits.
func TestAppendValueRescalesDecimal(t *testing.T) {
	unconstrained := ColType{Kind: KindDecimal}
	if got := unconstrained.ArrowType(); !arrow.TypeEqual(got, fallbackNumeric) {
		t.Fatalf("fallback %s, want %s", got, fallbackNumeric)
	}
	got, err := appendDecimals(t, unconstrained,
		decimalLiteral(t, "1537228672809129301.3"), decimalLiteral(t, "-1537228672809129301.3"),
		decimalLiteral(t, "0.25000000000000000000"), // scale 20, zeros past 16
		decimalLiteral(t, "7"), intValue(ColType{Kind: KindInt64}, -12),
		decimalLiteral(t, "123456789012345678901234567890123456789012345678901234567890.1234567890123456"),
		nullValue(unconstrained))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"1537228672809129301.3000000000000000", "-1537228672809129301.3000000000000000",
		"0.2500000000000000", "7.0000000000000000", "-12.0000000000000000",
		"123456789012345678901234567890123456789012345678901234567890.1234567890123456", "NULL",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("got  %q\nwant %q", got, want)
	}

	// Nested fields have the same fallback.
	list := arrayOf(unconstrained)
	got, err = appendDecimals(t, list, arrayValue([]Value{decimalLiteral(t, "1.5"), decimalLiteral(t, "-0.001")}, unconstrained))
	if err != nil {
		t.Fatal(err)
	}
	if want := "[1.5000000000000000,-0.0010000000000000]"; len(got) != 1 || got[0] != want {
		t.Errorf("list: got %q, want %q", got, want)
	}

	for _, value := range []string{
		"0.33333333333333333333",      // 20 fractional digits
		"-0.00000000000000001",        // 17
		"1" + strings.Repeat("0", 60), // 61 integer digits
		"150770949527755462787838729576215150452780818875465491501323752382978536243.2",
	} {
		_, err := appendDecimals(t, unconstrained, decimalLiteral(t, value))
		if sqlState(err) != stateNumericRange || !strings.Contains(err.Error(), value) ||
			!strings.Contains(err.Error(), "decimal256(76, 16)") || !strings.Contains(err.Error(), "CAST") {
			t.Errorf("%s: error %v, want numeric_value_out_of_range naming the value, the Arrow type and a CAST", value, err)
		}
	}
	// The largest values that fit.
	for _, value := range []string{strings.Repeat("9", 60) + "." + strings.Repeat("9", 16), "-0.0000000000000001"} {
		got, err := appendDecimals(t, unconstrained, decimalLiteral(t, value))
		if err != nil || len(got) != 1 || got[0] != value {
			t.Errorf("%s: got %q, %v", value, got, err)
		}
	}
}

// A value whose type the column declares appends unchanged, and one of
// another scale is rescaled to the builder's.
func TestAppendValueDecimalBuilderScale(t *testing.T) {
	typ := decimalType(10, 2)
	got, err := appendDecimals(t, typ, decimalLiteral(t, "12345678.91"), decimalLiteral(t, "-0.5"))
	if err != nil || strings.Join(got, " ") != "12345678.91 -0.50" {
		t.Errorf("NUMERIC(10,2): %q, %v", got, err)
	}
	// Without Coerce (appendValue's caller coerces): a NUMERIC(12,4) value in
	// a decimal(10,2) builder is rescaled when exact, and refused otherwise.
	b := array.NewBuilder(memory.DefaultAllocator, typ.ArrowType())
	defer b.Release()
	if err := appendValue(b, typ, decimalValue(big.NewInt(-12300), 12, 4)); err != nil {
		t.Fatal(err)
	}
	for _, v := range []Value{decimalValue(big.NewInt(12345), 12, 4), decimalValue(big.NewInt(10_000_000_000), 12, 2)} {
		if err := appendValue(b, typ, v); sqlState(err) != stateNumericRange {
			t.Errorf("%s in decimal(10, 2): %v, want numeric_value_out_of_range", formatDecimal(v.D, v.T.Scale), err)
		}
	}
	arr := b.NewArray()
	defer arr.Release()
	if arr.Len() != 1 || exactCell(arr, 0) != "-1.23" {
		t.Errorf("got %d values, first %q", arr.Len(), exactCell(arr, 0))
	}
}
