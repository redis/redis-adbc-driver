// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestRepeatedRollupFactProbeChoice(t *testing.T) {
	t.Setenv("REDIS_ARROW_PLAN_COST", "0")
	const sql = `WITH f(d,i,amount) AS (VALUES (1,1,CAST(2 AS DECIMAL(7,2)))),
		d(k,month_id) AS (VALUES (1,1200)), i(k,region,county) AS (VALUES (1,'R','C'))
		SELECT SUM(f.amount), i.region, i.county, GROUPING(i.region,i.county),
		RANK() OVER (ORDER BY SUM(f.amount) DESC)
		FROM d, f, i WHERE f.d=d.k AND f.i=i.k AND d.month_id BETWEEN 1200 AND 1200+11
		GROUP BY ROLLUP(i.region,i.county)`
	for _, tc := range []struct {
		name, query string
		gate        bool
		dateRows    int64
		wantFact    bool
	}{
		{"ordinary largest probe", sql, false, 200, false},
		{"measure-owning center is not first in SQL", sql, true, 200, true},
		{"cycle retains ordinary cost", strings.Replace(sql, "f.i=i.k", "f.i=i.k AND i.k=d.k", 1), true, 200, false},
		{"dimension measure isn't the star center", strings.ReplaceAll(sql, "SUM(f.amount)", "SUM(d.k)"), true, 200, false},
		{"over-budget dimensions retain ordinary cost", sql, true, arrowTableJoinBuildRows + 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, p := deferredTestPlan(t, tc.query)
			gp := p.grouping
			plan := gp.setPlan(gp.sets[0], nil)
			jp := gp.base.meta.join
			for j, rows := range []int64{tc.dateRows, 74, 2} {
				table := jp.items[j].base
				table.SnapshotRows = &rows
				table.SnapshotArrow = &arrowSegmentProjection{Pages: []arrowSegmentBounds{{Rows: 1}},
					Scales: map[string]int32{}, Strings: map[string]bool{}}
				for _, col := range table.Columns {
					if col.Type.Kind == KindString {
						table.SnapshotArrow.Strings[col.field()] = true
					} else {
						table.SnapshotArrow.Scales[col.field()] = col.Type.Scale
					}
				}
			}
			ctx := context.WithValue(t.Context(), projectedRollupStatesKey{}, &projectedRollupStates{plan: plan, factProbe: tc.gate})
			env := e.newEnv(ctx, plan.meta.types(), nil)
			_, _, choice, ok := bindArrowMultiJoinOptions(plan, wherePlan{residual: gp.base.sel.Where},
				[]*Func{gp.aggs[0].fn}, env, true, true, true)
			if !ok || choice.rollupFactProbe != tc.wantFact || (choice.order[0] == 1) != tc.wantFact {
				t.Fatalf("unexpected native probe choice: %+v, bound %v, want fact-first %v", choice, ok, tc.wantFact)
			}
		})
	}
}

func TestRepeatedRollupFactProbeLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_PREFIX_ROLLUP_FACT_PROBE_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with native Arrow joins")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_roll_fact_f:d,i,amount;public.it_roll_fact_d:k,month_id;public.it_roll_fact_i:k,region,county")
	t.Setenv("REDIS_ARROW_PREFIX_ROLLUP_SHARE_REPEATED_SUM", "1")
	t.Setenv("REDIS_ARROW_PLAN_COST", "0")
	tables := []string{"it_roll_fact_f", "it_roll_fact_d", "it_roll_fact_i"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_roll_fact_f AS
		SELECT CAST(d AS BIGINT) AS d,CAST(i AS BIGINT) AS i,CAST(amount AS DECIMAL(7,2)) AS amount FROM (
			SELECT 1 AS d,1 AS i,2 AS amount FROM generate_series(1,70) AS g(n)
			UNION ALL SELECT 1,1,NULL UNION ALL SELECT NULL,1,90
			UNION ALL SELECT 1,NULL,90 UNION ALL SELECT 2,1,90) v`)
	h.exec(`CREATE TABLE it_roll_fact_d AS SELECT CAST(k AS BIGINT) AS k,month_id FROM (
		SELECT n AS k,CASE WHEN n=1 THEN 1200 ELSE 999 END AS month_id
		FROM generate_series(1,80) AS g(n) UNION ALL SELECT 1,1200) v`)
	h.exec(`CREATE TABLE it_roll_fact_i AS SELECT CAST(k AS BIGINT) AS k,region,county
		FROM (VALUES (1,'R','C'),(1,'R','C'),(2,'S','D')) v(k,region,county)`)
	const query = `SELECT i.region,i.county,GROUPING(i.region,i.county) AS mask,
		SUM(f.amount), RANK() OVER (ORDER BY SUM(f.amount) DESC)
		FROM it_roll_fact_d d,it_roll_fact_f f,it_roll_fact_i i
		WHERE f.d=d.k AND f.i=i.k AND d.month_id BETWEEN 1200 AND 1200+11
		GROUP BY ROLLUP(i.region,i.county) ORDER BY mask,i.region,i.county`
	for _, mode := range []string{"0", "1"} {
		t.Setenv(projectedRepeatedRollupFactProbeOption, mode)
		h.expectRows(query, "R|C|0|560.00|1", "R|NULL|1|560.00|1", "NULL|NULL|3|560.00|1")
		m := projectedJoinMetrics(t, h, query)
		if mode == "1" && (m["managed_repeated_prefix_fact_probe_plans"] != 1 ||
			m["managed_repeated_prefix_rollups"] != 1 || m["managed_repeated_prefix_rollup_groups"] != 1) ||
			mode == "0" && m["managed_repeated_prefix_fact_probe_plans"] != 0 {
			t.Fatalf("mode %s: incorrect native rollup counters: %v", mode, m)
		}
	}
}
