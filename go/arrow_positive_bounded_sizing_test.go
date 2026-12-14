// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"strconv"
	"testing"
)

func TestPositiveSizingFloor(t *testing.T) {
	const prefix = "rows:"
	n := semiJoinEagerRows + 1
	reply := make([]any, n+1)
	reply[0] = int64(n)
	for i := 1; i <= n; i++ {
		reply[i] = prefix + strconv.Itoa(i)
	}
	if !positiveSizingFloor(reply, prefix) {
		t.Fatal("expected a distinct same-generation lower bound")
	}
	if positiveSizingFloor(reply, "other:") || positiveSizingFloor(reply[:len(reply)-1], prefix) {
		t.Fatal("a different generation or partial window must retain ordinary sizing")
	}
	reply[0] = int64(n - 1)
	if positiveSizingFloor(reply, prefix) {
		t.Fatal("a contradictory Search total cannot prove the eager threshold")
	}
	reply[0] = "malformed"
	if positiveSizingFloor(reply, prefix) {
		t.Fatal("a malformed Search total cannot prove the eager threshold")
	}
	reply[0] = int64(n)
	reply[n] = reply[n-1]
	if positiveSizingFloor(reply, prefix) {
		t.Fatal("duplicate IDs cannot prove the eager threshold")
	}
	reply[n] = prefix + "0" + strconv.Itoa(n)
	if positiveSizingFloor(reply, prefix) {
		t.Fatal("noncanonical IDs cannot prove the eager threshold")
	}
}

func TestBoundedPositiveSizingRestrictedReader(t *testing.T) {
	t.Setenv(nativePositiveBoundedSizingOption, "1")
	t.Setenv("REDIS_ARROW_NATIVE_POSITIVE_EXISTS", "1")
	t.Setenv("REDIS_ARROW_MANAGED_SEGMENTS", "1")
	ctx := context.WithValue(t.Context(), arrowReadDefaultsKey{}, true)
	plan := &selectPlan{meta: &tableMeta{}, sel: &SelectStmt{GroupBy: []Expr{&ColumnRef{Name: "priority"}}}}
	e := &executor{store: &store{}}
	if !e.canTryBoundedPositiveSizing(ctx, plan, nil) {
		t.Fatal("unexpected guard refusal for an ordinary reader")
	}
	e.store.restrictedReader = true
	if e.canTryBoundedPositiveSizing(ctx, plan, nil) {
		t.Fatal("a restricted principal must retain ordinary sizing")
	}
}

func TestBoundedPositiveSizingValidatesDateBounds(t *testing.T) {
	const query = "WITH t(d) AS (VALUES (DATE '2000-01-01')) SELECT d FROM t WHERE "
	e, plan := deferredTestPlan(t, query+"d >= CAST('2000-01-01' AS date) AND d < CAST('2000-04-01' AS date)")
	terms := conjuncts(plan.sel.Where, nil)
	ref, _, _, ok := comparison(terms[0])
	if !ok {
		t.Fatal("date bound did not bind to its local comparison")
	}
	meta := &tableMeta{Columns: []columnMeta{{Name: ref.Name, Field: "d", Type: typeDate, Indexed: true}}}
	if !e.totalPositiveDateBounds(t.Context(), meta, terms) {
		t.Fatal("valid literal date range was refused")
	}
	invalid := &Cast{X: &Literal{V: Value{T: typeString, S: "bad"}}, T: typeDate}
	terms[0] = &Binary{Op: ">=", L: ref, R: invalid}
	if e.totalPositiveDateBounds(t.Context(), meta, terms) {
		t.Fatal("invalid literal cannot move native reads before ordinary error evaluation")
	}
}
