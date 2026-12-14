// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"math"
	"math/big"
	"math/rand"
	"testing"
)

// A decorrelated EXISTS with residual conjuncts keeps only the rows of each
// group that can decide an outer row's check (keepResidualRow). Whatever
// rows arrive, in any order, the kept rows must answer every outer value as
// all the rows do, and stay within their bounds: two for one `<>`, one for
// one ordering comparison. The whole build of TPC-H Q21 kept all 6M
// lineitem rows before.
func TestSemiResidualKeptRowsDecideLikeAllRows(t *testing.T) {
	dec := func(unscaled int64, scale int32) Value { return decimalValue(big.NewInt(unscaled), 10, scale) }
	domains := []struct {
		name string
		typ  ColType
		vals []Value // inner and outer values, NULL included
	}{
		{"bigint", typeInt64, []Value{intValue(typeInt64, -2), intValue(typeInt64, 0), intValue(typeInt64, 3), intValue(typeInt64, 7), nullValue(typeInt64)}},
		// 1.0 and 1.00 compare equal but are different values.
		{"decimal", ColType{Kind: KindDecimal, Precision: 10, Scale: 2}, []Value{dec(10, 1), dec(100, 2), dec(-5, 1), dec(250, 2), nullValue(ColType{Kind: KindDecimal, Precision: 10, Scale: 2})}},
		// NaN sorts above every number and equals itself; -0 equals 0.
		{"double", typeFloat64, []Value{floatValue(typeFloat64, math.NaN()), floatValue(typeFloat64, math.Copysign(0, -1)), floatValue(typeFloat64, 0), floatValue(typeFloat64, 1.5), floatValue(typeFloat64, math.Inf(-1)), nullValue(typeFloat64)}},
		{"text", typeString, []Value{stringValue(""), stringValue("a"), stringValue("ab"), stringValue("b"), nullValue(typeString)}},
	}
	type residual struct {
		ops       []string
		innerLeft []bool
		bound     int // the most rows a group keeps, 0 for no bound
	}
	shapes := []residual{
		{[]string{"<>"}, []bool{true}, 2}, {[]string{"<>"}, []bool{false}, 2},
		{[]string{"<"}, []bool{true}, 1}, {[]string{"<="}, []bool{false}, 1},
		{[]string{">"}, []bool{true}, 1}, {[]string{">="}, []bool{false}, 1},
		{[]string{">"}, []bool{false}, 1}, {[]string{"<="}, []bool{true}, 1},
		{[]string{"<>", "<"}, []bool{true, false}, 0}, {[]string{">=", ">="}, []bool{true, true}, 0},
	}
	rng := rand.New(rand.NewSource(7))
	for _, d := range domains {
		for _, sh := range shapes {
			sj := &semiJoin{}
			for i, op := range sh.ops {
				// Row layout: the key, then one inner column per residual.
				sj.resid = append(sj.resid, semiResidual{op: op, col: 1 + i, typ: d.typ, innerLeft: sh.innerLeft[i]})
			}
			name := fmt.Sprintf("%s %v %v", d.name, sh.ops, sh.innerLeft)
			pick := func() Value { return d.vals[rng.Intn(len(d.vals))] }
			for trial := 0; trial < 200; trial++ {
				g := &inSet{}
				var all [][]Value
				for n := rng.Intn(7); n > 0; n-- {
					row := []Value{intValue(typeInt64, 1)}
					for range sh.ops {
						row = append(row, pick())
					}
					if !sj.keepResidualRow(g, row) {
						t.Fatalf("%s: keepResidualRow refused %v", name, row)
					}
					all = append(all, row[1:])
				}
				if sh.bound > 0 && len(g.rows) > sh.bound {
					t.Fatalf("%s: kept %d rows %v, want at most %d", name, len(g.rows), g.rows, sh.bound)
				}
				if len(g.rows) > len(all) {
					t.Fatalf("%s: kept %d rows of %d", name, len(g.rows), len(all))
				}
				// Every combination of outer values.
				var outers [][]Value
				var gen func(prefix []Value)
				gen = func(prefix []Value) {
					if len(prefix) == len(sh.ops) {
						outers = append(outers, append([]Value(nil), prefix...))
						return
					}
					for _, v := range d.vals {
						gen(append(prefix, v))
					}
				}
				gen(nil)
				exists := func(rows [][]Value, outer []Value) bool {
					found := false
					for _, r := range rows {
						hold, ok := sj.residualsHold(r, outer, utcZone)
						if !ok {
							t.Fatalf("%s: comparison failed for %v and %v", name, r, outer)
						}
						found = found || hold
					}
					return found
				}
				for _, outer := range outers {
					if want, got := exists(all, outer), exists(g.rows, outer); got != want {
						t.Fatalf("%s: rows %v kept as %v, outer %v: got %v, want %v", name, all, g.rows, outer, got, want)
					}
				}
			}
		}
	}
}
