// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"math/big"
	"testing"
)

var rollupPreparedValueSink Value

// This isolates argument evaluation, not the SQL reducer or transport. The live
// controls measure complete SQL fetches independently of this microbenchmark.
func BenchmarkRollupPreparedInput(b *testing.B) {
	for _, nulls := range []bool{false, true} {
		name := "nonnull"
		if nulls {
			name = "mixed_nulls"
		}
		types := map[string]ColType{"price": decimalType(18, 2), "units": typeInt64}
		expr := rollupProduct(true, false)
		prepared := compileRollupInput(expr, types)
		rows := make([]map[string]Value, 256)
		for i := range rows {
			price := decimalValue(big.NewInt(int64(i-128)), 18, 2)
			if nulls && i%5 == 0 {
				price = nullValue(types["price"])
			}
			rows[i] = map[string]Value{"price": price, "units": intValue(typeInt64, int64(i%7-3))}
		}
		for _, enabled := range []bool{false, true} {
			mode := "scalar"
			if enabled {
				mode = "prepared"
			}
			b.Run(name+"/"+mode, func(b *testing.B) {
				env := &evalEnv{exec: &executor{cache: newExecCache()}, types: types, row: rows[0]}
				if _, err := env.eval(expr); err != nil {
					b.Fatal(err)
				}
				b.ReportAllocs()
				b.ResetTimer()
				for i := range b.N {
					env.row = rows[i%len(rows)]
					var value Value
					var err error
					if enabled {
						value, err = prepared.value(env)
					} else {
						value, err = env.eval(expr)
					}
					if err != nil {
						b.Fatal(err)
					}
					rollupPreparedValueSink = value
				}
			})
		}
	}
}
