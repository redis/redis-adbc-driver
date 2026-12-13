// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestCTEUnionAllRestrictsSharedGroups(t *testing.T) {
	q := `WITH year_total AS (
		SELECT y, sum(n) AS total FROM (SELECT 2000 AS y, 5 AS n UNION ALL SELECT 2001, 8 UNION ALL SELECT 2001, 2) a GROUP BY y
		UNION ALL
		SELECT yr, sum(n) FROM (SELECT 2002 AS yr, 3 AS n UNION ALL SELECT 2002, 10 UNION ALL SELECT 2003, 4) b GROUP BY yr
	)
	SELECT a.y, a.total, b.y, b.total FROM year_total a, year_total b
	WHERE a.y = 2001 AND a.total > 5 AND b.y = 2001 + 1`
	if got, want := ctePushdownRowsRaw(t, q, true), ctePushdownRowsRaw(t, q, false); len(got) != 1 || !slices.Equal(got, want) {
		t.Fatalf("pushed %v, original %v", got, want)
	}
	parsed, err := ParseScript(q)
	if err != nil {
		t.Fatal(err)
	}
	sel := parsed[0].Stmt.(*SelectStmt)
	body := sel.With[0].Select
	ctx := context.Background()
	e := &executor{cache: newExecCache()}
	p, err := e.planSelect(ctx, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	pushes := ctePushdowns(sel)
	if len(pushes) != 2 || pushes[sel.From] == nil {
		t.Fatal("expected the two consumers to share one predicate")
	}
	// The actual consumer predicate combines a grouping key with an
	// aggregate comparison. Only the grouping key belongs in each branch.
	pred := pushes[sel.From].pred
	newBody, pushed := pushCTEUnionBranches(body, p, []string{"y", "total"}, p.columns(), []Expr{pred}, &evalEnv{ctx: ctx}, false)
	if !pushed || newBody.SetOp.Left.Where == nil || newBody.SetOp.Right.Where == nil || body.SetOp.Left.Where != nil {
		t.Fatal("expected independent, request-local predicates in both UNION ALL branches")
	}
}

func TestCTEDerivedUnionDistinctRestrictsSharedGroups(t *testing.T) {
	q := `WITH a(y,n) AS (VALUES (2000,99),(2001,5),(2001,7),(2002,4),(NULL,99)),
		b(yr,n) AS (VALUES (2001,5),(2002,4),(2002,6),(2003,100),(NULL,99)),
		c(yr,n) AS (VALUES (2001,7),(2002,4),(2002,7)),
		totals AS (
			SELECT y, sum(n) AS total FROM (
				SELECT y,n FROM a UNION SELECT yr,n FROM b UNION SELECT yr,n FROM c
			) sales GROUP BY y
		)
		SELECT prev.total, curr.total FROM totals prev, totals curr
		WHERE prev.y = 2001 AND curr.y = 2001 + 1`
	run := func(query, setting string, expectedPushes int64) {
		t.Helper()
		t.Setenv("REDIS_ARROW_CTE_DERIVED_UNION_DISTINCT", setting)
		ps, err := ParseScript(query)
		if err != nil {
			t.Fatal(err)
		}
		m := &arrowHashScanMetrics{}
		ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, m)
		e := &executor{cache: newExecCache()}
		p, err := e.planSelect(ctx, ps[0].Stmt.(*SelectStmt), nil)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := e.runSelect(ctx, p, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) != 1 || len(rows[0]) != 2 || rows[0][0].Text() != "12" || rows[0][1].Text() != "17" {
			t.Fatalf("expected distinct branch values to be summed once, got %v", rows)
		}
		if got := m.cteDerivedUnionDistinctPushes.Load(); got != expectedPushes {
			t.Fatalf("cte_derived_union_distinct_pushes = %d, want %d", got, expectedPushes)
		}
	}
	run(q, "0", 0)
	run(q, "1", 1)
	limited := strings.Replace(q, "UNION SELECT yr,n FROM c", "UNION SELECT yr,n FROM c LIMIT 100", 1)
	run(limited, "1", 0)
}
