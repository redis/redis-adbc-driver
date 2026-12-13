// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "strconv"

func setKeyEncoder() func([]Value) string {
	if arrowReadOptimizationEnabled("REDIS_TYPED_SET_KEYS") {
		return typedSetRowKey
	}
	return rowKey
}

// Keep the same length-prefixed representation as rowKey, including
// equality across numeric types and CHAR padding. Use actual value types
// and fall back per cell, so branch coercion and mixed rows stay exact.
func typedSetRowKey(row []Value) string {
	var scratch [128]byte
	var number [20]byte
	out := scratch[:0]
	for _, value := range row {
		kind := value.T.Kind
		switch {
		case value.Null:
			out = append(out, 'N')
		case kind.isInteger() || kind == KindBool:
			digits := strconv.AppendInt(number[:0], value.I, 10)
			out = appendSetPartLength(out, 1+len(digits))
			out = append(out, 'n')
			out = append(out, digits...)
		case kind == KindDecimal && value.D != nil && value.D.IsInt64() && value.T.Scale >= 0 && value.T.Scale <= 18:
			out = appendSmallSetDecimal(out, number[:0], value.D.Int64(), int(value.T.Scale))
		case kind == KindString || kind == KindBinary:
			text := value.S
			if value.T.Fixed {
				text = trimPadding(text)
			}
			out = appendSetPart(out, "s", text)
		case kind == KindDate:
			out = appendSetPart(out, kind.String(), value.Text())
		default:
			part, _ := joinKey(value)
			out = appendSetPart(out, "", part)
		}
	}
	return string(out)
}

func appendSetPartLength(out []byte, length int) []byte {
	return append(strconv.AppendInt(out, int64(length), 10), ':')
}

func appendSetPart(out []byte, prefix, value string) []byte {
	out = appendSetPartLength(out, len(prefix)+len(value))
	out = append(out, prefix...)
	return append(out, value...)
}

func appendSmallSetDecimal(out, scratch []byte, coefficient int64, scale int) []byte {
	// Trailing coefficient zeros cancel fractional positions. The signed
	// conversion handles MinInt64 without negating it.
	for scale > 0 && coefficient%10 == 0 {
		coefficient /= 10
		scale--
	}
	digits := strconv.AppendInt(scratch, coefficient, 10)
	if scale == 0 {
		out = appendSetPartLength(out, 1+len(digits))
		out = append(out, 'n')
		return append(out, digits...)
	}
	sign := 0
	if coefficient < 0 {
		sign = 1
	}
	cut := len(digits) - scale
	if cut > sign {
		out = appendSetPartLength(out, 2+len(digits))
		out = append(out, 'n')
		out = append(out, digits[:cut]...)
		out = append(out, '.')
		return append(out, digits[cut:]...)
	}
	out = appendSetPartLength(out, 3+sign+scale)
	out = append(out, 'n')
	out = append(out, digits[:sign]...)
	out = append(out, '0', '.')
	out = append(out, "000000000000000000"[:sign-cut]...)
	return append(out, digits[sign:]...)
}
