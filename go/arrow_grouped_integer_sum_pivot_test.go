// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"math/big"
	"os"
	"testing"
)

func TestBindGroupedIntegerSumPivot(t *testing.T) {
	const statement = `WITH f(k,d,sales,net,q) AS (VALUES (1,1,2::decimal(7,2),3::decimal(7,3),4)),
		d(k,month) AS (VALUES (1,1))
		SELECT f.k, SUM(CASE WHEN d.month=1 THEN f.sales*f.q ELSE 0 END), %s
		FROM f JOIN d ON f.d=d.k GROUP BY f.k`
	for _, tc := range []struct {
		name, sum string
		want      bool
	}{
		{"second measure", "SUM(CASE WHEN 2=d.month THEN f.net*f.q ELSE 0 END)", true},
		{"missing else", "SUM(CASE WHEN d.month=2 THEN f.net*f.q END)", false},
		{"nonzero else", "SUM(CASE WHEN d.month=2 THEN f.net*f.q ELSE 1 END)", false},
		{"different label", "SUM(CASE WHEN d.k=2 THEN f.net*f.q ELSE 0 END)", false},
		{"nonliteral condition", "SUM(CASE WHEN d.month=f.d THEN f.net*f.q ELSE 0 END)", false},
		{"division", "SUM(CASE WHEN d.month=2 THEN f.net/f.q ELSE 0 END)", false},
		{"inexact amount", "SUM(CASE WHEN d.month=2 THEN f.net::double precision*f.q ELSE 0 END)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, plan := deferredTestPlan(t, fmt.Sprintf(statement, tc.sum))
			pivot, got := bindGroupedIntegerSumPivot(plan, plan.aggregateCalls())
			if got != tc.want {
				t.Fatalf("admitted = %t, want %t", got, tc.want)
			}
			if got && (len(plan.sel.GroupBy) != 1 || len(pivot.plan.sel.GroupBy) != 2 ||
				len(pivot.measures) != 2 || pivot.measures[0].zero.T.Scale != 2 || pivot.measures[1].zero.T.Scale != 3) {
				t.Fatalf("expected one added discriminator and two fixed measures with independent scales: %+v", pivot)
			}
		})
	}
}

func TestGroupedIntegerSumPivotElseZeroAndNull(t *testing.T) {
	sales, net := &Func{Name: "SUM"}, &Func{Name: "SUM"}
	janSales, febSales, janNet, febNet := &Func{}, &Func{}, &Func{}, &Func{}
	salesType, netType := decimalType(57, 2), decimalType(57, 3)
	salesZero, netZero := decimalValue(big.NewInt(0), 57, 2), decimalValue(big.NewInt(0), 57, 3)
	calls := []integerSumPivotCall{{janSales, 0}, {febSales, 0}, {janNet, 1}, {febNet, 1}}
	p := integerSumPivot{
		groups:   []columnMeta{{Name: "warehouse", Type: typeString}},
		column:   columnMeta{Name: "month", Type: typeInt64},
		measures: []integerSumPivotMeasure{{sales, salesZero}, {net, netZero}},
		calls:    calls,
		byLabel:  map[int64][]integerSumPivotCall{1: {calls[0], calls[2]}, 2: {calls[1], calls[3]}},
	}
	partial := func(name string, month, total, paid Value) aggGroup {
		return aggGroup{rep: map[string]Value{"warehouse": stringValue(name), "month": month},
			results: map[*Func]Value{sales: total, net: paid}}
	}
	january, february := intValue(typeInt64, 1), intValue(typeInt64, 2)
	nullSales, nullNet := nullValue(salesType), nullValue(netType)
	debit, surplus := decimalValue(big.NewInt(-725), 57, 2), decimalValue(big.NewInt(12345), 57, 3)
	groups, ok, err := p.merge(context.Background(), []aggGroup{
		partial("sole month", january, nullSales, surplus),
		partial("other month", january, nullSales, nullNet),
		partial("other month", february, debit, nullNet),
		partial("null month", january, nullSales, nullNet),
		partial("null month", nullValue(typeInt64), debit, surplus),
		partial("unrequested", intValue(typeInt64, 3), debit, surplus),
	})
	if err != nil || !ok || len(groups) != 4 {
		t.Fatalf("groups=%v ok=%t err=%v", groups, ok, err)
	}
	want := [][]Value{
		{nullSales, salesZero, surplus, netZero},
		{salesZero, debit, netZero, netZero},
		{salesZero, salesZero, netZero, netZero},
		{salesZero, salesZero, netZero, netZero},
	}
	for i, group := range groups {
		for j, call := range calls {
			got, present := group.results[call.agg]
			expected := want[i][j]
			if !present || got.Null != expected.Null || got.T != expected.T || !got.Null && got.D.Cmp(expected.D) != 0 {
				t.Fatalf("group %d, SUM %d = %+v, want %+v", i, j, got, expected)
			}
		}
	}
}

