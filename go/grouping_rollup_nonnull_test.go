// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
)

const projectedNonNullRollupQuery = `SELECT l.region,l.county,GROUPING(l.region,l.county) mask,SUM(f.amount)
	FROM it_roll_nonnull_f f JOIN it_roll_nonnull_l l ON f.k=l.k
	WHERE l.region IS NOT NULL
	GROUP BY ROLLUP(l.region,l.county)
	ORDER BY mask,l.region NULLS FIRST,l.county NULLS FIRST`

const projectedNonNullRollupSources = `WITH
	it_roll_nonnull_f(k,amount) AS (VALUES (1,CAST(2 AS BIGINT))),
	it_roll_nonnull_l(k,region,county) AS (VALUES (1,'CA','East')) `

func TestBindProjectedNonNullRollup(t *testing.T) {
	for _, tc := range []struct {
		name, old, replacement string
		want                   bool
	}{
		{name: "deep key", want: true},
		{name: "second deep key", old: "WHERE l.region", replacement: "WHERE l.county", want: true},
		{name: "under OR", old: "l.region IS NOT NULL", replacement: "l.region IS NOT NULL OR f.k=1"},
		{name: "negative test", old: "IS NOT NULL", replacement: "IS NULL"},
		{name: "unrelated column", old: "WHERE l.region", replacement: "WHERE f.k"},
		{name: "computed group key", old: "ROLLUP(l.region,l.county)", replacement: "ROLLUP(l.region || '',l.county)"},
		{name: "computed aggregate input", old: "SUM(f.amount)", replacement: "SUM(COALESCE(f.amount,0))"},
		{name: "preserved right key", old: " JOIN ", replacement: " RIGHT JOIN "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sql := strings.Replace(projectedNonNullRollupQuery, tc.old, tc.replacement, 1)
			if tc.name == "computed group key" {
				sql = strings.Replace(sql, "SELECT l.region,l.county,GROUPING(l.region,l.county)",
					"SELECT l.region || '',l.county,GROUPING(l.region || '',l.county)", 1)
				sql = strings.Replace(sql, "ORDER BY mask,l.region", "ORDER BY mask,l.region || ''", 1)
			}
			_, plan := deferredTestPlan(t, projectedNonNullRollupSources+sql)
			where := plan.grouping.base.sel.Where
			private, key, ok := bindProjectedRollupNonNull(context.Background(), plan.grouping, wherePlan{residual: where})
			if ok != tc.want || ok && (private.residual != nil || !exprEqual(plan.grouping.base.sel.Where, where) ||
				(tc.name == "second deep key") != (key == 1)) {
				t.Fatalf("unexpected NULL exclusion: key=%d, accepted=%v, predicate=%+v", key, ok, private)
			}
		})
	}
}

func TestBindProjectedNonNullRollupRepeatedSum(t *testing.T) {
	const measure = "SUM(f.amount)"
	const rank = "RANK() OVER (ORDER BY SUM(f.amount) DESC)"
	query := strings.Replace(projectedNonNullRollupQuery, measure, measure+", "+rank, 1)
	_, plan := deferredTestPlan(t, projectedNonNullRollupSources+query)
	gp := plan.grouping
	if len(gp.aggs) != 2 {
		t.Fatalf("expected separate output and window sums, got %d", len(gp.aggs))
	}
	wp := wherePlan{residual: gp.base.sel.Where}
	t.Setenv("REDIS_ARROW_PREFIX_ROLLUP_REUSE_SUM", "0")
	if _, _, ok := bindProjectedRollupNonNull(context.Background(), gp, wp); ok {
		t.Fatal("repeated sums should require the shared route")
	}
	t.Setenv("REDIS_ARROW_PREFIX_ROLLUP_REUSE_SUM", "1")
	if _, _, ok := bindProjectedRollupNonNull(context.Background(), gp, wp); !ok {
		t.Fatal("equivalent output and window sums should share a state")
	}
	query = strings.Replace(query, rank, "RANK() OVER (ORDER BY SUM(f.k) DESC)", 1)
	_, plan = deferredTestPlan(t, projectedNonNullRollupSources+query)
	gp = plan.grouping
	if _, _, ok := bindProjectedRollupNonNull(context.Background(), gp, wherePlan{residual: gp.base.sel.Where}); ok {
		t.Fatal("different input columns must retain separate accumulators")
	}
}

