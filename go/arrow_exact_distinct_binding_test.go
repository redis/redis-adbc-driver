// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "testing"

func TestArrowExactDistinctCapabilityIsIndependent(t *testing.T) {
	for _, tc := range []struct {
		name    string
		present bool
		limit   int
		want    bool
	}{
		{"advertised", true, -1, true},
		{"older module", false, -1, false},
		{"truncated reply", true, 37, false},
		{"empty reply", true, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := newDirectRedisClient(nil, timeouts{})
			client.AddHook(&arrowModuleCapabilityReplies{exactDistinct: tc.present, optionalLimit: tc.limit})
			if err := checkArrowModule(t.Context(), client); err != nil {
				t.Fatal(err)
			}
			if client.hashAggregateDistinct != tc.want || !client.hashAggregate {
				t.Fatalf("distinct=%t aggregate=%t, want distinct=%t", client.hashAggregateDistinct, client.hashAggregate, tc.want)
			}
		})
	}
}

func TestArrowExactDistinctBindingAdmitsOnlyExactDirectInputs(t *testing.T) {
	t.Setenv("REDIS_ARROW_EXACT_COUNT_DISTINCT", "1")
	for _, tc := range []struct {
		name string
		typ  ColType
		want bool
	}{
		{"integer", typeInt64, true},
		{"date", ColType{Kind: KindDate}, true},
		{"decimal", decimalType(18, 2), true},
		{"unbounded decimal", decimalType(0, 0), false},
		{"wide decimal", decimalType(38, 2), false},
		{"text", typeString, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meta := &tableMeta{Columns: []columnMeta{{Name: "x", Type: tc.typ}}}
			plan := &selectPlan{meta: meta, sel: &SelectStmt{}}
			count := &Func{Name: "COUNT", Distinct: true, Args: []Expr{&ColumnRef{Name: "x"}}}
			client := newDirectRedisClient(nil, timeouts{})
			client.hashAggregateDistinct = true
			e := &executor{store: &store{client: client}}
			env := e.newEnv(t.Context(), meta.types(), nil)
			bound, ok := bindArrowFixed(plan, wherePlan{}, []*Func{count}, env)
			if ok != tc.want {
				t.Fatalf("bound=%t, want %t", ok, tc.want)
			}
			if ok && (len(bound.spec.Reductions) != 1 || bound.spec.Reductions[0].Op != "count_distinct" || bound.spec.Reductions[0].Input.Op != "field") {
				t.Fatalf("unexpected exact reduction: %+v", bound.spec.Reductions)
			}
			client.hashAggregateDistinct = false
			if _, ok := bindArrowFixed(plan, wherePlan{}, []*Func{count}, env); ok {
				t.Fatal("accepted old module")
			}
			client.hashAggregateDistinct = true
			t.Setenv("REDIS_ARROW_EXACT_COUNT_DISTINCT", "0")
			if _, ok := bindArrowFixed(plan, wherePlan{}, []*Func{count}, env); ok {
				t.Fatal("accepted disabled feature")
			}
			t.Setenv("REDIS_ARROW_EXACT_COUNT_DISTINCT", "1")
			count.Name = "SUM"
			if _, ok := bindArrowFixed(plan, wherePlan{}, []*Func{count}, env); ok {
				t.Fatal("accepted SUM DISTINCT")
			}
			count.Name = "COUNT"
			count.Args[0] = &Binary{Op: "+", L: &ColumnRef{Name: "x"}, R: &Literal{V: intValue(typeInt64, 1)}}
			if _, ok := bindArrowFixed(plan, wherePlan{}, []*Func{count}, env); ok {
				t.Fatal("accepted distinct expression")
			}
		})
	}
}
