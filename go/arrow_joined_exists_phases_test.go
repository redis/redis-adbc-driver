// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"testing"
)

func TestJoinedExistsPhaseOrdinals(t *testing.T) {
	m := &arrowHashScanMetrics{}
	ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, m)
	body := &selectPlan{meta: &tableMeta{join: &joinPlan{items: make([]*joinItem, 2)}}}
	arm := func(not bool) *Subquery {
		return &Subquery{Kind: SubqueryExists, Not: not, semi: &semiJoin{
			plan: body, joined: true, outer: []outerRef{{name: "x.key", up: 1}}, types: []ColType{typeInt32},
		}}
	}
	a, b, c := arm(false), arm(true), arm(true)
	plan := &selectPlan{
		meta: &tableMeta{join: &joinPlan{items: make([]*joinItem, 3)}},
		sel: &SelectStmt{
			GroupBy: []Expr{&ColumnRef{Name: "group"}},
			Where:   &Binary{Op: "AND", L: a, R: &Binary{Op: "AND", L: b, R: c}},
		},
	}
	t.Setenv("REDIS_ARROW_JOINED_EXISTS_PHASES", "0")
	if observeJoinedExists(ctx, plan) != nil {
		t.Fatal("disabled observer found an eligible statement")
	}
	t.Setenv("REDIS_ARROW_JOINED_EXISTS_PHASES", "1")
	trace := observeJoinedExists(ctx, plan)
	if trace == nil {
		t.Fatal("same-key EXISTS family was not observed")
	}
	attached := context.WithValue(ctx, joinedExistsPhaseKey{}, trace)
	if got := joinedExistsPhaseArm(attached, c); got != &m.joinedExistsPhaseArms[2] {
		t.Fatal("third syntactic arm was renumbered")
	} else {
		got.attempts.Add(1)
		got.groups.Add(11)
	}
	if observeJoinedExists(attached, plan) != nil {
		t.Fatal("nested observer overrode the statement owner")
	}
	var result map[string]int64
	if err := json.Unmarshal([]byte(m.json()), &result); err != nil || result["joined_exists_arm3_keys"] != 11 ||
		result["joined_exists_arm1_attempts"] != 0 {
		t.Fatalf("invalid bounded observer receipt: %v %v", result, err)
	}
	b.semi.outer[0].name = "different.key"
	if observeJoinedExists(ctx, plan) != nil {
		t.Fatal("different outer key entered the same-key observer")
	}
}
