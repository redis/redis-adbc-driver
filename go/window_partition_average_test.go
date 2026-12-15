// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/big"
	"testing"
)

func TestWindowPartitionDecimalAverageMatchesFrames(t *testing.T) {
	inputType := decimalType(38, 17)
	resultType := decimalType(57, 16)
	part := &ColumnRef{Name: "partition"}
	amount := &ColumnRef{Name: "amount"}
	ordinal := &ColumnRef{Name: "ordinal"}
	wide := new(big.Int).Exp(big.NewInt(10), big.NewInt(36), nil)
	spec := &WindowSpec{PartitionBy: []Expr{part}}
	fn := &WindowFunc{Over: spec, Func: &Func{Name: "AVG", Args: []Expr{amount}}}
	group := &windowGroup{spec: spec, calls: []windowCall{{fn: fn, typ: resultType}}}
	partition := []Value{
		stringValue("negative"), stringValue("wide"), nullValue(typeString), stringValue("negative"),
		stringValue("wide"), nullValue(typeString), stringValue("negative"), stringValue("wide"),
	}
	input := []Value{
		decimalValue(big.NewInt(-1), 38, 17), decimalValue(wide, 38, 2), nullValue(inputType),
		decimalValue(big.NewInt(0), 38, 17), decimalValue(new(big.Int).Neg(wide), 38, 2),
		nullValue(inputType), nullValue(inputType), decimalValue(big.NewInt(314), 38, 3),
	}
	run := func(flag string, wantRows, wantResults int64) []Value {
		t.Helper()
		t.Setenv(windowPartitionDecimalAverageOption, flag)
		measures := &arrowHashScanMetrics{}
		ctx := context.WithValue(t.Context(), fastestArrowOptimizationsKey{}, true)
		ctx = context.WithValue(ctx, arrowHashScanMetricsKey{}, measures)
		var exec executor
		env := exec.newEnv(ctx, map[string]ColType{"partition": typeString, "amount": inputType, "ordinal": typeInt64}, nil)
		env.win = map[*WindowFunc][]Value{}
		row := make(map[string]Value, 3)
		setRow := func(i int) {
			row["partition"], row["amount"], row["ordinal"] = partition[i], input[i], intValue(typeInt64, int64(i))
			env.row = row
		}
		if err := computeWindowGroup(env, group, len(input), setRow); err != nil {
			t.Fatal(err)
		}
		if measures.windowPartitionDecimalAverageRows.Load() != wantRows ||
			measures.windowPartitionDecimalAverageResults.Load() != wantResults {
			t.Fatalf("mode %s: unexpected whole-partition metrics: %s", flag, measures.json())
		}
		return env.win[fn]
	}
	compare := func(a, b []Value) {
		t.Helper()
		for i, value := range a {
			want := b[i]
			if value.T != want.T || value.Null != want.Null || !value.Null && value.D.Cmp(want.D) != 0 {
				t.Fatalf("row %d: numeric value, type, scale, or NULL differs", i)
			}
		}
	}
	want, got := run("0", 0, 0), run("1", 8, 3)
	compare(got, want)
	compare(run("", 8, 3), want)
	if got[0].Null || got[0].D.String() != "-1" || got[0].T.Scale != 17 || !got[2].Null || !got[5].Null {
		t.Fatal("negative tie rounding or all-NULL partition changed")
	}

	spec.OrderBy = []OrderItem{{Expr: ordinal}}
	compare(run("1", 0, 0), run("0", 0, 0))
	spec.OrderBy = nil
	spec.Frame = &WindowFrame{Unit: FrameRows, Start: FrameBound{Kind: BoundUnboundedPreceding},
		End: FrameBound{Kind: BoundCurrentRow}}
	compare(run("1", 0, 0), run("0", 0, 0))
}

func TestWindowPartitionDecimalAverageCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	ws := windowSet{parts: []int{0, 1}, perm: []int{0}}
	typ := decimalType(38, 2)
	agg := newFrameAgg(&Func{Name: "AVG"}, false, typ, []Value{nullValue(typ)}, utcZone)
	if err := ws.partitionDecimalAverage(ctx, agg, make([]Value, 1)); err == nil ||
		ws.partitionDecimalAverageRows != 0 || ws.partitionDecimalAverageResults != 0 {
		t.Fatalf("cancellation published decimal-window result counters: %v", err)
	}
}