func TestArrowGroupedIntegerSumPivot(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_ipivot_f:k,d,sales,net,q;public.it_ipivot_d:d,m;public.it_ipivot_s:k,store")
	for _, table := range []string{"it_ipivot_f", "it_ipivot_d", "it_ipivot_s"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_ipivot_f AS SELECT * FROM (VALUES
		(1,1,NULL::decimal(7,2),2::decimal(7,3),-2),
		(2,1,NULL::decimal(7,2),NULL::decimal(7,3),2),
		(2,2,9::decimal(7,2),1::decimal(7,3),2),
		(3,3,7::decimal(7,2),4::decimal(7,3),2)) vals(k,d,sales,net,q)`)
	h.exec(`CREATE TABLE it_ipivot_d AS SELECT * FROM (VALUES (1,1),(2,NULL::integer),(3,3)) vals(d,m)`)
	h.exec(`CREATE TABLE it_ipivot_s AS SELECT * FROM (VALUES (1,'A'::text),(2,'B'::text),(3,'C'::text)) vals(k,store)`)
	const query = `SELECT s.store,
		SUM(CASE WHEN d.m=1 THEN f.sales*f.q ELSE 0 END),
		SUM(CASE WHEN d.m=2 THEN f.sales*f.q ELSE 0 END),
		SUM(CASE WHEN d.m=1 THEN f.net*f.q ELSE 0 END),
		SUM(CASE WHEN d.m=2 THEN f.net*f.q ELSE 0 END)
		FROM it_ipivot_f f JOIN it_ipivot_d d ON f.d=d.d JOIN it_ipivot_s s ON f.k=s.k
		GROUP BY s.store ORDER BY s.store`
	for _, enabled := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_GROUPED_INTEGER_SUM_PIVOT", enabled)
		h.expectRows(query, "A|NULL|0.00|-4.000|0.000", "B|0.00|0.00|0.000|0.000", "C|0.00|0.00|0.000|0.000")
	}
	if m := projectedJoinMetrics(t, h, query); m["grouped_integer_sum_pivots"] != 1 {
		t.Fatalf("expected one grouped integer SUM pivot: %v", m)
	}
}

func TestArrowGroupedIntegerSumPivotRangeFallback(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_GROUPED_INTEGER_SUM_PIVOT", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_ipivot_rf:k,d,sales,net,q;public.it_ipivot_rd:d,m;public.it_ipivot_rs:k,store")
	for _, table := range []string{"it_ipivot_rf", "it_ipivot_rd", "it_ipivot_rs"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_ipivot_rf AS SELECT * FROM (VALUES
		(1,1,1::decimal(34,0),2::decimal(34,0),2),
		(1,2,9999999999999999999999999999999999::decimal(34,0),3::decimal(34,0),1000000)) vals(k,d,sales,net,q)`)
	h.exec(`CREATE TABLE it_ipivot_rd AS SELECT * FROM (VALUES (1,1),(2,2)) vals(d,m)`)
	h.exec(`CREATE TABLE it_ipivot_rs AS SELECT * FROM (VALUES (1,'A'::text)) vals(k,store)`)
	const query = `SELECT s.store,
		SUM(CASE WHEN d.m=1 THEN f.sales*f.q ELSE 0 END),
		SUM(CASE WHEN d.m=1 THEN f.net*f.q ELSE 0 END)
		FROM it_ipivot_rf f JOIN it_ipivot_rd d ON f.d=d.d JOIN it_ipivot_rs s ON f.k=s.k
		%s GROUP BY s.store`
	// Prove the same native shape succeeds when the large unrequested branch
	// is excluded. The full query must fall back instead of leaking its
	// speculative arithmetic failure into the original ELSE zero.
	for _, tc := range []struct {
		where  string
		pivots int64
	}{{"WHERE d.m=1", 1}, {"", 0}} {
		statement := fmt.Sprintf(query, tc.where)
		h.expectRows(statement, "A|2|4")
		if m := projectedJoinMetrics(t, h, statement); m["grouped_integer_sum_pivots"] != tc.pivots {
			t.Fatalf("where=%q pivot count = %v, want %d", tc.where, m, tc.pivots)
		}
	}
}