func TestBindProjectedRepeatedRollupSum(t *testing.T) {
	query := strings.Replace(projectedNonNullRollupQuery, "WHERE l.region IS NOT NULL", "WHERE f.k >= 0", 1)
	query = strings.Replace(query, "SUM(f.amount)", "SUM(f.amount), RANK() OVER (ORDER BY SUM(f.amount) DESC)", 1)
	for _, tc := range []struct {
		sql  string
		want bool
	}{
		{query, true},
		{strings.Replace(query, "ORDER BY SUM(f.amount)", "ORDER BY SUM(f.k)", 1), false},
		{strings.Replace(query, "ORDER BY SUM(f.amount)", "ORDER BY SUM(DISTINCT f.amount)", 1), false},
		{strings.Replace(query, " JOIN ", " LEFT JOIN ", 1), false},
	} {
		_, plan := deferredTestPlan(t, projectedNonNullRollupSources+tc.sql)
		gp := plan.grouping
		if len(gp.aggs) != 2 {
			t.Fatalf("expected separate output and window sums, got %d", len(gp.aggs))
		}
		if got := canShareProjectedRollupSum(gp, wherePlan{residual: gp.base.sel.Where}); got != tc.want {
			t.Fatalf("shared projected SUM admission %v, want %v for %s", got, tc.want, tc.sql)
		}
	}
}

func TestProjectedNonNullRollupSkipsBeforeFinalizing(t *testing.T) {
	e, plan := deferredTestPlan(t, projectedNonNullRollupSources+projectedNonNullRollupQuery)
	gp := plan.grouping
	// Force a checked final conversion so the artificial oversized
	// discarded state would fail if it reached the ordinary finisher.
	gp.aggs[0].typ = typeInt64
	makeGroup := func(region, county string, amounts ...int64) *arrowFixedGroupState {
		keys := []string{region, county}
		rep := make(map[string]Value)
		for i, slot := range gp.slots {
			value := nullValue(slot.typ)
			if keys[i] != "" {
				value = stringValue(keys[i])
				value.T = slot.typ
			}
			rep[slot.name] = value
		}
		sum := newAccumulator(gp.aggs[0].fn)
		for _, n := range amounts {
			sum.add(intValue(typeInt64, n))
		}
		return &arrowFixedGroupState{rep: rep, accs: []*accumulator{sum}}
	}
	dropped := makeGroup("", "East", math.MaxInt64, 1)
	env := e.newEnv(t.Context(), gp.base.meta.types(), nil)
	if _, err := dropped.accs[0].result(env, typeInt64); sqlState(err) != stateNumericRange {
		t.Fatalf("expected overflow if the discarded leaf is finalized: %v", err)
	}
	partials := []*arrowFixedGroupState{dropped, makeGroup("CA", "East", 2, 3),
		makeGroup("CA", "", 2), makeGroup("NY", "East")}
	groups, n, ok, err := projectedSharedRollupGroups(t.Context(), gp, partials, 0)
	if !ok || err != nil || len(groups) != 3 || n != 1 {
		t.Fatalf("bad retained leaf states: %v %v %v %v", len(groups), n, ok, err)
	}
	result, err := finishPrefixRollup(t.Context(), gp, env, groups)
	if err != nil || len(result) != 6 {
		t.Fatalf("unexpected rollup outputs: %v %v", result, err)
	}
	var sums []string
	var nulls int
	for _, row := range result {
		v := row[gp.aggs[0].name]
		if v.Null {
			nulls++
		} else {
			sums = append(sums, v.Text())
		}
	}
	slices.Sort(sums)
	if nulls != 2 || !slices.Equal(sums, []string{"2", "5", "7", "7"}) {
		t.Fatalf("incorrect leaf, prefix or grand sums: %v (%d NULL)", sums, nulls)
	}
	groups, n, ok, err = projectedSharedRollupGroups(t.Context(), gp, partials[:1], 0)
	if !ok || err != nil || len(groups) != 0 || n != 1 {
		t.Fatalf("bad empty retained groups: %v %v %v %v", len(groups), n, ok, err)
	}
	result, err = finishPrefixRollup(t.Context(), gp, env, groups)
	if err != nil || len(result) != 1 || !result[0][gp.aggs[0].name].Null {
		t.Fatalf("empty grand sum must be NULL: %v %v", result, err)
	}
	delete(partials[1].rep, gp.slots[0].name)
	if groups, _, used, err := projectedSharedRollupGroups(t.Context(), gp, partials, 0); groups != nil || used || err != nil {
		t.Fatalf("missing projected key must decline: %v %v %v", groups, used, err)
	}
}

func TestProjectedNonNullRollupLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_PREFIX_ROLLUP_EXCLUDE_NULL_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with native Arrow joins")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_roll_nonnull_f:k,amount;public.it_roll_nonnull_l:k,region,county")
	tables := []string{"it_roll_nonnull_f", "it_roll_nonnull_l"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_roll_nonnull_f AS SELECT k,CAST(amount AS DECIMAL(7,2)) AS amount
		FROM (VALUES (1,5),(1,2),(2,NULL),(3,90),(4,2),(5,4)) v(k,amount)`)
	h.exec(`CREATE TABLE it_roll_nonnull_l AS SELECT * FROM (VALUES
		(1,'CA','East'),(2,'NY','East'),(3,NULL,'East'),(4,'CA',NULL),
		(5,'CA','East'),(5,'CA','East')) v(k,region,county)`)
	empty := strings.Replace(projectedNonNullRollupQuery, "l.region IS NOT NULL", "l.region IS NOT NULL AND f.k=3", 1)
	unproved := strings.Replace(projectedNonNullRollupQuery, "l.region IS NOT NULL", "l.region IS NOT NULL OR f.k=3", 1)
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_PREFIX_ROLLUP_EXCLUDE_NULL_KEY", mode)
		h.expectRows(projectedNonNullRollupQuery, "CA|NULL|0|2.00", "CA|East|0|15.00",
			"NY|East|0|NULL", "CA|NULL|1|17.00", "NY|NULL|1|NULL", "NULL|NULL|3|17.00")
		h.expectRows(empty, "NULL|NULL|3|NULL")
		h.expectRows(unproved, "NULL|East|0|90.00", "CA|NULL|0|2.00", "CA|East|0|15.00",
			"NY|East|0|NULL", "NULL|NULL|1|90.00", "CA|NULL|1|17.00", "NY|NULL|1|NULL", "NULL|NULL|3|107.00")
		m := projectedJoinMetrics(t, h, projectedNonNullRollupQuery)
		if mode == "1" && (m["managed_nonnull_prefix_rollups"] != 1 ||
			m["managed_nonnull_prefix_rollup_excluded_groups"] != 1) ||
			mode == "0" && m["managed_nonnull_prefix_rollups"] != 0 {
			t.Fatalf("mode %s: unexpected native rollup receipt: %v", mode, m)
		}
		if m := projectedJoinMetrics(t, h, unproved); m["managed_nonnull_prefix_rollups"] != 0 {
			t.Fatalf("OR predicate cannot justify moving the NULL check: %v", m)
		}
	}
	repeated := strings.Replace(projectedNonNullRollupQuery, "SUM(f.amount)",
		"SUM(f.amount), RANK() OVER (ORDER BY SUM(f.amount) DESC)", 1)
	t.Setenv("REDIS_ARROW_PREFIX_ROLLUP_REUSE_SUM", "0")
	want, _ := h.query(repeated)
	if m := projectedJoinMetrics(t, h, repeated); m["managed_nonnull_prefix_rollups"] != 0 {
		t.Fatalf("control unexpectedly shared repeated sums: %v", m)
	}
	t.Setenv("REDIS_ARROW_PREFIX_ROLLUP_REUSE_SUM", "1")
	if got, _ := h.query(repeated); !slices.Equal(got, want) {
		t.Fatalf("window and output changed when they shared a sum: %v vs %v", got, want)
	}
	if m := projectedJoinMetrics(t, h, repeated); m["managed_nonnull_prefix_rollups"] != 1 ||
		m["managed_nonnull_prefix_rollup_excluded_groups"] != 1 {
		t.Fatalf("expected one shared sum plan that excludes the NULL group: %v", m)
	}

	unfiltered := strings.Replace(repeated, "WHERE l.region IS NOT NULL", "WHERE f.k >= 0", 1)
	t.Setenv("REDIS_ARROW_PREFIX_ROLLUP_SHARE_REPEATED_SUM", "0")
	want, _ = h.query(unfiltered)
	if m := projectedJoinMetrics(t, h, unfiltered); m["managed_repeated_prefix_rollups"] != 0 {
		t.Fatalf("control unexpectedly shared repeated sums: %v", m)
	}
	t.Setenv("REDIS_ARROW_PREFIX_ROLLUP_SHARE_REPEATED_SUM", "1")
	if got, _ := h.query(unfiltered); !slices.Equal(got, want) {
		t.Fatalf("window, NULL-key rollups or repeated sums changed: %v vs %v", got, want)
	}
	if m := projectedJoinMetrics(t, h, unfiltered); m["managed_repeated_prefix_rollups"] != 1 ||
		m["managed_repeated_prefix_rollup_groups"] != 4 || m["managed_nonnull_prefix_rollups"] != 0 {
		t.Fatalf("expected one shared sum plan retaining all four deepest groups: %v", m)
	}
}
