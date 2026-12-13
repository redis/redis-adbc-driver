// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/big"
)

type windowFrameKeys struct {
	unit       FrameUnit
	start, end BoundKind
}

func isPrefixRowsFrame(fr *WindowFrame) bool {
	return fr != nil && fr.Unit == FrameRows && fr.Exclude == ExcludeNoOthers &&
		fr.Start.Kind == BoundUnboundedPreceding && fr.End.Kind == BoundCurrentRow
}

// These prefix frames add exactly one row at each step and never evict
// anything. Keep the generic accumulator and its exact arithmetic.
func (ws *windowSet) prefixWindowAggregate(env *evalEnv, c windowCall, args [][]Value, keep []bool, vals []Value) error {
	f := c.fn.Func
	var in []Value
	if !f.Star {
		in = args[0]
	}
	if ws.compactPrefixSum && f.Name == "SUM" {
		used, err := ws.compactWindowSum(env.ctx, c.typ, in, vals)
		if used {
			ws.compactSumRows += int64(len(vals))
		}
		if used || err != nil {
			return err
		}
	}
	agg := newFrameAgg(f, f.Star, c.typ, in, env.zone())
	for p := 0; p+1 < len(ws.parts); p++ {
		agg.reset()
		for _, row := range ws.perm[ws.parts[p]:ws.parts[p+1]] {
			if err := cancelled(env.ctx); err != nil {
				return err
			}
			if !f.Star || keep == nil || keep[row] {
				agg.add(row, 0)
			}
			v, err := agg.result()
			if err != nil {
				return err
			}
			vals[row] = v
		}
	}
	return nil
}

// Prove a single int64 unit before making any result. A wideInt holds
// the sum of any in-memory slice of int64 values. Decimal results keep
// the declared scale and carry exact coefficients, even past int64.
func (ws *windowSet) compactWindowSum(ctx context.Context, typ ColType, in, vals []Value) (bool, error) {
	if typ.Kind != KindInt64 && (typ.Kind != KindDecimal || typ.Scale < 0) {
		return false, nil
	}
	for i, v := range in {
		if i&1023 == 0 {
			if err := cancelled(ctx); err != nil {
				return false, err
			}
		}
		if v.Null {
			continue
		}
		switch {
		case v.T.Kind.isInteger() && (typ.Kind == KindInt64 || typ.Scale == 0):
		case typ.Kind == KindDecimal && v.T.Kind == KindDecimal && v.T.Scale == typ.Scale && v.D != nil && v.D.IsInt64():
		default:
			return false, nil
		}
	}
	for p := 0; p+1 < len(ws.parts); p++ {
		var sum wideInt
		out := nullValue(typ)
		for _, row := range ws.perm[ws.parts[p]:ws.parts[p+1]] {
			if err := cancelled(ctx); err != nil {
				return false, err
			}
			v := in[row]
			if !v.Null {
				term := v.I
				if v.T.Kind == KindDecimal {
					term = v.D.Int64()
				}
				sum.add(term, false)
				n, fits := sum.int64()
				if typ.Kind == KindInt64 {
					if !fits {
						return false, stateErr(stateNumericRange, "integer overflow in SUM")
					}
					out = intValue(typeInt64, n)
				} else {
					var coefficient *big.Int
					if fits {
						coefficient = big.NewInt(n)
					} else {
						coefficient = new(big.Int).Lsh(big.NewInt(sum.hi), 64)
						coefficient.Add(coefficient, new(big.Int).SetUint64(sum.lo))
					}
					out = decimalValue(coefficient, typ.Precision, typ.Scale)
				}
			}
			vals[row] = out
		}
	}
	return true, nil
}
