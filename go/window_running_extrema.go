// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "context"

// A prefix ROWS frame never evicts past input. With a consistent exact
// comparison domain the deque and the materialized frame bounds can be
// replaced by the one best value seen in each partition.
func (ws *windowSet) runningWindowExtremum(ctx context.Context, name string, typ ColType, arg, vals []Value) (bool, error) {
	kind := typ.Kind
	if !kind.isInteger() && kind != KindDate && kind != KindDecimal {
		return false, nil
	}
	for i, v := range arg {
		if i&1023 == 0 {
			if err := cancelled(ctx); err != nil {
				return false, err
			}
		}
		if !v.Null && (v.T.Alias == "uuid" ||
			(v.T.Kind != kind && !(kind.isInteger() && v.T.Kind.isInteger()))) {
			return false, nil
		}
	}

	minimum := name == "MIN"
	for p := 0; p+1 < len(ws.parts); p++ {
		best := nullValue(typ)
		for _, row := range ws.perm[ws.parts[p]:ws.parts[p+1]] {
			if err := cancelled(ctx); err != nil {
				return false, err
			}
			if v := arg[row]; !v.Null {
				// The frame deque keeps the latest value when extrema tie.
				if best.Null {
					best = v
				} else if c, _ := compareValues(best, v); (minimum && c >= 0) || (!minimum && c <= 0) {
					best = v
				}
			}
			vals[row] = best
		}
	}
	return true, nil
}
