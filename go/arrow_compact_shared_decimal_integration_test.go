// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"os"
	"reflect"
	"testing"
)

func TestArrowCompactSharedDecimalGroups(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" || os.Getenv("REDIS_URI") == "" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 and REDIS_URI for a disposable Redis Software fixture")
	}
	t.Setenv("REDIS_ARROW_MANAGED_SEGMENTS", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "1")
	t.Setenv("REDIS_ARROW_REUSE_GROUPED_DERIVED", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION",
		"public.it_shared_decimal_fact:day_key,item_key,store_key,amount;public.it_shared_decimal_day:day_key,period")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	for _, table := range []string{"it_shared_decimal_fact", "it_shared_decimal_day"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_shared_decimal_day AS SELECT * FROM (VALUES (1,3),(2,3),(3,4)) d(day_key,period)")
	h.exec(`CREATE TABLE it_shared_decimal_fact AS SELECT
		CASE WHEN i<=2500 THEN 1 ELSE 2 END AS day_key,
		i%2500+1 AS item_key,
		CASE WHEN (i%2500+1)%3=0 THEN NULL ELSE 1 END AS store_key,
		CAST(CASE WHEN (i%2500+1)%29=0 THEN NULL ELSE i%37-17 END AS DECIMAL(9,2)) AS amount
		FROM generate_series(1,5000) AS ids(i)`)
	grouped := func(limit int) string {
		return fmt.Sprintf(`SELECT f.store_key,f.item_key,SUM(f.amount) revenue
			FROM it_shared_decimal_fact f,it_shared_decimal_day d
			WHERE f.day_key=d.day_key AND d.period=3 AND f.item_key<=%d
			GROUP BY f.store_key,f.item_key`, limit)
	}
	leaf := grouped(1605)
	q := "SELECT COUNT(*), COUNT(sc.revenue), SUM(sc.revenue) FROM (" + leaf + ") sa, (" +
		leaf + ") sc WHERE sa.item_key=sc.item_key"
	t.Setenv(compactSharedDecimalGroupsOption, "0")
	want, _ := h.query(q)
	if m := projectedJoinMetrics(t, h, q); m["compact_shared_decimal_plans"] != 0 || m["reused_grouped_derived"] != 1 {
		t.Fatalf("expected the existing shared derived route: %v", m)
	}
	t.Setenv(compactSharedDecimalGroupsOption, "1")
	got, _ := h.query(q)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("all groups including NULL keys, NULL sums and duplicated partials changed: %v versus %v", got, want)
	}
	if m := projectedJoinMetrics(t, h, q); m["compact_shared_decimal_plans"] != 1 ||
		m["compact_shared_decimal_groups"] != 1605 || m["reused_grouped_derived"] != 1 ||
		m["managed_table_join_plans"] != 1 || m["managed_join_driver_fixed_refusals"] != 0 {
		t.Fatalf("expected one complete native compact group result reused by both derived inputs: %v", m)
	}

	// Above the new private cap, the ordinary exact GROUP BY still runs.
	tooMany := "SELECT COUNT(*),COUNT(revenue),SUM(revenue) FROM (" + grouped(compactSharedDecimalGroupLimit+1) + ") sc"
	t.Setenv(compactSharedDecimalGroupsOption, "0")
	want, _ = h.query(tooMany)
	t.Setenv(compactSharedDecimalGroupsOption, "1")
	got, _ = h.query(tooMany)
	if m := projectedJoinMetrics(t, h, tooMany); m["compact_shared_decimal_plans"] != 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("budget fallback changed result: %v versus %v metrics %v", got, want, m)
	}
}
