// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"testing"
)

func TestArrowSegmentJoinFeedsRunningWindow(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 with REDIS_URI for an Arrow segment module database")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_windowjoin_sales:date_sk,item,price;public.it_windowjoin_dates:date_sk,day,month_seq")
	for _, table := range []string{"it_windowjoin_sales", "it_windowjoin_dates"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	// The date input has more rows than the fact input. Its month filter
	// excludes a whole page, making it the smaller build. Building on the
	// fact would exceed the module's per-key match limit.
	h.exec(`CREATE TABLE it_windowjoin_dates AS
		SELECT date_sk, DATE '2001-01-01' + CAST(date_sk-1 AS INTEGER) AS day,
			CASE WHEN date_sk<=2 THEN 1200 ELSE 1212 END AS month_seq
		FROM GENERATE_SERIES(1,12000) AS d(date_sk)`)
	h.exec(`CREATE TABLE it_windowjoin_sales AS
		SELECT date_sk, item,
			CAST(CASE WHEN item=1200 AND date_sk=2 THEN NULL
			          WHEN item=1 AND date_sk=2 THEN -5
			          ELSE date_sk END AS DECIMAL(15,2)) AS price
		FROM GENERATE_SERIES(1,1200) AS s(item) CROSS JOIN GENERATE_SERIES(1,8) AS d(date_sk)`)
	// Ordinary scalar aggregation needs the same filtered build choice as
	// the window below. The raw-smaller fact has 1,200 duplicates per key;
	// the page-pruned date input has one and fits the module join directly.
	const scalar = `SELECT SUM(s.price) FROM it_windowjoin_sales s,it_windowjoin_dates d
		WHERE s.date_sk=d.date_sk AND d.month_seq BETWEEN 1200 AND 1211`
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "0")
	h.expectRows(scalar, "3591.00")
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "1")
	h.expectRows(scalar, "3591.00")
	if m := projectedJoinMetrics(t, h, scalar); m["managed_table_join_plans"] != 1 ||
		m["managed_table_join_build_pruned_pages"] != 1 {
		t.Fatalf("expected scalar aggregate to use the filtered date build: %+v", m)
	}
	const sql = `WITH daily AS (
		SELECT s.item, d.day,
			SUM(SUM(s.price)) OVER (PARTITION BY s.item ORDER BY d.day ROWS UNBOUNDED PRECEDING) AS running
		FROM it_windowjoin_sales s, it_windowjoin_dates d
		WHERE s.date_sk=d.date_sk AND d.month_seq BETWEEN 1200 AND 1200+11 AND s.item IS NOT NULL
		GROUP BY s.item,d.day
	)
	SELECT item, day, running FROM daily WHERE item IN (1,1200) ORDER BY item,day`
	want := []string{
		"1|2001-01-01|1.00", "1|2001-01-02|-4.00",
		"1200|2001-01-01|1.00", "1200|2001-01-02|1.00",
	}
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "0")
	h.expectRows(sql, want...)
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "1")
	for _, mode := range []struct {
		gate string
		rows int64
	}{{"0", 0}, {"1", 2400}} {
		t.Setenv("REDIS_COMPACT_FIXED_WINDOW_SUM", mode.gate)
		h.expectRows(sql, want...)
		m := projectedJoinMetrics(t, h, sql)
		if m["managed_window_join_plans"] != 1 || m["managed_window_join_groups"] != 2400 ||
			m["managed_table_join_build_pruned_pages"] != 1 || m["compact_fixed_window_rows"] != mode.rows {
			t.Fatalf("gate %s: module groups %d, compact rows %d, pruned pages %d",
				mode.gate, m["managed_window_join_groups"], m["compact_fixed_window_rows"], m["managed_table_join_build_pruned_pages"])
		}
	}
}
