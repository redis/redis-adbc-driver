// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestSharedUnionDistinctPreservesExactTuples(t *testing.T) {
	one := "SELECT CAST(1 AS BIGINT), CAST(1.20 AS DECIMAL(9,2))"
	two := "SELECT CAST(2 AS BIGINT), CAST(1.20 AS DECIMAL(9,2))"
	empty := "SELECT CAST(NULL AS BIGINT), CAST(NULL AS DECIMAL(9,2))"
	q := strings.Join([]string{one, empty, one, two, empty}, " UNION ")
	run := func(t *testing.T, query, flag string, pushes int64) []string {
		t.Helper()
		t.Setenv("REDIS_ARROW_SHARED_UNION_DISTINCT", flag)
		ps, err := ParseScript(query)
		if err != nil {
			t.Fatal(err)
		}
		metrics := &arrowHashScanMetrics{}
		ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics)
		e := &executor{cache: newExecCache()}
		plan, err := e.planSelect(ctx, ps[0].Stmt.(*SelectStmt), nil)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := e.runSelect(ctx, plan, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := metrics.sharedUnionDistincts.Load(); got != pushes {
			t.Fatalf("shared union count = %d, want %d", got, pushes)
		}
		keys := make([]string, len(rows))
		for i, row := range rows {
			keys[i] = rowKey(row)
		}
		return keys
	}
	if got, want := run(t, q, "1", 1), run(t, q, "0", 0); len(got) != 3 || !slices.Equal(got, want) {
		t.Fatalf("shared union result %v, baseline %v", got, want)
	}
	joined := `WITH a(x,y) AS (VALUES (1,10),(1,10),(2,20)), b(x) AS (VALUES (1),(2))
		SELECT a.x,a.y FROM a JOIN b ON a.x=b.x
		UNION SELECT a.x,a.y FROM a JOIN b ON a.x=b.x
		UNION SELECT a.x,a.y FROM a JOIN b ON a.x=b.x`
	if got, want := run(t, joined, "1", 1), run(t, joined, "0", 0); len(got) != 2 || !slices.Equal(got, want) {
		t.Fatalf("shared union of joins %v, baseline %v", got, want)
	}
	for name, query := range map[string]string{
		"local limit": strings.Join([]string{one, "(" + two + " ORDER BY 1 LIMIT 1)", empty}, " UNION "),
		"local order": strings.Join([]string{one, "(" + two + " ORDER BY 1)", empty}, " UNION "),
		"union all":   one + " UNION ALL " + two + " UNION " + empty,
		"mixed types": one + " UNION " + strings.Replace(two, "BIGINT", "SMALLINT", 1) + " UNION " + empty,
	} {
		t.Run(name, func(t *testing.T) {
			if got, want := run(t, query, "1", 0), run(t, query, "0", 0); !slices.Equal(got, want) {
				t.Fatalf("fallback result %v, baseline %v", got, want)
			}
		})
	}
	// The over-budget root can still run an independently eligible subtree.
	wide := one + strings.Repeat(" UNION "+two, maxSharedUnionDistinctLeaves)
	ps, err := ParseScript(wide)
	if err != nil {
		t.Fatal(err)
	}
	e := &executor{cache: newExecCache()}
	plan, err := e.planSelect(context.Background(), ps[0].Stmt.(*SelectStmt), nil)
	if err != nil {
		t.Fatal(err)
	}
	if sharedUnionDistinctLeaves(plan) != nil {
		t.Fatal("flattened a tree beyond the branch limit")
	}
}
