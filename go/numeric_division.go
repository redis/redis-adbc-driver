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
	"strconv"
)

func decimalDivisionLeading(n *big.Int, scale int32) (int32, int64) {
	if !n.IsInt64() || scale < -maxNumericIntDigits || scale > maxNumericScale {
		return decimalLeading(n, scale)
	}
	if n.Sign() == 0 {
		return 0, 0
	}
	// The normalized base-10000 digit contains the first one to four
	// coefficient digits, with trailing zeroes when the coefficient is shorter.
	var scratch [20]byte // every int64 including its optional sign fits
	digits := strconv.AppendInt(scratch[:0], n.Int64(), 10)
	if digits[0] == '-' {
		digits = digits[1:]
	}
	weight := int32(floorDiv(int64(int32(len(digits))-scale-1), 4))
	shift := scale + weight*4
	width := int32(len(digits)) - max(shift, 0)
	var leading int64
	for _, digit := range digits[:width] {
		leading = leading*10 + int64(digit-'0')
	}
	for ; shift < 0; shift++ {
		leading *= 10
	}
	return weight, leading
}

// divideDecimal follows PostgreSQL's select_div_scale: at least 16 significant
// decimal digits, without reducing either operand's fractional precision.
func divideDecimal(a *big.Int, as int32, b *big.Int, bs int32) (Value, error) {
	if b.Sign() == 0 {
		return Value{}, stateErr(stateDivisionByZero, "division by zero")
	}
	w1, d1 := decimalDivisionLeading(a, as)
	w2, d2 := decimalDivisionLeading(b, bs)
	weight := w1 - w2
	if d1 <= d2 {
		weight--
	}
	scale := min(max(16-weight*4, as, bs, 0), int32(maxNumericScale))
	// Scale one operand into local storage. QuoRem truncates toward zero,
	// so one signed unit adjusts a half tie away from zero.
	numerator, denominator := a, b
	var scaled, remainder big.Int
	if shift := bs - as + scale; shift > 0 {
		numerator = scaled.Mul(a, pow10(shift))
	} else if shift < 0 {
		denominator = scaled.Mul(b, pow10(-shift))
	}
	q := new(big.Int)
	q.QuoRem(numerator, denominator, &remainder)
	if remainder.Lsh(&remainder, 1).CmpAbs(denominator) >= 0 {
		q.Add(q, big.NewInt(int64(a.Sign()*b.Sign())))
	}
	digits := decimalDigits(q)
	if int64(digits)-int64(scale) > maxNumericIntDigits {
		return Value{}, stateErr(stateNumericRange, "numeric value out of range")
	}
	return decimalValue(q, max(digits, scale, 1), scale), nil
}
