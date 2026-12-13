// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"slices"
	"testing"
)

func TestPositionalFullJoinPairs(t *testing.T) {
	v := func(i int64) Value { return intValue(typeInt64, i) }
	date := func(i int64) Value { return intValue(typeDate, i) }
	null := nullValue(typeInt64)
	left := [][]Value{{v(4), date(1)}, {null, date(1)}, {v(4), date(1)}, {v(9), date(0)}}
	right := [][]Value{{v(7), date(0)}, {v(4), date(1)}, {v(4), date(2)}, {v(4), date(1)}, {null, date(1)}}
	cols := []positionalJoinColumn{{0, KindInt64}, {1, KindDate}}
	want := []positionalJoinPair{{0, 1}, {0, 3}, {1, -1}, {2, 1}, {2, 3}, {3, -1}, {-1, 0}, {-1, 2}, {-1, 4}}
	got, err := positionalFullJoinPairs(context.Background(), positionalRelation{rows: left}, positionalRelation{rows: right}, cols, cols, 20)
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("full pairs = %v, %v; want %v", got, err, want)
	}
	if got, err := positionalFullJoinPairs(context.Background(), positionalRelation{rows: left}, positionalRelation{rows: right}, cols, cols, 4); err != nil || got != nil {
		t.Fatalf("full pairs admitting excessive fanout = %v, %v", got, err)
	}
	right[0][0] = stringValue("7")
	if got, err := positionalFullJoinPairs(context.Background(), positionalRelation{rows: left}, positionalRelation{rows: right}, cols, cols, 20); err != nil || got != nil {
		t.Fatalf("full pairs admitting mixed keys = %v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := positionalFullJoinPairs(ctx, positionalRelation{rows: left}, positionalRelation{rows: right}, cols, cols, 20); err == nil {
		t.Fatal("cancelled full join succeeded")
	}
}

func TestSQLPositionalGroupWindowFullJoin(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 with verified Redis Software and the Arrow module")
	}
	// Exercise the generic positional SELECT and JOIN independently of
	// the higher-priority ordered prefix window.
	t.Setenv("REDIS_ORDERED_PREFIX_WINDOW_LIMIT", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_positional_dates:ds,day,month_seq;public.it_positional_web:ds,item,price;public.it_positional_store:ds,item,price")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, tab := range []string{"it_positional_dates", "it_positional_web", "it_positional_store"} {
		h.exec("DROP TABLE IF EXISTS " + tab)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + tab) })
	}
	h.exec(`CREATE TABLE it_positional_dates AS
		SELECT ds, DATE '2001-01-01' + CAST(ds-1 AS INTEGER) AS day, CASE WHEN ds<=4 THEN 1200 ELSE 1212 END AS month_seq
		FROM generate_series(1,12000) d(ds)`)
	h.exec(`CREATE TABLE it_positional_web AS
		SELECT ds, item, CAST(CASE WHEN ds=1 THEN 5 ELSE 1 END AS DECIMAL(12,2)) AS price
		FROM generate_series(1,1200) g(item) CROSS JOIN (VALUES (1),(3),(5),(6),(7),(8),(9),(10)) v(ds)`)
	h.exec(`CREATE TABLE it_positional_store AS
		SELECT ds, item, CAST(CASE WHEN ds=2 THEN 1 WHEN ds=3 THEN 2 ELSE 3 END AS DECIMAL(12,2)) AS price
		FROM generate_series(1,1200) g(item) CROSS JOIN (VALUES (2),(3),(4),(5),(6),(7),(8),(9)) v(ds)`)
	const sql = `WITH web_orders AS (
		SELECT w.item, d.day, SUM(SUM(w.price)) OVER
			(PARTITION BY w.item ORDER BY d.day ROWS UNBOUNDED PRECEDING) AS sales
		FROM it_positional_web w, it_positional_dates d
		WHERE w.ds=d.ds AND d.month_seq BETWEEN 1200 AND 1211 AND w.item IS NOT NULL
		GROUP BY w.item,d.day
	), store_orders AS (
		SELECT s.item, d.day, SUM(SUM(s.price)) OVER
			(PARTITION BY s.item ORDER BY d.day ROWS UNBOUNDED PRECEDING) AS sales
		FROM it_positional_store s, it_positional_dates d
		WHERE s.ds=d.ds AND d.month_seq BETWEEN 1200 AND 1211 AND s.item IS NOT NULL
		GROUP BY s.item,d.day
	)
	SELECT item, day, web_best, store_best FROM (
		SELECT item, day,
			MAX(web_sales) OVER (PARTITION BY item ORDER BY day ROWS UNBOUNDED PRECEDING) AS web_best,
			MAX(store_sales) OVER (PARTITION BY item ORDER BY day ROWS UNBOUNDED PRECEDING) AS store_best
		FROM (
			SELECT CASE WHEN w.item IS NOT NULL THEN w.item ELSE s.item END AS item,
				CASE WHEN w.day IS NOT NULL THEN w.day ELSE s.day END AS day,
				w.sales AS web_sales, s.sales AS store_sales
			FROM web_orders w FULL OUTER JOIN store_orders s ON w.item=s.item AND w.day=s.day
		) merged_orders
	) windows
	WHERE web_best > store_best
	ORDER BY item NULLS FIRST, day NULLS FIRST
	LIMIT 5`
	want := []string{
		"1|2001-01-02|5.00|1.00", "1|2001-01-03|6.00|3.00",
		"2|2001-01-02|5.00|1.00", "2|2001-01-03|6.00|3.00",
		"3|2001-01-02|5.00|1.00",
	}
	for _, mode := range []struct {
		selectRead, joinRead string
		selectRows, joinRows int64
	}{{"0", "0", 0, 0}, {"1", "0", 7200, 0}, {"0", "1", 0, 4800}, {"1", "1", 7200, 4800}} {
		t.Setenv("REDIS_POSITIONAL_SELECT", mode.selectRead)
		t.Setenv("REDIS_POSITIONAL_FULL_JOIN", mode.joinRead)
		h.expectRows(sql, want...)
		metrics := projectedJoinMetrics(t, h, sql)
		if metrics["positional_select_rows"] != mode.selectRows || metrics["positional_full_join_rows"] != mode.joinRows ||
			metrics["managed_window_join_groups"] != 6000 {
			t.Fatalf("controls select=%s, join=%s: select rows=%d, join rows=%d, pre-window groups=%d",
				mode.selectRead, mode.joinRead, metrics["positional_select_rows"], metrics["positional_full_join_rows"],
				metrics["managed_window_join_groups"])
		}
	}
}
