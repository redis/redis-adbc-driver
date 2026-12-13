// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"math/big"
	"testing"

	"github.com/apache/arrow-go/v18/arrow/decimal128"
)

func TestCompactFixedCoefficientWidensExactly(t *testing.T) {
	for _, tc := range []struct {
		name  string
		n     decimal128.Num
		delta int64
		want  string
	}{
		{"positive", decimal128.New(math.MaxInt64, math.MaxUint64), 1, "170141183460469231731687303715884105728"},
		{"negative", decimal128.New(math.MinInt64, 0), -1, "-170141183460469231731687303715884105729"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var running compactFixedCoefficient
			typ := ColType{Kind: KindDecimal, Precision: 38, Scale: 2}
			running.add(tc.n)
			running.add(decimal128.FromI64(tc.delta))
			held := running.value(typ)
			if running.wide == nil || held.D.String() != tc.want {
				t.Fatalf("widened signed coefficient %v, want %s", held.D, tc.want)
			}
			running.add(decimal128.FromI64(-tc.delta))
			if running.wide.Cmp(tc.n.BigInt()) != 0 || held.D.String() != tc.want {
				t.Fatal("the next addition changed an already returned prefix")
			}
			other := compactFixedCoefficient{wide: new(big.Int).Set(held.D), present: true}
			var cumulative compactFixedCoefficient
			cumulative.merge(&other)
			cumulative.add(decimal128.FromI64(-tc.delta))
			if cumulative.wide.Cmp(tc.n.BigInt()) != 0 || other.wide.String() != tc.want {
				t.Fatal("merging a widened partial changed its source or lost precision")
			}
		})
	}
}

func TestCompactFixedWindowPreservesGroupOrdinalsAndNulls(t *testing.T) {
	layout := compactFixedWindow{
		keys: [2]columnMeta{{Type: typeInt64}, {Type: typeDate}}, partition: 0, order: 1,
		result: ColType{Kind: KindDecimal, Precision: 38, Scale: 2}, output: []int{0, 1, 2},
	}
	group := func(item, day int64, nulls uint8, value int64, present bool) compactFixedWindowGroup {
		return compactFixedWindowGroup{key: compactFixedWindowKey{values: [2]int64{item, day}, nulls: nulls},
			sum: compactFixedCoefficient{small: decimal128.FromI64(value), present: present}}
	}
	input := []compactFixedWindowGroup{
		group(1, 2, 0, 0, false), group(0, 2, 1, 800, true),
		group(1, 1, 0, 500, true), group(1, 0, 2, 700, true),
		group(0, 1, 1, 300, true), group(2, 1, 0, 0, false),
	}
	out, wide, err := layout.rows(context.Background(), input)
	if err != nil || wide != 0 || len(out) != len(input) {
		t.Fatalf("positional output %v, widened %d, err %v", out, wide, err)
	}
	for i, expected := range []string{"5.00", "11.00", "5.00", "12.00", "3.00", "NULL"} {
		v := out[i][2]
		if (expected == "NULL" && !v.Null) || (expected != "NULL" && v.Text() != expected) {
			t.Fatalf("input ordinal %d: sum %v, want %s", i, v, expected)
		}
		for col := range 2 {
			if out[i][col].Null != input[i].key.null(col) || (!out[i][col].Null && out[i][col].I != input[i].key.values[col]) {
				t.Fatalf("input ordinal %d: group key changed: %v", i, out[i][:2])
			}
		}
	}
}
