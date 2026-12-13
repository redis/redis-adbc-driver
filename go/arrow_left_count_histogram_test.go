// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"maps"
	"os"
	"testing"
)

func TestProjectedCountHistogramSkipsUnrepresentedKeys(t *testing.T) {
	keys := &segmentSemiKeys{lo: -2, hi: 7, bits: []byte{0x15, 0x02}}
	right := map[int64]int64{-2: 1, -1: 3, 2: 0, 7: 1, 8: 2}
	got, err := projectedCountHistogram(context.Background(), keys, right)
	if want := map[int64]int64{0: 2, 1: 2}; err != nil || !maps.Equal(got, want) {
		t.Fatalf("histogram %v, error %v, want %v", got, err, want)
	}
}

func TestProjectedLeftCountHistogram(t *testing.T) {
	if os.Getenv("REDIS_ARROW_GROUPCOUNT_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_GROUPCOUNT_EXTERNAL_TEST=1 on Redis Software with KEYSET and GROUPCOUNT")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_left_hist_c:k,unused;public.it_left_hist_o:k,id,c:text")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	for _, table := range []string{"it_left_hist_c", "it_left_hist_o"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_left_hist_c (k BIGINT, unused INTEGER)")
	h.exec("CREATE TABLE it_left_hist_o (k BIGINT, id BIGINT, c VARCHAR)")
	h.exec("INSERT INTO it_left_hist_c VALUES (-5,1),(1,1),(4,1),(9,1)")
	h.exec(`INSERT INTO it_left_hist_o VALUES
		(1,10,'normal'),(1,11,'special pending requests'),(1,NULL,'normal'),
		(4,NULL,'normal'),(9,12,'normal'),(100,15,'normal'),(NULL,16,'normal')`)
	const sql = `SELECT counts.c_count, COUNT(*) AS customers FROM (
		SELECT c.k, COUNT(o.id)
		FROM it_left_hist_c c LEFT JOIN it_left_hist_o o
		  ON c.k=o.k AND o.c NOT LIKE '%special%requests%'
		GROUP BY c.k
	) counts(customer_key,c_count)
	GROUP BY counts.c_count ORDER BY counts.c_count`
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_PROJECTED_LEFT_HISTOGRAM", mode)
		h.expectRows(sql, "0|2", "1|2")
		if m := projectedJoinMetrics(t, h, sql); (m["projected_left_histogram_keys"] == 4) != (mode == "1") {
			t.Fatalf("unexpected histogram plan with mode %s: %v", mode, m)
		}
	}
	h.exec("DROP TABLE it_left_hist_c")
	h.exec("CREATE TABLE it_left_hist_c (k BIGINT, unused INTEGER)")
	h.exec("INSERT INTO it_left_hist_c VALUES (-5,1),(1,1),(4,1),(9,1),(1,2),(NULL,3)")
	h.expectRows(sql, "0|3", "1|1", "2|1")
	if m := projectedJoinMetrics(t, h, sql); m["projected_left_histogram_keys"] != 0 {
		t.Fatalf("expected regular scan for duplicate and NULL keys: %v", m)
	}
}
