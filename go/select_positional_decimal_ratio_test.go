// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/big"
	"reflect"
	"testing"
)

// Keep the held-row fixture local to this suite so ratio tests do not depend
// on optional positional ordering experiments.
func positionalRatioTestFixture(t *testing.T, input [][]Value, limit int64) (*selectPlan, selectScan) {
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

func positionalRatioTestInputs() [][]Value {
	input := make([][]Value, 144)
	for i := range input {
		input[i] = []Value{intValue(typeInt64, int64(i)), decimalValue(big.NewInt(100), 38, 2),
			decimalValue(big.NewInt(0), 38, 2), intValue(typeInt64, 1), boolValue(true)}
	}
	return input
}

func positionalRatioTestDecimal(coefficient string, scale int32) Value {
	n, _ := new(big.Int).SetString(coefficient, 10)
	return decimalValue(n, 38, scale)
}

func TestPositionalDecimalRatioMatchesDivision(t *testing.T) {
	threshold := positionalRatioTestDecimal("1", 1)
	for _, tc := range []struct {
		name, sales, average     string
		salesScale, averageScale int32
		proof                    bool
	}{
		{"exact threshold", "110", "100", 2, 2, true},
		{"negative difference", "89", "1000", 2, 3, true},
		{"signed negative sales", "-5", "1", 2, 1, true},
		{"coarse just below", "1149", "1000", 1, 1, false},
		{"coarse midpoint", "1150", "1000", 1, 1, true},
		{"coarse just above", "1151", "1000", 1, 1, true},
		{"scale 16 just below midpoint", "33000000000000001", "30000000000000000", 16, 16, false},
		{"scale 16 midpoint", "22000000000000001", "20000000000000000", 16, 16, true},
		{"scale 16 above midpoint", "11000000000000001", "1", 16, 0, true},
		{"scale 18 with wider coefficients", "489000000000000000001", "449", 18, 0, true},
		{"scale zero fallback", "2", "1", 0, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sales := positionalRatioTestDecimal(tc.sales, tc.salesScale)
			average := positionalRatioTestDecimal(tc.average, tc.averageScale)
			scale := max(tc.salesScale, tc.averageScale)
			diff := new(big.Int).Sub(rescaleDecimal(sales.D, tc.salesScale, scale),
				rescaleDecimal(average.D, tc.averageScale, scale))
			ratio, err := divideDecimal(diff.Abs(diff), scale, average.D, tc.averageScale)
			if err != nil {
				t.Fatal(err)
			}
			cmp, _ := compareValues(ratio, threshold)
			var proof positionalDecimalRatio
			pass, used := proof.prove(sales, average)
			if tc.proof != used || used && pass != (cmp > 0) {
				t.Fatalf("proof %t/%t, expected route %t and exact result %s", pass, used, tc.proof, ratio.Text())
			}
			if sales.D.String() != tc.sales || average.D.String() != tc.average {
				t.Fatal("changed a source coefficient")
			}
		})
	}
	d := positionalRatioTestDecimal("1", 2)
	alias := d
	alias.T.Alias = "another_numeric_type"
	for _, invalid := range []Value{nullValue(d.T), decimalValue(nil, 38, 2),
		decimalValue(new(big.Int).Lsh(big.NewInt(1), positionalRatioMaxBits), 38, 2),
		positionalRatioTestDecimal("1", positionalRatioMaxScale+1), alias} {
		var proof positionalDecimalRatio
		if _, used := proof.prove(invalid, d); used {
			t.Fatalf("proved unsupported coefficient %+v", invalid.T)
		}
	}
}

const positionalRatioSQL = `SELECT id FROM held WHERE keep AND average>0
	AND CASE WHEN average>0 THEN ABS(amount-average)/average ELSE NULL END > 0.1`

func positionalRatioTestPlan(t *testing.T, sql string) *SelectStmt {
	t.Helper()
	parsed, err := ParseScript(sql)
	if err != nil {
		t.Fatal(err)
	}
	return parsed[0].Stmt.(*SelectStmt)
}

func TestPositionalDecimalRatioHeldEvaluation(t *testing.T) {
	input := positionalRatioTestInputs()
	average := positionalRatioTestDecimal("1000", 1)
	for _, row := range input {
		row[1], row[2], row[4] = positionalRatioTestDecimal("100", 2), average, boolValue(false)
	}
	for i := range 5 {
		input[i][4] = boolValue(true)
	}
	input[0][1] = positionalRatioTestDecimal("1500", 1) // proof accept
	input[1][1] = positionalRatioTestDecimal("1000", 1) // proof reject
	input[2][1] = positionalRatioTestDecimal("1149", 1) // fallback accepts
	input[3][1] = nullValue(average.T)                  // fallback preserves NULL
	input[4][2] = positionalRatioTestDecimal("0", 1)    // guard prevents division
	input[5][4] = nullValue(typeBool)
	input[5][1] = positionalRatioTestDecimal("1500", 1) // UNKNOWN prefix
	plan, sc := positionalRatioTestFixture(t, input, 10)
	plan.sel.Where = positionalRatioTestPlan(t, positionalRatioSQL).Where
	sc.req.where.residual = plan.sel.Where
	t.Setenv("REDIS_POSITIONAL_SELECT", "1")
	var ordinary [][]Value
	for _, mode := range []string{"0", "1"} {
		t.Setenv(positionalDecimalRatioOption, mode)
		metrics := &arrowHashScanMetrics{}
		ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics)
		var e executor
		rows, used, err := e.selectPositional(ctx, plan, sc, nil)
		if err != nil || !used || len(rows) != 2 || rows[0][0].I != 2 || rows[1][0].I != 0 {
			t.Fatalf("mode %s: rows=%v used=%t err=%v", mode, rows, used, err)
		}
		if mode == "0" {
			ordinary = rows
			if metrics.positionalDecimalRatioPlans.Load() != 0 {
				t.Fatal("disabled proof fired")
			}
			continue
		}
		// The rounding boundary, NULL sales and UNKNOWN left conjunct all
		// evaluate the original comparison. A zero AVG short-circuits it.
		if !reflect.DeepEqual(rows, ordinary) || metrics.positionalDecimalRatioPlans.Load() != 1 ||
			metrics.positionalDecimalRatioAccepted.Load() != 1 || metrics.positionalDecimalRatioRejected.Load() != 1 ||
			metrics.positionalDecimalRatioFallbacks.Load() != 3 {
			t.Fatalf("wrong differential result or counters: %v, %s", rows, metrics.json())
		}
	}
}

