// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"testing"
)

func TestOuterLeafDemandDeclinesRestrictedReader(t *testing.T) {
	t.Setenv("REDIS_ARROW_OUTER_LEAF_DEMAND", "1")
	ctx := context.WithValue(t.Context(), arrowComputeKey{}, true)
	ctx = context.WithValue(ctx, arrowHashScanKey{}, true)
	e := &executor{store: &store{restrictedReader: true, client: &directRedisClient{hashFilter: true}}}
	shape := &starShape{snowflake: true, dims: []starDimension{{outer: true}}}
	if got := e.outerLeafDemandIndex(ctx, shape, nil, nil); got != -1 {
		t.Fatalf("restricted reader unexpectedly admitted leaf %d", got)
	}
}

func TestOuterLeafProofForPushedDateBounds(t *testing.T) {
	e := &executor{}
	ctx := t.Context()
	types := map[string]ColType{"d_date": typeDate, "raw_date": typeString}
	for _, tc := range []struct {
		name  string
		where string
		want  bool
	}{
		{"Q40 bounds", "d_date BETWEEN CAST('2000-02-10' AS DATE) AND CAST('2000-04-10' AS DATE)", true},
		{"reversed bounds", "CAST('2000-02-10' AS DATE) <= d_date", true},
		{"invalid calendar date", "d_date >= CAST('2000-02-30' AS DATE)", false},
		{"statement date alias", "d_date >= CAST('today' AS DATE)", false},
		{"nonliteral", "d_date >= CAST(raw_date AS DATE)", false},
		{"nonconstant expression", "d_date >= CAST(raw_date || '01' AS DATE)", false},
		{"fallback cast", "d_date >= TRY_CAST('2000-02-10' AS DATE)", false},
		{"other resulting type", "d_date >= CAST('2000-02-10' AS TIMESTAMP)", false},
		{"preserved unsupported conjunct", "d_date >= CAST('2000-02-10' AS DATE) AND d_date >= CAST(raw_date AS DATE)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stmts, err := ParseScript("SELECT 1 WHERE " + tc.where)
			if err != nil {
				t.Fatal(err)
			}
			predicate := stmts[0].Stmt.(*SelectStmt).Where
			countCasts := func() int {
				casts := 0
				walkExpr(predicate, func(node Expr) {
					if _, ok := node.(*Cast); ok {
						casts++
					}
				})
				return casts
			}
			before := countCasts()
			if before == 0 || snowflakePurePredicate(predicate, types) {
				t.Fatal("test must start with a DATE cast that the ordinary proof declines")
			}
			if got := e.outerLeafProveDatePredicate(ctx, predicate, types); got != tc.want {
				t.Fatalf("admitted = %v, want %v", got, tc.want)
			}
			if countCasts() != before {
				t.Fatal("proof rewrote the scan predicate")
			}
			if tc.name == "Q40 bounds" {
				domain := typeDate
				domain.Alias = "date_domain"
				if e.outerLeafProveDatePredicate(ctx, predicate, map[string]ColType{"d_date": domain}) {
					t.Fatal("proof admitted a domain column")
				}
				env := e.newEnv(ctx, types, nil)
				value, err := env.eval(&Cast{X: &Literal{V: stringValue("2000-02-10")}, T: typeDate})
				if err != nil {
					t.Fatal(err)
				}
				env.row = map[string]Value{"d_date": value}
				out, err := env.eval(predicate)
				if truth, known := truthy(out); err != nil || !known || !truth {
					t.Fatalf("lower endpoint = %+v, %v", out, err)
				}
				env.row["d_date"] = nullValue(typeDate)
				out, err = env.eval(predicate)
				if err != nil || !out.Null {
					t.Fatalf("NULL date = %+v, %v", out, err)
				}
			}
		})
	}
}

func TestOuterLeafDemandKeepsExactCompositeProbe(t *testing.T) {
	fact := &tableMeta{Columns: []columnMeta{{Name: "f.a", Type: typeInt64}, {Name: "f.b", Type: typeInt64}}}
	leaf := &tableMeta{Columns: []columnMeta{{Name: "r.a", Type: typeInt64, Indexed: true}, {Name: "r.b", Type: typeInt64, Indexed: true}}}
	dim := &starDimension{factCols: []string{"f.a", "f.b"}, dimCols: []string{"r.a", "r.b"}}
	f := func(a, b int64) map[string]Value {
		return map[string]Value{"f.a": intValue(typeInt64, a), "f.b": intValue(typeInt64, b)}
	}
	null := map[string]Value{"f.a": intValue(typeInt64, 3), "f.b": {T: typeInt64, Null: true}}
	facts := []map[string]Value{f(1, 10), f(2, 20), f(1, 10), null}
	demand := andAll(outerLeafDemandTerms(fact, leaf, dim, facts))
	if demand == nil {
		t.Fatal("no candidate predicate")
	}
	e := &executor{}
	env := e.newEnv(context.Background(), leaf.types(), nil)
	hits := newStarDimRows()
	for _, tt := range []struct {
		a, b int64
		want bool
	}{
		{1, 10, true}, {1, 10, true}, {1, 20, true},
		{3, 20, false}, {9, 10, false}, {2, 90, false},
	} {
		row := map[string]Value{"r.a": intValue(typeInt64, tt.a), "r.b": intValue(typeInt64, tt.b)}
		env.row = row
		v, err := env.eval(demand)
		yes, ok := truthy(v)
		if err != nil || (yes && ok) != tt.want {
			t.Fatalf("key (%d,%d) admitted %v, err %v, want %v", tt.a, tt.b, yes && ok, err, tt.want)
		}
		if yes && ok {
			hits.add(row, dim.dimCols, nil)
		}
	}
	want := []int{2, 0, 2, 0}
	for i, row := range facts {
		count := 0
		for r := hits.lookup(row, dim.factCols); r >= 0; r = hits.next[r] {
			count++
		}
		if count != want[i] {
			t.Fatalf("probe %d matched %d, want %d", i, count, want[i])
		}
	}
	if terms := outerLeafDemandTerms(fact, leaf, dim, []map[string]Value{null}); terms != nil {
		t.Fatal("all NULL facts should decline")
	}
	if terms := outerLeafDemandTerms(fact, leaf, dim, []map[string]Value{f(exactDoubleLimit, 10)}); terms != nil {
		t.Fatal("unsafe numeric Search key admitted")
	}
}

func TestOuterLeafFactResidualUsesOrdinaryKeyDemand(t *testing.T) {
	const key = "f.item"
	values := make(map[string]Value, 88)
	for i := range 88 {
		value := intValue(typeInt64, int64(2*i))
		k, _ := joinKey(value)
		values[k] = value
	}
	predicate := keyDemandExpr(key, values)
	e := &executor{cache: newExecCache()}
	types := map[string]ColType{key: typeInt64}
	env := e.newEnv(t.Context(), types, nil)
	if bindManagedAggregatePredicate(predicate, types, nil, env.zone()) != nil {
		t.Fatal("test demand must exceed the positional residual binder's budget")
	}
	for _, tc := range []struct {
		value Value
		want  bool
	}{
		{intValue(typeInt64, 174), true},
		{intValue(typeInt64, 173), false},
		{intValue(typeInt64, 176), false},
		{nullValue(typeInt64), false},
	} {
		env.row = map[string]Value{key: tc.value}
		value, err := env.eval(predicate)
		truth, known := truthy(value)
		if err != nil || (known && truth) != tc.want || tc.value.Null != value.Null {
			t.Fatalf("key %+v evaluated to %+v, %v", tc.value, value, err)
		}
	}
}
