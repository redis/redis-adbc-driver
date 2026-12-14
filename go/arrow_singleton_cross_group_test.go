// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"os"
	"testing"
)

func TestBindArrowSingletonCrossGroup(t *testing.T) {
	const statement = `WITH f(k,v) AS (VALUES (1,10),(1,4)), c(k) AS (VALUES (1)),
		t(cap) AS (VALUES %s)
		SELECT c.k,SUM(f.v) FROM f,c,t
		WHERE f.k=c.k %s GROUP BY c.k HAVING %s`
	for _, tc := range []struct {
		name, rows, filter, having string
		want                       bool
	}{
		{"singleton MIN", "(6)", "", "SUM(f.v)>MIN(t.cap)", true},
		{"singleton MAX", "(20)", "", "SUM(f.v)>MAX(t.cap)/2", true},
		{"duplicate thresholds", "(6),(6)", "", "SUM(f.v)>MAX(t.cap)", false},
		{"dependent filter", "(6)", "AND f.v>t.cap", "SUM(f.v)>MAX(t.cap)", false},
		{"dependent SUM", "(6)", "", "SUM(f.v)>SUM(t.cap)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, plan := deferredTestPlan(t, fmt.Sprintf(statement, tc.rows, tc.filter, tc.having))
			lower, calls, constants, got := bindArrowSingletonCrossGroup(plan,
				wherePlan{residual: plan.sel.Where}, plan.aggregateCalls())
			if got != tc.want {
				t.Fatalf("admitted = %t, want %t", got, tc.want)
			}
			if got && (len(lower.meta.join.items) != 2 || len(plan.meta.join.items) != 3 ||
				len(calls) != 2 || calls[0].Name != "SUM" || calls[1].Name != "SUM" || len(constants) != 1) {
				t.Fatalf("did not lower only the constant aggregate: %v, %v", calls, constants)
			}
		})
	}
}

func TestArrowProjectedSingletonCrossGroup(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_singleton_f:k,v;public.it_singleton_c:k,flag")
	for _, table := range []string{"it_singleton_f", "it_singleton_c"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_singleton_f AS SELECT * FROM (VALUES
		(1,10),(1,5),(2,4),(NULL,100),(3,NULL)) vals(k,v)`)
	h.exec(`CREATE TABLE it_singleton_c AS SELECT * FROM (VALUES (1,1),(2,1),(3,1)) vals(k,flag)`)
	const query = `WITH threshold(cap) AS (VALUES (20))
		SELECT c.k,SUM(f.v) FROM it_singleton_f f,it_singleton_c c,threshold t
		WHERE f.k=c.k GROUP BY c.k HAVING SUM(f.v)>MAX(t.cap)/2 ORDER BY c.k`
	t.Setenv("REDIS_ARROW_SINGLETON_CROSS_GROUP", "0")
	h.expectRows(query, "1|15")
	t.Setenv("REDIS_ARROW_SINGLETON_CROSS_GROUP", "1")
	h.expectRows(query, "1|15")
	if metrics := projectedJoinMetrics(t, h, query); metrics["managed_singleton_cross_plans"] != 1 {
		t.Fatalf("expected one projected singleton cross aggregate: %v", metrics)
	}
}

func TestArrowExpandedSingletonGroups(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with projected TABLEJOIN V4")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_singleton_wide_f:k,v;public.it_singleton_wide_d:k,flag")
	for _, name := range []string{"it_singleton_wide_f", "it_singleton_wide_d"} {
		h.exec("DROP TABLE IF EXISTS " + name)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + name) })
	}
	h.exec(`CREATE TABLE it_singleton_wide_f AS SELECT k,10::BIGINT AS v FROM generate_series(1,2048) t(k)`)
	h.exec(`CREATE TABLE it_singleton_wide_d AS SELECT k,1::BIGINT AS flag FROM generate_series(1,2048) t(k)`)
	const query = `WITH threshold(cap) AS (VALUES (9)), grouped AS (
		SELECT d.k,SUM(f.v) FROM it_singleton_wide_f f,it_singleton_wide_d d,threshold t
		WHERE f.k=d.k GROUP BY d.k HAVING SUM(f.v)>MAX(t.cap)
	) SELECT COUNT(*) FROM grouped`
	t.Setenv("REDIS_ARROW_EXPANDED_SINGLETON_GROUPS", "0")
	h.expectRows(query, "2048")
	t.Setenv("REDIS_ARROW_EXPANDED_SINGLETON_GROUPS", "1")
	h.expectRows(query, "2048")
	metrics := projectedJoinMetrics(t, h, query)
	if metrics["managed_singleton_cross_plans"] != 1 || metrics["managed_v4_join_plans"] != 1 {
		t.Fatalf("expected one expanded native singleton aggregate: %v", metrics)
	}
}
