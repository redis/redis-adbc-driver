// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"os"
	"testing"
)

func TestSQLProjectedSnowflakeKeyCounts(t *testing.T) {
	if os.Getenv("REDIS_ARROW_SNOWFLAKE_KEY_COUNTS_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_SNOWFLAKE_KEY_COUNTS_EXTERNAL_TEST=1 on Redis Software with ARROW.SEGMENT.GROUPCOUNT")
	}
	withSnowflake(t, 1)
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_key_count_demo:k,flag")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "4",
	}))
	tables := []string{"it_key_count_sales", "it_key_count_demo", "it_key_count_other"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_key_count_sales AS
		SELECT x AS seq,CASE WHEN x%89=0 THEN NULL ELSE x%7211-3605 END AS k,x%12 AS other
		FROM generate_series(0,19999) g(x)`)
	h.exec(`CREATE TABLE it_key_count_demo AS
		SELECT CASE WHEN x%97=0 THEN NULL ELSE x%7211-3605 END AS k,
			CASE WHEN x%31=0 THEN NULL WHEN x%5=0 THEN 'Y' WHEN x%5=1 THEN 'Y ' ELSE 'N' END AS flag, 2 AS note
		FROM generate_series(0,15999) g(x)`)
	h.exec(`CREATE TABLE it_key_count_other AS SELECT x AS id FROM generate_series(0,11) g(x)`)
	const join = ` FROM it_key_count_sales f JOIN it_key_count_demo d ON f.k=d.k
		JOIN it_key_count_other o ON f.other=o.id WHERE d.flag='Y' AND d.k<=3400`
	const q = `SELECT COUNT(*),SUM(f.seq),SUM(d.k)` + join
	demo := map[int]int{}
	retained := 0
	for i := range 16000 {
		k := i%7211 - 3605
		if i%97 != 0 && i%31 != 0 && i%5 == 0 && k <= 3400 {
			demo[k]++
			retained++
		}
	}
	var count, sumSeq, sumKey int
	for i := range 20000 {
		if i%89 == 0 {
			continue
		}
		k := i%7211 - 3605
		n := demo[k]
		count += n
		sumSeq += i * n
		sumKey += k * n
	}
	want := fmt.Sprintf("%d|%d|%d", count, sumSeq, sumKey)
	t.Setenv("REDIS_ARROW_SNOWFLAKE_KEY_COUNTS", "0")
	h.expectRows(q, want)
	before := projectedJoinMetrics(t, h, q)
	t.Setenv("REDIS_ARROW_SNOWFLAKE_KEY_COUNTS", "1")
	h.expectRows(q, want)
	after := projectedJoinMetrics(t, h, q)
	if before["projected_snowflake_key_pages"] != 0 || after["projected_snowflake_key_pages"] == 0 ||
		after["projected_snowflake_key_rows"] != int64(retained) {
		t.Fatalf("expected exact key counts for %d retained rows: %v", retained, after)
	}
	text := `SELECT COUNT(*),SUM(LENGTH(d.flag))` + join
	h.expectRows(text, fmt.Sprintf("%d|%d", count, count))
	if m := projectedJoinMetrics(t, h, text); m["projected_snowflake_key_pages"] == 0 {
		t.Fatalf("the predicate's proved text value can be reconstructed: %v", m)
	}
	other := `SELECT COUNT(*),SUM(d.note)` + join
	h.expectRows(other, fmt.Sprintf("%d|%d", count, 2*count))
	if m := projectedJoinMetrics(t, h, other); m["projected_snowflake_key_pages"] != 0 {
		t.Fatalf("a second needed column must keep the ordinary dimension scan: %v", m)
	}
	t.Logf("module grouped %d rows across %d pages", retained, after["projected_snowflake_key_pages"])
}
