// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"math/big"
	"math/bits"
)

// These destinations belong to a single worker and DAG node. Its result is
// borrowed only until nextRow; SUM/AVG copy digits before that boundary.
// Unsupported arithmetic continues through binaryOp, including division and
// its scale selection/rounding. Neither operands nor powers are destinations.
type partialDecimalScratch struct {
	result, integerL, integerR, scaledL, scaledR big.Int
	powerL, powerR                               big.Int
	shiftL, shiftR                               int32
}

const partialDecimalRetainedBytes = 1 << 20
const partialDecimalPowerLimit = 4096

func (s *partialDecimalScratch) retainedBytes() int {
	n := 0
	for _, v := range []*big.Int{&s.result, &s.integerL, &s.integerR, &s.scaledL, &s.scaledR, &s.powerL, &s.powerR} {
		n += cap(v.Bits()) * (bits.UintSize / 8)
	}
	return n
}

func scratchDecimalOperand(v Value, integer *big.Int) (*big.Int, int32) {
	if v.T.Kind == KindDecimal {
		return v.D, v.T.Scale
	}
	return integer.SetInt64(v.I), 0
}

func scratchDecimalScale(v *big.Int, shift int32, dst, power *big.Int, cached *int32) *big.Int {
	if shift == 0 {
		return v
	}
	if *cached != shift || power.Sign() == 0 {
		power.Exp(bigTen, big.NewInt(int64(shift)), nil)
		*cached = shift
	}
	return dst.Mul(v, power)
}

func (s *partialDecimalScratch) eval(op string, l, r Value) (Value, error) {
	// Gate before arithmeticType so all other operator/error behavior is shared.
	if (op != "+" && op != "-" && op != "*") || (l.T.Kind != KindDecimal && r.T.Kind != KindDecimal) ||
		!(l.T.Kind == KindDecimal || l.T.Kind.isInteger()) || !(r.T.Kind == KindDecimal || r.T.Kind.isInteger()) {
		return binaryOp(op, l, r, tzZone{})
	}
	rt, err := arithmeticType(op, l.T, r.T)
	if err != nil {
		return Value{}, err
	}
	if l.Null || r.Null {
		return nullValue(rt), nil
	}
	a, as := scratchDecimalOperand(l, &s.integerL)
	b, bs := scratchDecimalOperand(r, &s.integerR)
	if op == "*" {
		return decimalValue(s.result.Mul(a, b), rt.Precision, as+bs), nil
	}
	scale := max(as, bs)
	// Bound cached constants. Unusual/extreme scales keep the exact generic path.
	if int64(scale)-int64(as) > partialDecimalPowerLimit || int64(scale)-int64(bs) > partialDecimalPowerLimit {
		return binaryOp(op, l, r, tzZone{})
	}
	a = scratchDecimalScale(a, scale-as, &s.scaledL, &s.powerL, &s.shiftL)
	b = scratchDecimalScale(b, scale-bs, &s.scaledR, &s.powerR, &s.shiftR)
	if op == "+" {
		s.result.Add(a, b)
	} else {
		s.result.Sub(a, b)
	}
	return decimalValue(&s.result, rt.Precision, scale), nil
}
