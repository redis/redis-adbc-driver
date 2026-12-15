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
	"strconv"
	"testing"
)

// This opt-in test uses a task-exclusive Software fixture after the original
// workload matrix. Independent expected sets contain duplicates across pages.
func TestArrowExactDistinctTiming(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXACT_DISTINCT_TIMING") != "1" {
		t.Skip("requires task-exclusive verified Redis Software fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	h.exec("DROP TABLE IF EXISTS it_exact_distinct_timing")
	t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS it_exact_distinct_timing") })
	h.exec(`CREATE TABLE it_exact_distinct_timing AS SELECT i AS id,MOD(i,16) AS g,
 CASE WHEN MOD(i,97)=0 THEN NULL ELSE MOD(i,4096)-2048 END AS x,
 CASE WHEN MOD(i,89)=0 THEN NULL ELSE DATE '2000-01-01'+CAST(MOD(i,365) AS INTEGER) END AS dt,
 CAST(MOD(i,101)-50 AS DECIMAL(18,2)) AS v
 FROM GENERATE_SERIES(1,65537) f(i)`)
	h.expectRows("SELECT COUNT(*) FROM it_exact_distinct_timing", "65537")
	for _, target := range []struct {
		name, sql         string
		grouped, distinct bool
	}{
		{"scalar", "SELECT COUNT(DISTINCT x),COUNT(DISTINCT dt),COUNT(*) FROM it_exact_distinct_timing", false, true},
		{"grouped", "SELECT g,COUNT(DISTINCT x),COUNT(DISTINCT v),COUNT(*),SUM(v) FROM it_exact_distinct_timing GROUP BY g", true, true},
		{"ordinary_negative", "SELECT g,COUNT(x),COUNT(*),SUM(v) FROM it_exact_distinct_timing GROUP BY g", true, false},
	} {
		want := exactDistinctTimingOracle(target.grouped, target.distinct)
		qhash := sha256.Sum256([]byte(target.sql))
		for round, setting := range []string{"0", "1", "1", "0", "0", "1", "1", "0"} {
			t.Setenv("REDIS_ARROW_EXACT_COUNT_DISTINCT", setting)
			run := func() (int64, map[string]int64, string) {
				elapsed, rows, metrics := preparedTimingQuery(t, h, target.sql)
				slices.Sort(rows)
				if !slices.Equal(rows, want) {
					t.Fatalf("%s setting%s got%v want%v", target.name, setting, rows, want)
				}
				active := target.distinct && setting == "1"
				if (metrics["exact_distinct_partials"] > 0) != active {
					t.Fatalf("%s setting%s mechanism mismatch: %v", target.name, setting, metrics)
				}
				raw, err := json.Marshal(rows)
				if err != nil {
					t.Fatal(err)
				}
				digest := sha256.Sum256(raw)
				return elapsed, metrics, hex.EncodeToString(digest[:])
			}
			warmup, _, _ := run()
			samples := make([]int64, 7)
			var metrics map[string]int64
			var hash string
			for i := range samples {
				samples[i], metrics, hash = run()
			}
			ordered := slices.Clone(samples)
			slices.Sort(ordered)
			receipt := map[string]any{
				"case": target.name, "setting": setting, "round": round,
				"flag": "REDIS_ARROW_EXACT_COUNT_DISTINCT", "counter": "exact_distinct_partials",
				"query": target.sql, "query_sha256": hex.EncodeToString(qhash[:]),
				"fixture_rows": 65537, "result_rows": len(want), "result_sha256": hash,
				"warmup_ns": warmup, "timings_ns": samples, "median_ns": ordered[3], "metrics": metrics,
				"query_workers": 1, "independent_oracle": true,
				"timer": "statement creation through full fetch and value rendering; excludes metrics and oracle",
			}
			raw, err := json.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("EXACT_DISTINCT_TIMING %s", raw)
		}
	}
}

func exactDistinctTimingOracle(grouped, distinct bool) []string {
	type group struct {
		x, date, decimal   map[int]bool
		rows, nonnull, sum int64
	}
	groups := map[int]*group{}
	for i := 1; i <= 65537; i++ {
		key := 0
		if grouped {
			key = i % 16
		}
		g := groups[key]
		if g == nil {
			g = &group{x: map[int]bool{}, date: map[int]bool{}, decimal: map[int]bool{}}
			groups[key] = g
		}
		g.rows++
		if i%97 != 0 {
			g.x[i%4096-2048] = true
			g.nonnull++
		}
		if i%89 != 0 {
			g.date[i%365] = true
		}
		v := i%101 - 50
		g.decimal[v] = true
		g.sum += int64(v)
	}
	var rows []string
	for key, g := range groups {
		if !grouped {
			rows = append(rows, fmt.Sprintf("%d|%d|%d", len(g.x), len(g.date), g.rows))
			continue
		}
		sum := strconv.FormatInt(g.sum, 10) + ".00"
		if distinct {
			rows = append(rows, fmt.Sprintf("%d|%d|%d|%d|%s", key, len(g.x), len(g.decimal), g.rows, sum))
		} else {
			rows = append(rows, fmt.Sprintf("%d|%d|%d|%s", key, g.nonnull, g.rows, sum))
		}
	}
	slices.Sort(rows)
	return rows
}
