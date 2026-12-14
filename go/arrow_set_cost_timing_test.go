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

	"github.com/apache/arrow-adbc/go/adbc"
)

// Run only against a dedicated Software fixture with QPF independently verified.
// The fact exceeds the build-row cap so both settings keep the same probe.
func TestArrowSetCostTiming(t *testing.T) {
	if os.Getenv("REDIS_ARROW_SET_COST_TIMING") != "1" {
		t.Skip("set REDIS_ARROW_SET_COST_TIMING=1 on a dedicated verified Redis Software fixture")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "1")
	t.Setenv("REDIS_ARROW_PLAN_COST", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_set_cost_f:k,amount;public.it_set_cost_a:k,city;public.it_set_cost_b:k,flag")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow", OptionStringQueryWorkers: "1"}))
	if os.Getenv("REDIS_ARROW_SET_COST_TIMING_SETUP") == "1" {
		for _, table := range []string{"it_set_cost_f", "it_set_cost_a", "it_set_cost_b"} {
			h.exec("DROP TABLE IF EXISTS " + table)
		}
		h.exec(`CREATE TABLE it_set_cost_f AS SELECT 1+MOD(i-1,2048) AS k, CASE WHEN i=1 THEN NULL WHEN i=2 THEN -5 ELSE 1 END AS amount FROM GENERATE_SERIES(1,524289) f(i)`)
		h.exec(`CREATE TABLE it_set_cost_a AS SELECT i AS k, CASE WHEN i=1 THEN 'rare' WHEN i=2 THEN 'cold' ELSE 'hot' END AS city FROM GENERATE_SERIES(1,2048) a(i)`)
		h.exec(`CREATE TABLE it_set_cost_b AS SELECT 1+MOD(i-1,2048) AS k, CASE WHEN i<=2048 THEN 1 ELSE 0 END AS flag FROM GENERATE_SERIES(1,4096) b(i)`)
	}
	if os.Getenv("REDIS_ARROW_SET_COST_TIMING_CLEANUP") == "1" {
		t.Cleanup(func() {
			for _, table := range []string{"it_set_cost_f", "it_set_cost_a", "it_set_cost_b"} {
				h.exec("DROP TABLE IF EXISTS " + table)
			}
		})
	}
	h.expectRows("SELECT COUNT(*) FROM it_set_cost_f", "524289")
	h.expectRows("SELECT COUNT(*) FROM it_set_cost_a", "2048")
	h.expectRows("SELECT COUNT(*) FROM it_set_cost_b", "4096")
	if t.Failed() {
		t.Fatal("invalid set-cost fixture")
	}
	const query = `SELECT COUNT(*), SUM(f.amount) FROM it_set_cost_f f JOIN it_set_cost_a a ON f.k=a.k JOIN it_set_cost_b b ON f.k=b.k WHERE a.city IN ('rare','cold','rare') AND b.flag=1`
	sum := sha256.Sum256([]byte(query))
	for round, setting := range []string{"0", "1", "1", "0", "0", "1", "1", "0"} {
		t.Setenv(arrowSetCostStatsOption, setting)
		run := func() int64 {
			started := time.Now()
			rows, _ := h.query(query)
			elapsed := time.Since(started).Nanoseconds()
			if len(rows) != 1 || rows[0] != "513|506" {
				t.Fatalf("unexpected fully fetched result %q", rows)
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
		// Diagnostics run separately from timing and are retained in the receipt.
		dir := t.TempDir()
		if err := h.conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, dir); err != nil {
			t.Fatal(err)
		}
		h.expectRows(query, "513|506")
		files := diagnosticsFiles(t, dir)
		if len(files) != 1 {
			t.Fatalf("want one diagnostics file got %d", len(files))
		}
		plan, _ := readDiagnostics(t, files[0])["plan"].(map[string]any)
		if err := h.conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, ""); err != nil {
			t.Fatal(err)
		}
		if plan["kind"] != "managed_arrow_multiway_join" {
			t.Fatalf("control did not use module join: %v", plan)
		}
		order, _ := plan["order"].([]any)
		want := []string{"f", "b", "a"}
		if setting == "1" {
			want = []string{"f", "a", "b"}
		}
		if len(order) != len(want) {
			t.Fatalf("unexpected order %v", order)
		}
		for i, name := range want {
			if order[i] != name {
				t.Fatalf("setting %s order %v want %v", setting, order, want)
			}
		}
		receipt := map[string]any{"workload": "synthetic_set_cost", "round": round, "setting": setting, "query_sha256": hex.EncodeToString(sum[:]), "result": "513|506", "rows": []int{524289, 2048, 4096}, "warmup_ns": warmup, "timings_ns": timings, "median_ns": ordered[len(ordered)/2], "plan": plan, "metrics": projectedJoinMetrics(t, h, query), "client_os": runtime.GOOS, "client_arch": runtime.GOARCH, "go_version": runtime.Version()}
		encoded, err := json.Marshal(receipt)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("SET_COST_TIMING %s", encoded)
	}
}
