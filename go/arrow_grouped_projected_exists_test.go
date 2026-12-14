// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestArrowGroupedProjectedExists(t *testing.T) {
	if os.Getenv("REDIS_ARROW_KEY_WITNESS_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_KEY_WITNESS_EXTERNAL_TEST=1 on Redis Software with ARROW.SEGMENT.KEYWITNESS")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_group_exists_line:k,l,r;public.it_group_exists_order:d,k,priority:text;public.it_group_exists_small:k,l,r")
	t.Setenv("REDIS_ARROW_NATIVE_POSITIVE_EXISTS", "0")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, table := range []string{"it_group_exists_order", "it_group_exists_line", "it_group_exists_small"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_group_exists_order (k BIGINT, d DATE, priority VARCHAR)")
	h.exec("CREATE TABLE it_group_exists_line (k BIGINT, l DATE, r DATE)")
	h.exec(`INSERT INTO it_group_exists_order
		SELECT x, CASE WHEN x%3=0 THEN DATE '2000-04-01' ELSE DATE '2000-01-01' END,
		       CASE WHEN x%5=0 THEN NULL ELSE 'regular' END FROM generate_series(1,2400) s(x)
		UNION ALL SELECT x,DATE '2000-02-01','regular' FROM generate_series(1,2400) s(x) WHERE x%13=0
		UNION ALL SELECT NULL, DATE '2000-01-01', 'regular'`)
	h.exec(`INSERT INTO it_group_exists_line
		SELECT x, DATE '2000-01-02',
		       CASE WHEN x%11=0 THEN NULL WHEN x%2=0 THEN DATE '2000-01-03'
		       ELSE DATE '2000-01-02' END FROM generate_series(1,2399) s(x)
		UNION ALL SELECT x,DATE '2000-01-02',DATE '2000-01-03' FROM generate_series(1,2399) s(x) WHERE x%7=0
		UNION ALL SELECT NULL, DATE '2000-01-01', DATE '2000-01-02'`)
	const query = `SELECT o.priority, COUNT(*) FROM it_group_exists_order o
		WHERE o.d >= CAST('2000-01-01' AS date)
		  AND o.d < CAST('2000-04-01' AS date)
		  AND EXISTS (SELECT 1 FROM it_group_exists_line l WHERE l.k = o.k AND l.l < l.r)
		GROUP BY o.priority ORDER BY o.priority NULLS FIRST`
	regular, null := 0, 0
	for key := 1; key < 2400; key++ {
		if key%7 != 0 && (key%2 != 0 || key%11 == 0) {
			continue
		}
		if key%3 != 0 {
			if key%5 == 0 {
				null++
			} else {
				regular++
			}
		}
		if key%13 == 0 {
			regular++
		}
	}
	t.Setenv("REDIS_ARROW_GROUPED_PROJECTED_EXISTS", "0")
	h.expectRows(query, fmt.Sprintf("NULL|%d", null), fmt.Sprintf("regular|%d", regular))
	baseline := projectedJoinMetrics(t, h, query)
	t.Setenv("REDIS_ARROW_GROUPED_PROJECTED_EXISTS", "1")
	h.expectRows(query, fmt.Sprintf("NULL|%d", null), fmt.Sprintf("regular|%d", regular))
	candidate := projectedJoinMetrics(t, h, query)
	if baseline["segment_semijoin_witness_pages"] != 0 || candidate["segment_semijoin_witness_pages"] == 0 ||
		candidate["rows"] >= baseline["rows"] {
		t.Fatalf("grouped EXISTS did not reduce decoded rows: before=%v after=%v", baseline, candidate)
	}
	t.Logf("decoded %d to %d HASH rows with %d witness pages",
		baseline["rows"], candidate["rows"], candidate["segment_semijoin_witness_pages"])
	if os.Getenv("REDIS_ARROW_NATIVE_POSITIVE_EXISTS_EXTERNAL_TEST") == "1" {
		t.Setenv("REDIS_ARROW_NATIVE_POSITIVE_EXISTS", "1")
		h.expectRows(query, fmt.Sprintf("NULL|%d", null), fmt.Sprintf("regular|%d", regular))
		m := projectedJoinMetrics(t, h, query)
		if m["segment_native_positive_join_plans"] != 1 || m["segment_semijoin_witness_pages"] != 0 {
			t.Fatalf("expected native EXISTS with duplicate outer keys: %v", m)
		}
		if os.Getenv("REDIS_ARROW_NATIVE_POSITIVE_BOUNDED_SIZING_EXTERNAL_TEST") == "1" {
			t.Setenv(nativePositiveBoundedSizingOption, "1")
			t.Setenv(queryStartupObserverOption, "1")
			t.Setenv(nativePositiveJoinPhaseOption, "1")
			h.expectRows(query, fmt.Sprintf("NULL|%d", null), fmt.Sprintf("regular|%d", regular))
			fast := projectedJoinMetrics(t, h, query)
			if fast["segment_native_positive_join_plans"] != 1 || fast["segment_native_positive_sizing_samples"] != 1 ||
				fast["segment_native_positive_sizing_rows"] != semiJoinEagerRows+1 ||
				fast["segment_native_positive_sizing_plans"] != 1 || fast["segment_native_positive_sizing_count_calls"] != 0 {
				t.Fatalf("unexpected native sizing receipt: %v", fast)
			}

			h.exec("CREATE TABLE it_group_exists_small (k BIGINT, l DATE, r DATE)")
			h.exec("INSERT INTO it_group_exists_small VALUES (2, DATE '2000-01-01', DATE '2000-01-02'), (13, DATE '2000-01-01', DATE '2000-01-02')")
			small := strings.Replace(query, "it_group_exists_line", "it_group_exists_small", 1)
			h.expectRows(small, "regular|3")
			fallback := projectedJoinMetrics(t, h, small)
			if fallback["segment_native_positive_sizing_samples"] != 0 || fallback["segment_native_positive_sizing_plans"] != 0 {
				t.Fatalf("small inner relation must use ordinary sizing: %v", fallback)
			}
		}
	}
}
