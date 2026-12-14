// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"math/big"
	"testing"
)

func TestDecimalDistinctCoefficientSpill(t *testing.T) {
	typ := decimalType(7, 2)
	distinct := decimalDistinct{typ: typ, coefficients: make(map[int64]struct{})}
	distinct.add(nullValue(typ))
	for i := range decimalDistinctCoefficientLimit {
		distinct.add(decimalValue(big.NewInt(int64(-i)), 7, 2))
	}
	distinct.add(decimalValue(big.NewInt(-100), 7, 2))
	if len(distinct.coefficients) != decimalDistinctCoefficientLimit || distinct.keys != nil {
		t.Fatal("NULL or duplicate altered compact state")
	}
	distinct.add(decimalValue(big.NewInt(1), 7, 2))
	distinct.add(decimalValue(big.NewInt(-10), 7, 1))
	distinct.add(nullValue(typ))
	if distinct.coefficients != nil || len(distinct.keys) != decimalDistinctCoefficientLimit+1 {
		t.Fatal("spill lost numerical equality, NULL handling or an earlier coefficient")
	}
}

func TestBindDecimalDistinctAggregate(t *testing.T) {
	meta := &tableMeta{Columns: []columnMeta{{Name: "metric", Type: decimalType(7, 2)}, {Name: "other", Type: decimalType(7, 2)}}}
	metric := []Expr{&ColumnRef{Name: "metric"}}
	ordered := []*Func{{Name: "COUNT", Distinct: true, Args: metric}, {Name: "AVG", Args: metric}, {Name: "COUNT", Args: metric}}
	col, positions, ok := bindDecimalDistinctAggregate(meta, ordered)
	if !ok || col.Name != "metric" || positions != [3]int{1, 2, 0} {
		t.Fatalf("could not bind direct exact aggregate: %v %v %v", col, positions, ok)
	}
	ordered[2].Args = []Expr{&ColumnRef{Name: "other"}}
	if _, _, ok := bindDecimalDistinctAggregate(meta, ordered); ok {
		t.Fatal("accepted an unrelated measure")
	}
}
