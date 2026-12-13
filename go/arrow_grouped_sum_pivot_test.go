// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"os"
	"testing"
)

func TestBindGroupedSumPivot(t *testing.T) {
	const statement = `WITH f(k,v) AS (VALUES (1,10),(2,4)),
		d(k,day) AS (VALUES (1,'Monday'::text),(2,'Tuesday'::text))
		SELECT f.k, SUM(CASE WHEN d.day='Monday' THEN f.v END), %s
		FROM f JOIN d ON f.k=d.k GROUP BY f.k`
	for _, tc := range []struct {
		name, sum string
		want      bool
	}{
		{"same measure", "SUM(CASE WHEN 'Tuesday'=d.day THEN f.v ELSE NULL END)", true},
		{"non-null else", "SUM(CASE WHEN d.day='Tuesday' THEN f.v ELSE 0 END)", false},
		{"different measure", "SUM(CASE WHEN d.day='Tuesday' THEN f.k END)", false},
		{"range", "SUM(CASE WHEN d.day>'Tuesday' THEN f.v END)", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, plan := deferredTestPlan(t, fmt.Sprintf(statement, tc.sum))
			pivot, got := bindGroupedSumPivot(plan, plan.aggregateCalls())
			if got != tc.want {
				t.Fatalf("admitted = %t, want %t", got, tc.want)
			}
			if got && (len(plan.sel.GroupBy) != 1 || len(pivot.plan.sel.GroupBy) != 2 || len(pivot.calls) != 2) {
				t.Fatalf("expected one added discriminator in a copied plan: %+v", pivot)
			}
		})
	}
}

func TestArrowGroupedSumPivot(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_pivot_f:k,d,v;public.it_pivot_d:d,day;public.it_pivot_s:k,store")
	for _, table := range []string{"it_pivot_f", "it_pivot_d", "it_pivot_s"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_pivot_f AS SELECT * FROM (VALUES
		(1,1,9),(1,1,4),(1,2,NULL),(2,3,7),(3,4,8)) vals(k,d,v)`)
	h.exec(`CREATE TABLE it_pivot_d AS SELECT * FROM (VALUES
		(1,'Monday'::text),(2,'Tuesday'::text),(3,'Other'::text),(4,NULL::text)) vals(d,day)`)
	h.exec(`CREATE TABLE it_pivot_s AS SELECT * FROM (VALUES
		(1,'A'::text),(2,'B'::text),(3,'C'::text)) vals(k,store)`)
	const query = `SELECT s.store, SUM(CASE WHEN d.day='Monday' THEN f.v END),
		SUM(CASE WHEN d.day='Tuesday' THEN f.v END)
		FROM it_pivot_f f JOIN it_pivot_d d ON f.d=d.d JOIN it_pivot_s s ON f.k=s.k
		GROUP BY s.store ORDER BY s.store`
	for _, enabled := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_GROUPED_SUM_PIVOT", enabled)
		h.expectRows(query, "A|13|NULL", "B|NULL|NULL", "C|NULL|NULL")
	}
	if m := projectedJoinMetrics(t, h, query); m["grouped_sum_pivots"] != 1 {
		t.Fatalf("expected one grouped SUM pivot: %v", m)
	}
}
