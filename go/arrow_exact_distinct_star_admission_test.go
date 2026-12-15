// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import "testing"

func TestPreparedDistinctStarRejectsUnsupportedSubqueryBeforePreparation(t *testing.T) {
	t.Setenv("REDIS_ARROW_EXACT_COUNT_DISTINCT", "1")
	meta := &tableMeta{Columns: []columnMeta{{Name: "g", Type: typeString}, {Name: "x", Type: typeInt64}}, join: &joinPlan{}}
	plan := &selectPlan{meta: meta, sel: &SelectStmt{GroupBy: []Expr{&ColumnRef{Name: "g"}}}}
	count := &Func{Name: "COUNT", Distinct: true, Args: []Expr{&ColumnRef{Name: "x"}}}
	client := newDirectRedisClient(nil, timeouts{})
	client.hashAggregateDistinct = true
	e := &executor{store: &store{client: client}}
	env := e.newEnv(t.Context(), meta.types(), nil)
	residual := parseTestExpr(t, "x NOT IN (SELECT y FROM supplier)")
	// This is the previous preparer's exact admission sequence: binding
	// ignores WHERE and succeeds, but its post-dimension callback cannot
	// represent the NOT IN predicate. Preparation has already spent reads.
	admitted, ok := bindArrowFixedPlan(plan, wherePlan{}, []*Func{count}, env, false, false)
	if !ok || admitted.filter(residual, meta, env) {
		t.Fatal("fixture must reproduce late prepared-star refusal")
	}
	if _, ok := bindPreparedStarAggregate(plan, residual, []*Func{count}, env, false); ok {
		t.Fatal("unsupported DISTINCT subquery admitted before dimension preparation")
	}
	// A proven lowered date predicate has no subquery and remains eligible.
	if _, ok := bindPreparedStarAggregate(plan, parseTestExpr(t, "x>=1"), []*Func{count}, env, false); !ok {
		t.Fatal("plain/lowered predicates lost native DISTINCT admission")
	}
	count.Distinct = false
	if _, ok := bindPreparedStarAggregate(plan, residual, []*Func{count}, env, false); !ok {
		t.Fatal("ordinary COUNT preparation behavior changed")
	}
}
