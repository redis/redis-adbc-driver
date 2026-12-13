// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"math/big"
	"reflect"
	"testing"
)

func TestTypedSetRowKeyMatchesCanonicalEncoding(t *testing.T) {
	fixed := typeString
	fixed.Fixed = true
	mixed := []Value{
		intValue(typeInt64, math.MinInt64),
		intValue(typeInt64, math.MaxInt64),
		boolValue(true),
		nullValue(decimalType(8, 2)),
		stringValue("姓:1\x00"),
		stringValue(""),
		binaryValue("\xff\x00"),
		{T: fixed, S: " padded "},
		intValue(typeDate, -719163),
		intValue(typeDate, 11000),
		floatValue(typeFloat64, math.NaN()),
		floatValue(typeFloat64, math.Copysign(0, -1)),
		floatValue(typeFloat64, 12.25),
		decimalValue(new(big.Int).Lsh(big.NewInt(1), 100), 38, 2),
	}
	check := func(row []Value) {
		t.Helper()
		if got, want := typedSetRowKey(row), rowKey(row); got != want {
			t.Fatalf("typed key = %q, want %q for %v", got, want, row)
		}
	}
	check(nil)
	check(mixed)
	for _, coefficient := range []int64{
		math.MinInt64, math.MaxInt64, -1001, -1000, -101, -10, -1, 0, 1, 10, 101, 1000, 1001,
	} {
		for scale := int32(-2); scale <= 20; scale++ {
			decimal := decimalValue(big.NewInt(coefficient), 38, scale)
			check([]Value{decimal})
			check([]Value{mixed[4], decimal, mixed[9]})
		}
	}
}

func TestTypedSetKeysPreserveSQLSetResults(t *testing.T) {
	const numericLists = `WITH left_rows(v) AS (VALUES (1.00),(1.0),(NULL),(NULL),(2)),
		right_rows(v) AS (VALUES (1),(NULL),(2),(2)) `
	queries := []struct{ name, sql string }{
		{"union", `SELECT 1.00 AS v UNION SELECT 1 UNION SELECT NULL ORDER BY v`},
		{"intersect all", numericLists + `SELECT v FROM left_rows INTERSECT ALL SELECT v FROM right_rows ORDER BY v`},
		{"except all", numericLists + `SELECT v FROM left_rows EXCEPT ALL SELECT v FROM right_rows ORDER BY v`},
		{"distinct", `SELECT DISTINCT x,d FROM (VALUES ('楊',DATE '2000-01-01'),
			('楊',DATE '2000-01-01'),('楊',NULL),(NULL,DATE '2000-01-01')) v(x,d) ORDER BY 1,2`},
		{"distinct on", `SELECT DISTINCT ON (x) x,d FROM (VALUES ('a',DATE '2000-01-02'),
			('a',DATE '2000-01-01'),('b',DATE '2000-01-02')) v(x,d) ORDER BY x,d`},
	}
	for _, query := range queries {
		t.Run(query.name, func(t *testing.T) {
			run := func(enabled string) [][]Value {
				t.Helper()
				t.Setenv("REDIS_TYPED_SET_KEYS", enabled)
				executor, plan := deferredTestPlan(t, query.sql)
				rows, err := executor.runSelect(context.Background(), plan, nil)
				if err != nil {
					t.Fatal(err)
				}
				return rows
			}
			want := run("0")
			if got := run("1"); !reflect.DeepEqual(got, want) {
				t.Fatalf("typed results %v differ from canonical results %v", got, want)
			}
		})
	}
}
