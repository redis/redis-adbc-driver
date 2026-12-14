// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"runtime"
	"slices"
	"testing"
	"time"
)

// This opt-in synthetic control can be copied unchanged into an older driver
// checkout. Create once with SETUP=1, then reuse it for both revisions on the
// same dedicated Software endpoint. The raw-smaller input is the worse build.
func TestArrowFilteredBuildTiming(t *testing.T) {
	if os.Getenv("REDIS_ARROW_FILTERED_BUILD_TIMING") != "1" {
		t.Skip("set REDIS_ARROW_FILTERED_BUILD_TIMING=1 on a dedicated verified Redis Software fixture")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN_PRUNING", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_filtered_timing_sales:date_sk,item,price;public.it_filtered_timing_dates:date_sk,day,month_seq")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	if os.Getenv("REDIS_ARROW_FILTERED_BUILD_TIMING_SETUP") == "1" {
		for _, table := range []string{"it_filtered_timing_sales", "it_filtered_timing_dates"} {
			h.exec("DROP TABLE IF EXISTS " + table)
		}
		h.exec(`CREATE TABLE it_filtered_timing_dates AS
			SELECT date_sk, DATE '2001-01-01' + CAST(date_sk-1 AS INTEGER) AS day,
				CASE WHEN date_sk<=2 THEN 1200 ELSE 1212 END AS month_seq
			FROM GENERATE_SERIES(1,12000) AS d(date_sk)`)
		h.exec(`CREATE TABLE it_filtered_timing_sales AS
			SELECT date_sk,item,
				CAST(CASE WHEN item=1200 AND date_sk=2 THEN NULL
				          WHEN item=1 AND date_sk=2 THEN -5
				          ELSE date_sk END AS DECIMAL(15,2)) AS price
			FROM GENERATE_SERIES(1,1200) AS s(item) CROSS JOIN GENERATE_SERIES(1,8) AS d(date_sk)`)
	}
	if os.Getenv("REDIS_ARROW_FILTERED_BUILD_TIMING_CLEANUP") == "1" {
		t.Cleanup(func() {
			for _, table := range []string{"it_filtered_timing_sales", "it_filtered_timing_dates"} {
				h.exec("DROP TABLE IF EXISTS " + table)
			}
		})
	}
	// Check a reused fixture outside timing. Each measured result also
	// validates the expected sum, including negative and NULL operands.
	h.expectRows("SELECT COUNT(*) FROM it_filtered_timing_sales", "9600")
	h.expectRows("SELECT COUNT(*) FROM it_filtered_timing_dates", "12000")
	if t.Failed() {
		t.Fatal("invalid synthetic fixture")
	}
	const query = `SELECT SUM(s.price) FROM it_filtered_timing_sales s,it_filtered_timing_dates d
		WHERE s.date_sk=d.date_sk AND d.month_seq BETWEEN 1200 AND 1211`
	run := func() int64 {
		started := time.Now()
		rows, _ := h.query(query) // ExecuteQuery, full fetch, Err and Release.
		elapsed := time.Since(started).Nanoseconds()
		if len(rows) != 1 || rows[0] != "3591.00" {
			t.Fatalf("invalid synthetic result: %q", rows)
		}
		return elapsed
	}
	warmup := run()
	timings := make([]int64, 7)
	for i := range timings {
		timings[i] = run()
	}
	ordered := slices.Clone(timings)
	slices.Sort(ordered)
	queryHash := sha256.Sum256([]byte(query))
	encoded, err := json.Marshal(map[string]any{
		"workload": "synthetic_filtered_build_scalar", "result": "3591.00",
		"label":        os.Getenv("REDIS_ARROW_FILTERED_BUILD_TIMING_LABEL"),
		"query_sha256": hex.EncodeToString(queryHash[:]), "rows_sales": 9600, "rows_dates": 12000,
		"query_workers": 1, "warmup_ns": warmup, "timings_ns": timings, "median_ns": ordered[len(ordered)/2],
		"metrics":   projectedJoinMetrics(t, h, query),
		"client_os": runtime.GOOS, "client_arch": runtime.GOARCH, "go_version": runtime.Version(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("FILTERED_BUILD_TIMING %s", encoded)
}
