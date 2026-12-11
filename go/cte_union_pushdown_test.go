// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"slices"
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
	newBody, pushed := pushCTEUnionBranches(body, p, []string{"y", "total"}, p.columns(), []Expr{pred}, &evalEnv{ctx: ctx})
	if !pushed || newBody.SetOp.Left.Where == nil || newBody.SetOp.Right.Where == nil || body.SetOp.Left.Where != nil {
		t.Fatal("expected independent, request-local predicates in both UNION ALL branches")
	}
}
