// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestOrderedPrefixPartitionsRespectNullOrder(t *testing.T) {
	p := orderedPrefixWindow{
		rows:      [][]Value{{intValue(typeInt64, 1), nullValue(typeDate)}},
		partition: 0, order: 1, partitionType: typeInt64, orderType: typeDate,
		windowOrder: planOrder{},
	}
	parts, _, err := p.partitions(context.Background(), planOrder{nullsFirst: true})
	if err != nil || parts != nil {
		t.Fatalf("different order for NULL date admitted: %v, %v", parts, err)
	}
	parts, _, err = p.partitions(context.Background(), planOrder{})
	if err != nil || len(parts) != 1 {
		t.Fatalf("matching NULL order refused: %v, %v", parts, err)
	}
}

func TestSQLOrderedPrefixWindowLimit(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 with verified Redis Software and the Arrow module")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_ordered_prefix_dates:ds,day,month_seq;public.it_ordered_prefix_web:ds,item,price;public.it_ordered_prefix_store:ds,item,price")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, tab := range []string{"it_ordered_prefix_dates", "it_ordered_prefix_web", "it_ordered_prefix_store"} {
		h.exec("DROP TABLE IF EXISTS " + tab)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + tab) })
	}
	h.exec(`CREATE TABLE it_ordered_prefix_dates AS
		SELECT ds, DATE '2001-01-01' + CAST(ds-1 AS INTEGER) AS day, CASE WHEN ds<=4 THEN 1200 ELSE 1212 END AS month_seq
		FROM generate_series(1,12000) d(ds)`)
	h.exec(`CREATE TABLE it_ordered_prefix_web AS
		SELECT ds, item, CAST(CASE WHEN ds=1 THEN 5 ELSE 1 END AS DECIMAL(12,2)) AS price
		FROM generate_series(1,1200) g(item) CROSS JOIN (VALUES (1),(3),(5),(6),(7),(8),(9),(10)) v(ds)`)
	h.exec(`CREATE TABLE it_ordered_prefix_store AS
		SELECT ds, item, CAST(CASE WHEN ds=2 THEN 1 WHEN ds=3 THEN 2 ELSE 3 END AS DECIMAL(12,2)) AS price
		FROM generate_series(1,1200) g(item) CROSS JOIN (VALUES (2),(3),(4),(5),(6),(7),(8),(9)) v(ds)`)
	const sql = `WITH web_orders AS (
		SELECT w.item, d.day, SUM(SUM(w.price)) OVER
			(PARTITION BY w.item ORDER BY d.day ROWS UNBOUNDED PRECEDING) AS sales
		FROM it_ordered_prefix_web w, it_ordered_prefix_dates d
		WHERE w.ds=d.ds AND d.month_seq BETWEEN 1200 AND 1211 AND w.item IS NOT NULL
		GROUP BY w.item,d.day
	), store_orders AS (
		SELECT s.item, d.day, SUM(SUM(s.price)) OVER
			(PARTITION BY s.item ORDER BY d.day ROWS UNBOUNDED PRECEDING) AS sales
		FROM it_ordered_prefix_store s, it_ordered_prefix_dates d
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
	LIMIT 5 OFFSET 3`
	want := []string{
		"2|2001-01-03|6.00|3.00",
		"3|2001-01-02|5.00|1.00", "3|2001-01-03|6.00|3.00",
		"4|2001-01-02|5.00|1.00", "4|2001-01-03|6.00|3.00",
	}
	for _, mode := range []struct {
		prefix, view, armSums                       string
		input, examined, partitions, joined, summed int64
	}{
		{"0", "1", "1", 0, 0, 0, 0, 0},
		{"1", "0", "1", 4800, 15, 4, 0, 0},
		{"1", "1", "0", 4800, 15, 4, 4800, 0},
		{"1", "1", "1", 4800, 15, 4, 4800, 20},
	} {
		t.Setenv("REDIS_ORDERED_PREFIX_WINDOW_LIMIT", mode.prefix)
		t.Setenv("REDIS_ORDERED_PREFIX_FULL_JOIN", mode.view)
		t.Setenv("REDIS_ORDERED_PREFIX_ARM_SUMS", mode.armSums)
		h.expectRows(sql, want...)
		m := projectedJoinMetrics(t, h, sql)
		if m["ordered_prefix_input_rows"] != mode.input || m["ordered_prefix_evaluated_rows"] != mode.examined ||
			m["ordered_prefix_partitions"] != mode.partitions || m["managed_window_join_groups"] != 6000 ||
			m["ordered_prefix_full_join_rows"] != mode.joined || m["ordered_prefix_arm_sum_rows"] != mode.summed {
			t.Fatalf("gates %s/%s/%s: input=%d evaluated=%d partitions=%d pre-window groups=%d join view=%d arm sums=%d",
				mode.prefix, mode.view, mode.armSums, m["ordered_prefix_input_rows"], m["ordered_prefix_evaluated_rows"],
				m["ordered_prefix_partitions"], m["managed_window_join_groups"], m["ordered_prefix_full_join_rows"], m["ordered_prefix_arm_sum_rows"])
		}
	}
	// An expression that may fail on rows past the limit keeps the full
	// residual pass. This term fails on the last partition only.
	failing := strings.Replace(sql, "WHERE web_best > store_best",
		"WHERE web_best > store_best AND 1 / (item-1200) = 0", 1)
	projectionError := strings.Replace(sql, "w.sales AS web_sales",
		"w.sales + 1 / (w.item-1200) AS web_sales", 1)
	h.expectError(projectionError, "division by zero")
	residualError := strings.Replace(sql, "ON w.item=s.item AND w.day=s.day",
		"ON w.item=s.item AND w.day=s.day AND 1 / (w.item-1200) = 0", 1)
	h.expectError(residualError, "division by zero")
	armError := strings.Replace(sql, "SUM(SUM(w.price))",
		"SUM(SUM(w.price + 1 / (w.item-1200)))", 1)
	h.expectError(armError, "division by zero")
	h.expectError(failing, "division by zero")
}