func TestPositionalDecimalRatioRefusesDifferentExpressions(t *testing.T) {
	plan, sc := positionalRatioTestFixture(t, nil, 10)
	t.Setenv(positionalDecimalRatioOption, "1")
	for _, sql := range []string{
		`SELECT id FROM held WHERE keep AND CASE WHEN amount>0 THEN ABS(amount-average)/average ELSE NULL END > 0.1`,
		`SELECT id FROM held WHERE keep AND CASE WHEN average>0 THEN ABS(amount-average)/amount ELSE NULL END > 0.1`,
		`SELECT id FROM held WHERE keep AND CASE WHEN average>0 THEN ABS(amount-average)/average ELSE 0.0 END > 0.1`,
		`SELECT id FROM held WHERE keep AND CASE WHEN average>0 THEN ABS(amount-average)/average ELSE NULL END > 0.10`,
		`SELECT id FROM held WHERE keep AND CASE WHEN average>0 THEN ABS(amount-CAST(average AS DECIMAL))/average ELSE NULL END > 0.1`,
	} {
		stmt := positionalRatioTestPlan(t, sql)
		plan.sel.Where = stmt.Where
		if bindPositionalDecimalRatio(plan, sc.req.meta, stmt.Where) != nil {
			t.Fatalf("admitted a different ratio expression: %s", sql)
		}
	}
	plan.sel.Where = positionalRatioTestPlan(t, positionalRatioSQL).Where
	for i, col := range sc.req.meta.Columns {
		if col.Name == "average" {
			sc.req.meta.Columns[i].Type.Alias = "other_numeric_type"
		}
	}
	if bindPositionalDecimalRatio(plan, sc.req.meta, plan.sel.Where) != nil {
		t.Fatal("admitted a column with different SQL type identity")
	}
}

func TestPositionalStandaloneDecimalRatioHeldEvaluation(t *testing.T) {
	input := positionalRatioTestInputs()
	average := positionalRatioTestDecimal("1000", 1)
	for _, row := range input {
		row[1], row[2] = average, average
	}
	input[0][1] = positionalRatioTestDecimal("1500", 1)
	input[2][1] = positionalRatioTestDecimal("1149", 1) // within the rounding fallback band
	input[3][1] = nullValue(average.T)
	input[4][2] = positionalRatioTestDecimal("0", 1)
	input[5][2] = positionalRatioTestDecimal("-1000", 1)
	input[6][2] = nullValue(average.T)

	plan, sc := positionalRatioTestFixture(t, input, 10)
	const standalone = `SELECT id FROM held WHERE CASE WHEN average>0
		THEN ABS(amount-average)/average ELSE NULL END > 0.1`
	plan.sel.Where = positionalRatioTestPlan(t, standalone).Where
	sc.req.where.residual = plan.sel.Where
	t.Setenv("REDIS_POSITIONAL_SELECT", "1")
	t.Setenv(positionalDecimalRatioOption, "1")
	var ordinary [][]Value
	for _, mode := range []string{"0", "1"} {
		t.Setenv(positionalStandaloneDecimalRatioOption, mode)
		metrics := &arrowHashScanMetrics{}
		ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics)
		var e executor
		rows, used, err := e.selectPositional(ctx, plan, sc, nil)
		if err != nil || !used || len(rows) != 2 || rows[0][0].I != 2 || rows[1][0].I != 0 {
			t.Fatalf("mode %s: rows=%v used=%t err=%v", mode, rows, used, err)
		}
		if mode == "0" {
			ordinary = rows
			if metrics.positionalDecimalRatioPlans.Load() != 0 {
				t.Fatal("conjunctive gate admitted a standalone comparison")
			}
			continue
		}
		if !reflect.DeepEqual(rows, ordinary) || metrics.positionalDecimalRatioPlans.Load() != 1 ||
			metrics.positionalDecimalRatioAccepted.Load() != 1 || metrics.positionalDecimalRatioRejected.Load() != int64(len(input)-6) ||
			metrics.positionalDecimalRatioFallbacks.Load() != 5 {
			t.Fatalf("wrong differential result or counters: %v, %s", rows, metrics.json())
		}
	}
	t.Setenv(positionalDecimalRatioOption, "0")
	conjunctive := positionalRatioTestPlan(t, positionalRatioSQL).Where
	if bindPositionalDecimalRatio(plan, sc.req.meta, conjunctive) != nil {
		t.Fatal("standalone gate admitted a conjunctive comparison")
	}
}
