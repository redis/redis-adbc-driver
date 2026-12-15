// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/big"
	"reflect"
	"strings"
	"testing"
)

func positionalDecimalOrderFixture(t *testing.T, input [][]Value, limit int64) (*selectPlan, selectScan) {
	t.Helper()
	decimal := decimalType(38, 2)
	meta, err := heldMemTable("held", []resultColumn{
		{Name: "id", Type: typeInt64},
		{Name: "amount", Type: decimal},
		{Name: "average", Type: decimal},
		{Name: "tiebreaker", Type: typeInt64},
		{Name: "keep", Type: typeBool},
	}, input, nil)
	if err != nil {
		t.Fatal(err)
	}
	plan := &selectPlan{
		meta: meta,
		sel:  &SelectStmt{Limit: &limit},
		items: []planItem{
			{expr: &ColumnRef{Name: "id"}, typ: typeInt64},
		},
		order: []planOrder{
			{expr: &Binary{Op: "-", L: &ColumnRef{Name: "amount"}, R: &ColumnRef{Name: "average"}}},
			{expr: &ColumnRef{Name: "tiebreaker"}},
		},
	}
	return plan, selectScan{req: scanRequest{meta: meta, where: wherePlan{residual: &ColumnRef{Name: "keep"}}}}
}

func positionalDecimalOrderInputs() [][]Value {
	input := make([][]Value, 144)
	for i := range input {
		input[i] = []Value{intValue(typeInt64, int64(i)), decimalValue(big.NewInt(100), 38, 2),
			decimalValue(big.NewInt(0), 38, 2), intValue(typeInt64, 1), boolValue(true)}
	}
	return input
}

func TestPositionalDecimalTopKExactOrder(t *testing.T) {
	input := positionalDecimalOrderInputs()
	// Differences between these keys are smaller than float64 can preserve.
	coefficient := new(big.Int).Exp(big.NewInt(10), big.NewInt(31), nil)
	base := new(big.Int).Set(coefficient)
	near := new(big.Int).Add(coefficient, big.NewInt(1))
	later := new(big.Int).Add(coefficient, big.NewInt(4))
	input[0][1] = decimalValue(later, 38, 32)
	input[1][1] = nullValue(decimalType(38, 2))
	input[2][1] = decimalValue(near, 38, 32)
	input[3][1] = decimalValue(new(big.Int).Mul(near, big.NewInt(10)), 38, 33)
	input[4][1] = decimalValue(base, 38, 32)
	input[5][2] = nullValue(decimalType(38, 2))
	input[6][1], input[6][4] = decimalValue(big.NewInt(-1), 38, 2), boolValue(false)
	plan, sc := positionalDecimalOrderFixture(t, input, 4)
	t.Setenv("REDIS_POSITIONAL_SELECT", "1")
	for _, tc := range []struct {
		nullsFirst bool
		want       []int64
	}{
		{false, []int64{4, 2, 3, 0}},
		{true, []int64{1, 5, 4, 2}},
	} {
		plan.order[0].nullsFirst = tc.nullsFirst
		var exec executor
		for _, flag := range []string{"0", "1", ""} {
			t.Setenv(positionalDecimalTopKOption, flag)
			m := &arrowHashScanMetrics{}
			ctx := context.WithValue(t.Context(), fastestArrowOptimizationsKey{}, true)
			ctx = context.WithValue(ctx, arrowHashScanMetricsKey{}, m)
			out, used, err := exec.selectPositional(ctx, plan, sc, nil)
			if !used || err != nil {
				t.Fatalf("mode %s: used=%t err=%v", flag, used, err)
			}
			got := make([]int64, len(out))
			for i, row := range out {
				got[i] = row[0].I
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("mode %s NULLS FIRST=%t: got %v want %v", flag, tc.nullsFirst, got, tc.want)
			}
			if m.positionalSelectRows.Load() != 143 ||
				flag != "0" && (m.positionalDecimalTopKPlans.Load() != 1 ||
					m.positionalDecimalTopKInputRows.Load() != 143 || m.positionalDecimalTopKRetainedRows.Load() != 4) ||
				flag == "0" && m.positionalDecimalTopKPlans.Load() != 0 {
				t.Fatalf("mode %s: unexpected positional route: %s", flag, m.json())
			}
		}
	}
}

func TestPositionalDecimalTopKPreservesLateOrderError(t *testing.T) {
	input := positionalDecimalOrderInputs()
	input[len(input)-1][1] = decimalValue(big.NewInt(1), 38, maxNumericScale+1)
	plan, sc := positionalDecimalOrderFixture(t, input, 4)
	t.Setenv("REDIS_POSITIONAL_SELECT", "1")
	var exec executor
	for _, flag := range []string{"0", "1", ""} {
		t.Setenv(positionalDecimalTopKOption, flag)
		out, used, err := exec.selectPositional(t.Context(), plan, sc, nil)
		if !used || len(out) != 0 || err == nil || !strings.Contains(err.Error(), "numeric result scale") {
			t.Fatalf("mode %s: late ORDER error was not preserved: rows=%v used=%t err=%v", flag, out, used, err)
		}
		filtered := sc
		filtered.req.where.residual = parseTestExpr(t, "id < 143 OR 1 / 0 = 1")
		out, used, err = exec.selectPositional(t.Context(), plan, filtered, nil)
		if !used || len(out) != 0 || err == nil || !strings.Contains(err.Error(), "division by zero") {
			t.Fatalf("mode %s: WHERE did not finish before ORDER: rows=%v used=%t err=%v", flag, out, used, err)
		}
	}
}

func TestPositionalDecimalTopKShape(t *testing.T) {
	plan, sc := positionalDecimalOrderFixture(t, positionalDecimalOrderInputs(), 4)
	if !positionalDecimalTopK(plan, sc, 144, 4) {
		t.Fatal("eligible held decimal ordering refused")
	}
	offset := int64(1)
	plan.sel.Offset = &offset
	if positionalDecimalTopK(plan, sc, 144, 5) {
		t.Fatal("nonzero OFFSET admitted")
	}
	plan.sel.Offset = nil
	if positionalDecimalTopK(plan, sc, 144, 513) || positionalDecimalTopK(plan, sc, 4, 4) {
		t.Fatal("unprofitable or unbounded heap admitted")
	}
	plan.items[0].typ = typeString
	if positionalDecimalTopK(plan, sc, 144, 4) {
		t.Fatal("coerced projection admitted")
	}
	plan.items[0].typ = typeInt64
	plan.order[0].expr.(*Binary).R = &ColumnRef{Name: "id", Outer: 1}
	if positionalDecimalTopK(plan, sc, 144, 4) {
		t.Fatal("outer column admitted")
	}
}
