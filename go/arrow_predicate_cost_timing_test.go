// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
)

// Run only on a dedicated Software fixture with active 4x QPF independently
// verified. Compile this test binary once; run default and isolated profiles
// against that identical binary. Module settings are controlled by the runner.
func TestArrowPredicateCostTiming(t *testing.T) {
	if os.Getenv("REDIS_ARROW_PREDICATE_COST_TIMING") != "1" {
		t.Skip("opt in on a dedicated verified Software fixture")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "1")
	t.Setenv("REDIS_ARROW_PLAN_COST", "1")
	t.Setenv(arrowPairCostStatsOption, "1")
	t.Setenv(arrowSetCostStatsOption, "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_pc_f:k,amount;public.it_pc_a:k,n,a,b;public.it_pc_b:k,flag")
	for _, option := range []string{arrowRangeCostStatsOption, arrowOrCostStatsOption, arrowSetPairCostStatsOption} {
		t.Setenv(option, "1")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow", OptionStringQueryWorkers: "1"}))
	for _, table := range []string{"it_pc_f", "it_pc_a", "it_pc_b"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_pc_f AS SELECT CASE WHEN i=524289 THEN NULL ELSE 1+MOD(i-1,2048) END AS k,
        CASE WHEN i=1 THEN NULL WHEN i=2 THEN -5 ELSE 1 END AS amount FROM GENERATE_SERIES(1,524289) f(i)`)
	for _, fixture := range []struct {
		name, option, aSelect, predicate, counter string
		bLimit, selected                          int
		offOrder, onOrder                         []string
	}{
		{"range", arrowRangeCostStatsOption,
			`CASE WHEN i=2048 THEN NULL WHEN i<=32 THEN 2 ELSE 0 END AS n,'hot' AS a,'hot' AS b`,
			"a.n>=1 AND a.n<=2", "range_cost_filters", 1024, 32, []string{"f", "b", "a"}, []string{"f", "a", "b"}},
		{"or", arrowOrCostStatsOption,
			`0 AS n,CASE WHEN i=2048 THEN NULL WHEN i<=32 THEN 'x' ELSE 'z' END AS a,
             CASE WHEN i=2048 THEN NULL WHEN i>=17 AND i<=48 THEN 'y' ELSE 'w' END AS b`,
			"(a.a='x' OR a.b='y')", "or_cost_filters", 1024, 48, []string{"f", "b", "a"}, []string{"f", "a", "b"}},
		{"set_pair", arrowSetPairCostStatsOption,
			`0 AS n,CASE WHEN i=2048 THEN NULL WHEN i<=1024 THEN 'x' ELSE 'z' END AS a,
             CASE WHEN i=2048 THEN NULL WHEN i<=1024 THEN 'y' ELSE 'w' END AS b`,
			"a.a IN ('x','missing','x') AND a.b IN ('y','missing')", "set_pair_cost_pairs", 640, 640, []string{"f", "a", "b"}, []string{"f", "b", "a"}},
	} {
		h.exec("DROP TABLE IF EXISTS it_pc_a")
		h.exec("DROP TABLE IF EXISTS it_pc_b")
		duplicate := "1,0,'x','y'"
		if fixture.name == "range" {
			duplicate = "1,2,'hot','hot'"
		}
		h.exec(`CREATE TABLE it_pc_a AS SELECT CASE WHEN i=2048 THEN NULL ELSE i END AS k,` + fixture.aSelect + ` FROM GENERATE_SERIES(1,2048) a(i) UNION ALL SELECT ` + duplicate)
		h.exec(fmt.Sprintf(`CREATE TABLE it_pc_b AS SELECT CASE WHEN i=2048 THEN NULL ELSE i END AS k,
            CASE WHEN i=2048 THEN NULL WHEN i<=%d THEN 1 ELSE 0 END AS flag FROM GENERATE_SERIES(1,2048) b(i)`, fixture.bLimit))
		h.expectRows("SELECT COUNT(*) FROM it_pc_f", "524289")
		h.expectRows("SELECT COUNT(*) FROM it_pc_a", "2049")
		h.expectRows("SELECT COUNT(*) FROM it_pc_b", "2048")
		if t.Failed() {
			t.Fatal("invalid dedicated predicate-cost fixture")
		}
		query := `SELECT COUNT(*),SUM(f.amount) FROM it_pc_f f JOIN it_pc_a a ON f.k=a.k JOIN it_pc_b b ON f.k=b.k WHERE ` + fixture.predicate + ` AND b.flag=1`
		digest := sha256.Sum256([]byte(query))
		count := fixture.selected*256 + 256          // An extra matching build row doubles key 1.
		want := fmt.Sprintf("%d|%d", count, count-8) // Two NULL contributions and the -5 measure.
		for round, setting := range []string{"0", "1", "1", "0", "0", "1", "1", "0"} {
			t.Setenv(fixture.option, setting)
			run := func() int64 {
				start := time.Now()
				rows, _ := h.query(query)
				elapsed := time.Since(start).Nanoseconds()
				if len(rows) != 1 || rows[0] != want {
					t.Fatalf("%s setting=%s fully fetched %q want %q", fixture.name, setting, rows, want)
				}
				return elapsed
			}
			warmup := run()
			samples := make([]int64, 7)
			for i := range samples {
				samples[i] = run()
			}
			sorted := slices.Clone(samples)
			slices.Sort(sorted)
			dir := t.TempDir()
			options := h.conn.(adbc.GetSetOptionsWithContext)
			if err := options.SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, dir); err != nil {
				t.Fatal(err)
			}
			h.expectRows(query, want)
			files := diagnosticsFiles(t, dir)
			if len(files) != 1 {
				t.Fatalf("expected one plan receipt, got %d", len(files))
			}
			plan, _ := readDiagnostics(t, files[0])["plan"].(map[string]any)
			if err := options.SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, ""); err != nil {
				t.Fatal(err)
			}
			wantOrder := fixture.offOrder
			if setting == "1" {
				wantOrder = fixture.onOrder
			}
			order, ok := plan["order"].([]any)
			if !ok || len(order) != len(wantOrder) || plan["kind"] != "managed_arrow_multiway_join" {
				t.Fatalf("unexpected plan %v", plan)
			}
			for i, name := range wantOrder {
				if order[i] != name {
					t.Fatalf("%s setting=%s order %v want %v", fixture.name, setting, order, wantOrder)
				}
			}
			applied, ok := plan[fixture.counter].(float64)
			if !ok || applied != float64(map[string]int{"0": 0, "1": 1}[setting]) {
				t.Fatalf("%s did not switch statistic: %v", fixture.name, plan)
			}
			receipt := map[string]any{"feature": fixture.name, "flag": fixture.option, "round": round, "setting": setting,
				"query": query, "query_sha256": hex.EncodeToString(digest[:]), "result": want, "rows": []int{524289, 2049, 2048},
				"warmup_ns": warmup, "timings_ns": samples, "median_ns": sorted[3], "plan": plan, "metrics": projectedJoinMetrics(t, h, query)}
			encoded, err := json.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("PREDICATE_COST_TIMING %s", encoded)
		}
		t.Setenv(fixture.option, "1")
	}
}
