// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"reflect"
	"testing"

	"github.com/apache/arrow-go/v18/arrow"
)

func TestCompactDistinctAntiFinish(t *testing.T) {
	t.Setenv(compactDistinctAntiFinishOption, "1")
	t.Setenv("REDIS_ARROW_COMPACT_PROJECTED_DISTINCT_ANTI", "1")
	t.Setenv("REDIS_ARROW_NATIVE_GROUP_PHASE_TIMING", "1")
	const query = `WITH p(k,brand,kind,sz) AS (VALUES (1,'A','T',3)),
		ps(k,s) AS (VALUES (1,2))
		SELECT p.sz AS size, p.brand AS name, COUNT(DISTINCT ps.s) AS hits, p.kind
		FROM p,ps WHERE p.k=ps.k GROUP BY p.brand,p.kind,p.sz
		ORDER BY hits DESC, name DESC NULLS FIRST, size ASC`
	e, plan := deferredTestPlan(t, query)
	metrics := &arrowHashScanMetrics{}
	ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics)
	base := &selectPlan{}
	aggs := plan.aggregateCalls()
	finish := e.bindCompactDistinctAntiFinish(ctx, plan, aggs)
	if finish == nil {
		t.Fatal("direct group, count and alias ordering did not bind")
	}
	cols := make([]columnMeta, 0, len(plan.sel.GroupBy)+1)
	for _, expr := range plan.sel.GroupBy {
		col, ok := arrowFixedColumn(plan.meta, expr)
		if !ok {
			t.Fatal("group expression was not a bound column")
		}
		cols = append(cols, col)
	}
	key, ok := arrowFixedColumn(plan.meta, aggs[0].Args[0])
	if !ok {
		t.Fatal("count expression was not a bound column")
	}
	bound := arrowFixedBinding{groups: append(cols, key), types: []arrowFixedShape{{kind: KindInt64}}}
	native := []*Func{{Name: "COUNT", Star: true}}
	n := func(i int64) Value { return intValue(typeInt64, i) }
	row := func(brand Value, kind string, supplier Value) [4]Value {
		return [4]Value{brand, stringValue(kind), n(3), supplier}
	}
	a := stringValue("A")
	b := stringValue("B")
	z := row(a, "Z", n(1))
	first := compactDistinctAntiTestBatch(t, [][4]Value{z, row(a, "T", n(1)),
		row(nullValue(typeString), "T", n(-2)), row(b, "N", nullValue(typeInt64))}, 1, true)
	second := compactDistinctAntiTestBatch(t, [][4]Value{z, row(b, "N", n(5))}, 1, true)
	read := func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		if err := consume(first, 10); err != nil {
			return true, err
		}
		return true, consume(second, 10)
	}
	capture := bindCompactDistinctAnti(context.Background(), base, cols, key, map[int64]bool{5: true}, aggs[0])
	legacy, used, err := capture.run(ctx, base, bound, native, read)
	if err != nil || !used {
		t.Fatalf("legacy capture failed: %v", err)
	}
	var ordinary []aggregateOutput
	e.retained = &retainedExecution{working: newRetainedBudget(1 << 20)}
	finish.retained = &retainedExecution{working: newRetainedBudget(1 << 20)}
	env := e.newEnv(ctx, plan.meta.types(), nil)
	for i, group := range legacy {
		env.row, env.aggs = group.rep, group.results
		values, err := evalItems(env, plan.items)
		if err != nil {
			t.Fatal(err)
		}
		entry := aggregateOutput{ordinal: i, vals: values}
		for _, order := range plan.order {
			v, err := env.eval(order.expr)
			if err != nil {
				t.Fatal(err)
			}
			entry.keys = append(entry.keys, v)
		}
		ordinary = append(ordinary, entry)
	}
	sorter := aggregateTopK{order: plan.order}
	if err := sortSlice(ctx, ordinary, func(i, j int) bool { return sorter.better(ordinary[i], ordinary[j]) }); err != nil {
		t.Fatal(err)
	}
	want := make([][]Value, len(ordinary))
	for i, row := range ordinary {
		want[i] = row.vals
	}
	capture.finish = finish
	_, used, err = capture.run(ctx, base, bound, native, read)
	if err != nil || !used || !reflect.DeepEqual(finish.rows, want) ||
		finish.retained.working.remaining.Load() != e.retained.working.remaining.Load() ||
		metrics.compactDistinctAntiFinishPlans.Load() != 1 || metrics.compactDistinctAntiFinishRows.Load() != 3 ||
		metrics.compactDistinctAntiOutputNanos.Load() == 0 {
		t.Fatalf("finish changed exact output or receipts: %v %v %v", finish.rows, used, err)
	}
	if !finish.rows[0][1].Null || finish.rows[1][3].S != "Z" || finish.rows[2][3].S != "T" {
		t.Fatalf("NULL placement or stable ties changed: %v", finish.rows)
	}
	finish.rows = nil
	finish.retained = &retainedExecution{working: newRetainedBudget(0)}
	if _, _, err := capture.run(ctx, base, bound, native, read); err == nil || finish.rows != nil ||
		!finish.retained.working.failed.Load() {
		t.Fatal("retained budget error was not preserved")
	}

	finish.retained = nil
	if _, used, err := capture.run(ctx, base, bound, native, func(consume func(arrow.RecordBatch, int) error) (bool, error) {
		if err := consume(first, 10); err != nil {
			return true, err
		}
		return false, nil
	}); err != nil || used || finish.rows != nil || metrics.compactDistinctAntiFinishPlans.Load() != 1 {
		t.Fatal("native refusal published speculative output or changed the receipt")
	}

	limited := *plan
	sel := *plan.sel
	limited.sel = &sel
	limit := int64(1)
	sel.Limit = &limit
	if e.bindCompactDistinctAntiFinish(ctx, &limited, aggs) != nil {
		t.Fatal("LIMIT did not retain the ordinary output path")
	}
	expressionOrder := *plan
	expressionOrder.order = []planOrder{{expr: &Literal{V: n(1)}}}
	if e.bindCompactDistinctAntiFinish(ctx, &expressionOrder, aggs) != nil {
		t.Fatal("nonidentity ordering did not retain the ordinary output path")
	}
	t.Setenv(compactDistinctAntiFinishOption, "0")
	t.Setenv("REDIS_ARROW_NATIVE_GROUP_PHASE_TIMING", "0")
	if e.bindCompactDistinctAntiFinish(ctx, plan, aggs) != nil {
		t.Fatal("finish was enabled by default")
	}
}
