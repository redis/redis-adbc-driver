// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/big"
	"os"
	"slices"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/decimal128"
)

func TestCompareNativeSumCoefficients(t *testing.T) {
	// A promoted sum stays wide even if later additions bring it back into
	// Decimal128 range. Include equal values across both representations.
	values := []*big.Int{
		new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 130)),
		big.NewInt(-1), big.NewInt(0), big.NewInt(1),
		new(big.Int).Lsh(big.NewInt(1), 130),
	}
	var sums []compactFixedCoefficient
	for _, value := range values {
		if value.IsInt64() {
			sums = append(sums, compactFixedCoefficient{small: decimal128.FromI64(value.Int64()), present: true})
		}
		sums = append(sums, compactFixedCoefficient{wide: new(big.Int).Set(value), present: true})
	}
	typ := decimalType(38, 0)
	for i := range sums {
		for j := range sums {
			left, right := sums[i].value(typ).D, sums[j].value(typ).D
			if got, want := compareNativeSumCoefficients(&sums[i], &sums[j]), left.Cmp(right); got != want {
				t.Fatalf("compare %s and %s = %d, want %d", left, right, got, want)
			}
			if sums[i].value(typ).D.Cmp(left) != 0 || sums[j].value(typ).D.Cmp(right) != 0 {
				t.Fatal("comparison changed an input coefficient")
			}
		}
	}
}

func nativeGroupedDecimalTopKFixture(t *testing.T) (*selectPlan, arrowFixedBinding, *Func, ColType) {
	t.Helper()
	t.Setenv(nativeGroupedDecimalTopKOption, "1")
	t.Setenv(nativeGroupedDecimalAnchorOption, "1")
	typ := decimalType(38, 0)
	sum := &Func{Name: "SUM"}
	bound := arrowFixedBinding{
		groups: []columnMeta{{Name: "key", Type: typeInt64}, {Name: "a", Type: typeString},
			{Name: "b", Type: typeString}, {Name: "balance", Type: decimalType(15, 2)}},
		types: []arrowFixedShape{{kind: KindDecimal}}, memoPartialGroups: true,
	}
	limit := int64(3)
	plan := &selectPlan{
		sel:   &SelectStmt{Limit: &limit},
		items: []planItem{{expr: sum, typ: typ}},
		order: []planOrder{{expr: sum, desc: true}},
	}
	for _, col := range bound.groups {
		plan.items = append(plan.items, planItem{expr: &ColumnRef{Name: col.Name}, typ: col.Type})
	}
	return plan, bound, sum, typ
}

func TestNativeGroupedDecimalTopKExactOrder(t *testing.T) {
	plan, bound, sum, typ := nativeGroupedDecimalTopKFixture(t)
	wideTerm := new(big.Int).Mul(new(big.Int).Exp(big.NewInt(10), big.NewInt(37), nil), big.NewInt(9))
	negative := new(big.Int).Neg(wideTerm)
	partial := func(id, text string, coefficient *big.Int) nativeGroupedDecimalTestRow {
		row := nativeGroupedDecimalTestRow{keys: [4]string{id, text, "x", "1.50"}, sum: coefficient}
		if coefficient != nil {
			row.count = 1
		}
		return row
	}
	waves := [][]nativeGroupedDecimalTestRow{
		{partial("8", "signed", negative), partial("2", "null", nil), partial("3", "earlier", big.NewInt(31)),
			partial("5", "signed wide", negative), partial("6", "wide", wideTerm)},
		{partial("1", "later", big.NewInt(31)), partial("6", "wide", wideTerm),
			partial("5", "signed wide", negative), partial("7", "null", nil)},
	}
	read := func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		for _, wave := range waves {
			batch := nativeGroupedDecimalTestBatch(wave)
			err := consume(batch, len(wave))
			batch.Release()
			if err != nil {
				return true, err
			}
		}
		return true, nil
	}
	ordinary, used, err := mergeNativeGroupedDecimalSum(t.Context(), bound, sum, typ, read, nil)
	if err != nil || !used || len(ordinary) != 7 {
		t.Fatalf("ordinary groups=%d used=%t err=%v", len(ordinary), used, err)
	}
	cases := []struct {
		desc, nullFirst, nullLast bool
		limit                     int64
	}{
		{true, false, true, 2},   // wide, then earlier equal groups at the cutoff
		{true, false, false, 3},  // default DESC NULLS FIRST, then wide
		{false, false, false, 4}, // negative wide, negative, and both equal peers
		{false, true, false, 10}, // fewer than LIMIT, all rows
	}
	for _, tc := range cases {
		plan.sel.Limit = &tc.limit
		plan.order[0] = planOrder{expr: sum, desc: tc.desc, nullsFirst: tc.nullFirst, nullsLast: tc.nullLast}
		finish := bindNativeGroupedDecimalTopK(plan, bound.groups, sum, typ)
		if finish == nil {
			t.Fatal("eligible terminal plan was refused")
		}
		metrics := &arrowHashScanMetrics{}
		ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics)
		got, used, err := mergeNativeGroupedDecimalSum(ctx, bound, sum, typ, read, finish)
		if err != nil || !used || got != nil {
			t.Fatalf("terminal groups=%v used=%t err=%v", got, used, err)
		}
		want := slices.Clone(ordinary)
		if err := sortSlice(ctx, want, func(i, j int) bool {
			return lessKeys([]Value{want[i].results[sum]}, []Value{want[j].results[sum]}, plan.order)
		}); err != nil {
			t.Fatal(err)
		}
		want = want[:min(len(want), int(tc.limit))]
		if len(finish.rows) != len(want) || metrics.nativeGroupedDecimalTopKPlans.Load() != 1 ||
			metrics.nativeGroupedDecimalTopKInputs.Load() != 7 || metrics.nativeGroupedDecimalTopKRows.Load() != int64(len(want)) {
			t.Fatalf("unexpected bounded output %d for %+v", len(finish.rows), tc)
		}
		for i, group := range want {
			row := finish.rows[i]
			value := group.results[sum]
			if row[1].I != group.rep["key"].I || row[2].S != group.rep["a"].S ||
				row[0].T != value.T || row[0].Null != value.Null || !value.Null && row[0].D.Cmp(value.D) != 0 {
				t.Fatalf("wrong row %d for %+v", i, tc)
			}
		}
	}
	finish := bindNativeGroupedDecimalTopK(plan, bound.groups, sum, typ)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := mergeNativeGroupedDecimalSum(ctx, bound, sum, typ, read, finish); err == nil || finish.rows != nil {
		t.Fatalf("cancelled merge exposed terminal output, err=%v", err)
	}
}

