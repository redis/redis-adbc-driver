// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"reflect"
	"testing"
)

func TestFixedWidthTripleMaterializedJoinExact(t *testing.T) {
	const rows = 1024
	pairs := []equiPair{
		{left: &ColumnRef{Name: "l.year"}, right: &ColumnRef{Name: "r.year"}},
		{left: &ColumnRef{Name: "l.item"}, right: &ColumnRef{Name: "r.item"}},
		{left: &ColumnRef{Name: "l.customer"}, right: &ColumnRef{Name: "r.customer"}},
	}
	types := map[string]ColType{
		"l.year": typeInt64, "l.item": typeInt32, "l.customer": typeInt16, "l.id": typeInt64,
		"r.year": typeInt64, "r.item": typeInt16, "r.customer": typeInt64, "r.id": typeInt64, "r.ok": typeBool,
	}
	left, right := make([]map[string]Value, rows), make([]map[string]Value, rows)
	for i := range left {
		v := int64(i)
		left[i] = map[string]Value{"l.year": intValue(typeInt64, -2000), "l.item": intValue(typeInt32, 7),
			"l.customer": intValue(typeInt16, v), "l.id": intValue(typeInt64, v)}
		right[i] = map[string]Value{"r.year": intValue(typeInt64, -2000), "r.item": intValue(typeInt16, 7),
			"r.customer": intValue(typeInt64, v), "r.id": intValue(typeInt64, v), "r.ok": boolValue(true)}
	}
	left[0]["l.year"], right[0]["r.year"] = intValue(typeInt64, math.MinInt64), intValue(typeInt64, math.MinInt64)
	left[1]["l.year"], right[1]["r.year"] = intValue(typeInt64, math.MaxInt64), intValue(typeInt64, math.MaxInt64)
	left[3]["l.customer"] = nullValue(typeInt16)
	delete(left[4], "l.item")
	delete(right[5], "r.customer")
	right[6]["r.item"] = intValue(typeInt16, 8)
	right[8]["r.ok"] = nullValue(typeBool)
	right[11]["r.customer"], right[13]["r.customer"] = right[8]["r.customer"], right[8]["r.customer"]
	filter := []Expr{&ColumnRef{Name: "r.ok"}}
	t.Setenv("REDIS_FIXED_WIDTH_MATERIALIZED_JOIN", "1")
	for _, kind := range []string{"LEFT", "INNER"} {
		run := func(mode string, expectedPlans int64) []map[string]Value {
			t.Helper()
			t.Setenv(fixedWidthTripleJoinOption, mode)
			metrics := &arrowHashScanMetrics{}
			env := &evalEnv{ctx: context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics), types: types}
			var exec executor
			got, err := exec.joinRows(env, kind, left, right, pairs, filter)
			if err != nil || metrics.fixedWidthTripleMaterializedJoinPlans.Load() != expectedPlans ||
				metrics.fixedWidthMaterializedJoinRows.Load() != expectedPlans*rows*2 {
				t.Fatalf("mode %s %s: rows=%d metrics=%s err=%v", mode, kind, len(got), metrics.json(), err)
			}
			return got
		}
		want, got := run("0", 0), run("1", 1)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("%s join output or duplicate order changed", kind)
		}
		var matches []int64
		for _, row := range got {
			if row["l.id"].I == 8 {
				if rhs, ok := row["r.id"]; ok {
					matches = append(matches, rhs.I)
				}
			}
		}
		if !reflect.DeepEqual(matches, []int64{11, 13}) {
			t.Fatalf("NULL residual or duplicate order changed: %v", matches)
		}
		old := right[17]["r.year"]
		right[17]["r.year"] = stringValue("unproved native key type")
		if !reflect.DeepEqual(run("1", 0), run("0", 0)) {
			t.Fatalf("%s declined shape changed the ordinary join", kind)
		}
		right[17]["r.year"] = old
	}
}

func TestFixedWidthTripleMaterializedJoinSQL(t *testing.T) {
	const q = `WITH ss AS (SELECT 2000 yr, CAST(i%32 AS INTEGER) item, i cust FROM generate_series(0, 1023) g(i)),
		ws AS (SELECT 2000 yr, CAST(i%32 AS SMALLINT) item, i cust, i val FROM generate_series(256, 1279) g(i)),
		cs AS (SELECT 2000 yr, CAST(i%32 AS BIGINT) item, i cust, i val FROM generate_series(512, 1535) g(i))
		SELECT COUNT(*), COUNT(ws.val), COUNT(cs.val) FROM ss
		LEFT JOIN ws ON ss.yr=ws.yr AND ss.item=ws.item AND ss.cust=ws.cust
		LEFT JOIN cs ON ss.yr=cs.yr AND ss.item=cs.item AND ss.cust=cs.cust`
	t.Setenv("REDIS_FIXED_WIDTH_MATERIALIZED_JOIN", "1")
	for _, tc := range []struct {
		mode  string
		plans int64
	}{{"0", 0}, {"1", 2}, {"", 2}} {
		t.Setenv(fixedWidthTripleJoinOption, tc.mode)
		exec, plan := deferredTestPlan(t, q)
		metrics := &arrowHashScanMetrics{}
		ctx := context.WithValue(t.Context(), fastestArrowOptimizationsKey{}, true)
		ctx = context.WithValue(ctx, arrowHashScanMetricsKey{}, metrics)
		rows, err := exec.runSelect(ctx, plan, nil)
		if err != nil || len(rows) != 1 || len(rows[0]) != 3 ||
			rows[0][0].I != 1024 || rows[0][1].I != 768 || rows[0][2].I != 512 ||
			metrics.fixedWidthTripleMaterializedJoinPlans.Load() != tc.plans {
			t.Fatalf("mode %s: rows=%v metrics=%s err=%v", tc.mode, rows, metrics.json(), err)
		}
	}
}

func TestFixedWidthTripleMaterializedJoinBoundsAndCancellation(t *testing.T) {
	row := map[string]Value{"l": intValue(typeInt64, 1), "r": intValue(typeInt64, 1)}
	pair := equiPair{left: &ColumnRef{Name: "l"}, right: &ColumnRef{Name: "r"}}
	keys := []equiPair{pair, pair, pair}
	rows := make([]map[string]Value, 1024)
	for i := range rows {
		rows[i] = row
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	env := &evalEnv{ctx: ctx, types: map[string]ColType{"l": typeInt64, "r": typeInt64}}
	if got, err := buildFixedWidthTripleJoinIndex(env, rows, rows, keys); got != nil || err == nil {
		t.Fatalf("canceled join built an index: %v, %v", got, err)
	}
	env.ctx = t.Context()
	over := make([]map[string]Value, fixedWidthTripleJoinRows-len(rows)+1)
	if got, err := buildFixedWidthTripleJoinIndex(env, rows, over, keys); got != nil || err != nil {
		t.Fatalf("oversized join should use normal fallback: %v, %v", got, err)
	}
}
