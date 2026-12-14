// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"os"
	"testing"
)

func TestBindArrowDisjointGroupBranches(t *testing.T) {
	const statement = `WITH f(d,s,v) AS (VALUES (1,1,10),(2,1,4)),
		d(k,y,m) AS (VALUES (1,2000,6),(2,2001,1)), s(k) AS (VALUES (1))
		SELECT %s,SUM(f.v) FROM f JOIN d ON f.d=d.k JOIN s ON f.s=s.k
		WHERE (f.v>0) AND (%s) GROUP BY %s`
	for _, tc := range []struct {
		name, group, filter string
		want                int
	}{
		{"distinct years", "d.y", "d.y=2000 OR (d.y=2000-1 AND d.m=12) OR (d.y=2000+1 AND d.m=1)", 3},
		{"year missing from group", "d.m", "d.y=2000 OR (d.y=2001 AND d.m=1)", 0},
		{"overlapping years", "d.y", "d.y=2000 OR (d.y=2000 AND d.m=1)", 0},
		{"unbounded arm", "d.y", "d.y=2000 OR d.m=1", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, plan := deferredTestPlan(t, fmt.Sprintf(statement, tc.group, tc.filter, tc.group))
			env := e.newEnv(context.Background(), plan.meta.types(), nil)
			branches := bindArrowDisjointGroupBranches(plan, wherePlan{original: plan.sel.Where}, env)
			if len(branches) != tc.want {
				t.Fatalf("got %d arms, want %d", len(branches), tc.want)
			}
		})
	}
}

func TestArrowDisjointGroupBranches(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_disjoint_f:d,s,v;public.it_disjoint_d:k,y,m;public.it_disjoint_s:k,flag")
	for _, table := range []string{"it_disjoint_f", "it_disjoint_d", "it_disjoint_s"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_disjoint_f AS SELECT * FROM (VALUES
		(1,1,9),(1,1,4),(2,1,3),(3,1,7),(4,1,8),(NULL,1,10)) vals(d,s,v)`)
	h.exec(`CREATE TABLE it_disjoint_d AS SELECT * FROM (VALUES
		(1,2000,6),(1,2000,6),(2,2001,1),(3,2001,5),(4,NULL,1)) vals(k,y,m)`)
	h.exec(`CREATE TABLE it_disjoint_s AS SELECT * FROM (VALUES (1,1)) vals(k,flag)`)
	const query = `SELECT d.y,SUM(f.v),RANK() OVER (ORDER BY SUM(f.v))
		FROM it_disjoint_f f JOIN it_disjoint_d d ON f.d=d.k JOIN it_disjoint_s s ON f.s=s.k
		WHERE d.y=2000 OR (d.y=2000+1 AND d.m=1)
		GROUP BY d.y ORDER BY d.y`
	for _, enabled := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_DISJOINT_GROUP_BRANCHES", enabled)
		h.expectRows(query, "2000|26|2", "2001|3|1")
	}
	if m := projectedJoinMetrics(t, h, query); m["managed_disjoint_group_branches"] != 2 {
		t.Fatalf("expected two disjoint grouped branches: %v", m)
	}
}