func TestNativeGroupedDecimalTopKRefusesUnsupportedOrder(t *testing.T) {
	plan, bound, sum, typ := nativeGroupedDecimalTopKFixture(t)
	order := plan.order
	for _, sort := range [][]planOrder{
		append(slices.Clone(order), planOrder{expr: &ColumnRef{Name: "key"}}),
		{{expr: &ColumnRef{Name: "key"}}},
	} {
		plan.order = sort
		if bindNativeGroupedDecimalTopK(plan, bound.groups, sum, typ) != nil {
			t.Fatal("accepted a different or extra sort key")
		}
	}
	plan.order = order
	limit := int64(513)
	plan.sel.Limit = &limit
	if bindNativeGroupedDecimalTopK(plan, bound.groups, sum, typ) != nil {
		t.Fatal("accepted an unbounded heap")
	}
}

func TestArrowNativeGroupedDecimalTopK(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a Redis Software fixture with the Arrow module")
	}
	t.Setenv(nativeGroupedDecimalSumOption, "1")
	t.Setenv(nativeGroupedDecimalAnchorOption, "1")
	t.Setenv("REDIS_ARROW_FIXED_PARTIAL_GROUP_MEMO", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_dec_top_f:k,s,amt,q;public.it_dec_top_s:k,n,label:text,bal;public.it_dec_top_n:k,label:text")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, table := range []string{"it_dec_top_f", "it_dec_top_s", "it_dec_top_n"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_dec_top_f (k BIGINT, s BIGINT, amt DECIMAL(18,2), q INTEGER)")
	h.exec("CREATE TABLE it_dec_top_s (k BIGINT, n BIGINT, label VARCHAR, bal DECIMAL(12,2))")
	h.exec("CREATE TABLE it_dec_top_n (k BIGINT, label VARCHAR)")
	h.exec("INSERT INTO it_dec_top_n VALUES (1,'DE'),(2,'JP')")
	h.exec("INSERT INTO it_dec_top_s VALUES (1,1,'abc',-5),(2,1,'def',10),(3,2,'ghi',NULL)")
	h.exec("INSERT INTO it_dec_top_f VALUES (1,1,20,3),(1,1,-5,2),(2,2,10,1),(3,2,15,1),(4,3,NULL,2)")
	const sql = `SELECT f.k,s.label,s.bal,n.label,SUM(f.amt*f.q) AS value
		FROM it_dec_top_f f,it_dec_top_s s,it_dec_top_n n
		WHERE f.s=s.k AND s.n=n.k
		GROUP BY f.k,s.label,s.bal,n.label ORDER BY value DESC LIMIT 2`
	for _, mode := range []string{"0", "1"} {
		t.Setenv(nativeGroupedDecimalTopKOption, mode)
		h.expectRows(sql, "4|ghi|NULL|JP|NULL", "1|abc|-5.00|DE|50.00")
		m := projectedJoinMetrics(t, h, sql)
		if m["native_grouped_decimal_sum_plans"] != 1 ||
			(m["native_grouped_decimal_topk_plans"] == 1) != (mode == "1") ||
			mode == "1" && (m["native_grouped_decimal_topk_inputs"] != 4 || m["native_grouped_decimal_topk_rows"] != 2) {
			t.Fatalf("native grouped Decimal and terminal rows in mode %s: %v", mode, m)
		}
	}
}
