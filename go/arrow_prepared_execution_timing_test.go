// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

const preparedTimingRows = 65537

// Dedicated Software/4x-QPF fixture only. The controller verifies the server
// before opting in, and retains this exact SQL/binary across every flag value.
func TestArrowPreparedExecutionTiming(t *testing.T) {
	if os.Getenv("REDIS_ARROW_PREPARED_EXECUTION_TIMING") != "1" {
		t.Skip("requires dedicated verified Software fixture")
	}
	flags := []string{"REDIS_AGGREGATE_PREPARED_TUPLES", "REDIS_ROLLUP_INTERNED_KEYS", "REDIS_ROLLUP_PREPARED_INPUTS"}
	for _, flag := range flags {
		t.Setenv(flag, "1")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_pe:t0:text,t1:text,t2:text,t3:text,g,d,k2,k3,n,v")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow", OptionStringQueryWorkers: "1"}))
	h.exec("DROP TABLE IF EXISTS it_pe")
	t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS it_pe") })
	h.exec(`CREATE TABLE it_pe AS SELECT
 CASE WHEN i=65537 THEN NULL ELSE CONCAT('category_abcdefghijklmnop_',CAST(MOD(i,2) AS VARCHAR)) END AS t0,
 CONCAT('class_abcdefghijklmnop_',CAST(MOD(i,4) AS VARCHAR)) AS t1,
 CONCAT('brand_abcdefghijklmnop_',CAST(MOD(i,8) AS VARCHAR)) AS t2,
 CONCAT('product_abcdefghijklmnop_',CAST(MOD(i,16) AS VARCHAR)) AS t3,
 CASE WHEN i=65537 THEN NULL ELSE MOD(i,32) END AS g,
 CASE WHEN MOD(i,257)=0 THEN NULL ELSE MOD(i,1024) END AS d,
 MOD(i,128) AS k2,MOD(i,256) AS k3,
 CASE WHEN MOD(i,17)=0 THEN NULL ELSE MOD(i,11)-5 END AS n,
 CASE WHEN MOD(i,31)=0 THEN NULL ELSE CAST((MOD(i,123)-61)*0.01 AS DECIMAL(18,2)) END AS v
 FROM GENERATE_SERIES(1,65537) f(i)`)
	h.expectRows("SELECT COUNT(*) FROM it_pe", strconv.Itoa(preparedTimingRows))
	rollup := `SELECT t0,t1,t2,t3,g,d,k2,k3,GROUPING(t0,t1,t2,t3,g,d,k2,k3),
 SUM(COALESCE(v*n,0)),COUNT(*) FROM it_pe GROUP BY ROLLUP(t0,t1,t2,t3,g,d,k2,k3)`
	for _, feature := range []struct {
		name, flag, counter, sql string
		rollup                   bool
	}{
		{"tuple_layout", flags[0], "prepared_aggregate_tuples", `SELECT g,COUNT(DISTINCT d),SUM(n) FROM it_pe GROUP BY g`, false},
		{"rollup_keys", flags[1], "rollup_interned_rows", rollup, true},
		{"rollup_inputs", flags[2], "rollup_prepared_input_rows", rollup, true},
	} {
		want := preparedTimingOracle(feature.rollup)
		queryHash := sha256.Sum256([]byte(feature.sql))
		for round, setting := range []string{"0", "1", "1", "0", "0", "1", "1", "0"} {
			t.Setenv(feature.flag, setting)
			run := func() (int64, map[string]int64, string) {
				elapsed, rows, metrics := preparedTimingQuery(t, h, feature.sql)
				got := normalizePreparedTimingRows(t, rows, feature.rollup)
				if !slices.Equal(got, want) {
					t.Fatalf("%s setting%s fully fetched %d rows want%d; independent oracle differs", feature.name, setting, len(got), len(want))
				}
				if (metrics[feature.counter] > 0) != (setting == "1") {
					t.Fatalf("%s setting%s target counter not switched: %v", feature.name, setting, metrics)
				}
				if metrics["rollup_key_fallbacks"] != 0 {
					t.Fatalf("unexpected synthetic fallback: %v", metrics)
				}
				digest := sha256.Sum256([]byte(strings.Join(got, "\n")))
				return elapsed, metrics, hex.EncodeToString(digest[:])
			}
			warmup, _, _ := run()
			samples := make([]int64, 7)
			var metrics map[string]int64
			var resultHash string
			for i := range samples {
				samples[i], metrics, resultHash = run()
			}
			sorted := slices.Clone(samples)
			slices.Sort(sorted)
			receipt := map[string]any{"query_workers": 1, "timer": "statement creation through complete fetch and rendering; excludes metrics and oracle",
				"feature": feature.name, "flag": feature.flag, "counter": feature.counter, "setting": setting, "round": round,
				"query": feature.sql, "query_sha256": hex.EncodeToString(queryHash[:]), "fixture_rows": preparedTimingRows, "result_rows": len(want),
				"result_sha256": resultHash, "warmup_ns": warmup, "timings_ns": samples, "median_ns": sorted[3], "metrics": metrics}
			raw, err := json.Marshal(receipt)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("PREPARED_EXECUTION_TIMING %s", raw)
		}
		t.Setenv(feature.flag, "1")
	}
}

// Fetch every Arrow batch before stopping the timer. Counter reads and the
// independent result normalization/check happen after the measured interval.
func preparedTimingQuery(t *testing.T, h *sqlHarness, sql string) (int64, []string, map[string]int64) {
	t.Helper()
	start := time.Now()
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	if err := stmt.SetSqlQuery(h.ctx, sql); err != nil {
		t.Fatal(err)
	}
	reader, _, err := stmt.ExecuteQuery(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	for reader.Next() {
		record := reader.RecordBatch()
		for row := 0; row < int(record.NumRows()); row++ {
			cells := make([]string, record.NumCols())
			for col := range cells {
				values := record.Column(col)
				if values.IsNull(row) {
					cells[col] = "NULL"
					continue
				}
				switch decimal := values.(type) {
				case *array.Decimal128:
					cells[col] = formatDecimal(decimal.Value(row).BigInt(), decimal.DataType().(*arrow.Decimal128Type).Scale)
				case *array.Decimal256:
					cells[col] = formatDecimal(decimal.Value(row).BigInt(), decimal.DataType().(*arrow.Decimal256Type).Scale)
				default:
					cells[col] = values.ValueStr(row)
				}
			}
			rows = append(rows, strings.Join(cells, "|"))
		}
	}
	err = reader.Err()
	reader.Release()
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start).Nanoseconds()
	raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
	if err != nil {
		t.Fatal(err)
	}
	metrics := map[string]int64{}
	if err = json.Unmarshal([]byte(raw), &metrics); err != nil {
		t.Fatal(err)
	}
	return elapsed, rows, metrics
}

func normalizePreparedTimingRows(t *testing.T, rows []string, rollup bool) []string {
	out := make([]string, len(rows))
	for i, row := range rows {
		if rollup {
			fields := strings.Split(row, "|")
			if len(fields) != 11 {
				t.Fatalf("bad rollup row %q", row)
			}
			sum, ok := new(big.Rat).SetString(fields[9])
			if !ok {
				t.Fatalf("invalid decimal %q", fields[9])
			}
			sum.Mul(sum, big.NewRat(100, 1))
			if !sum.IsInt() {
				t.Fatalf("inexact cents %s", sum)
			}
			fields[9] = sum.Num().String()
			row = strings.Join(fields, "|")
		}
		out[i] = row
	}
	slices.Sort(out)
	return out
}

func preparedTimingOracle(rollup bool) []string {
	type group struct {
		count, sum int64
		distinct   map[int]bool
	}
	groups := map[string]*group{}
	for i := 1; i <= preparedTimingRows; i++ {
		keys := []string{fmt.Sprintf("category_abcdefghijklmnop_%d", i%2), fmt.Sprintf("class_abcdefghijklmnop_%d", i%4), fmt.Sprintf("brand_abcdefghijklmnop_%d", i%8), fmt.Sprintf("product_abcdefghijklmnop_%d", i%16), strconv.Itoa(i % 32), strconv.Itoa(i % 1024), strconv.Itoa(i % 128), strconv.Itoa(i % 256)}
		if i == preparedTimingRows {
			keys[0], keys[4] = "NULL", "NULL"
		}
		if i%257 == 0 {
			keys[5] = "NULL"
		}
		n := int64(i%11 - 5)
		if !rollup {
			g := groups[keys[4]]
			if g == nil {
				g = &group{distinct: map[int]bool{}}
				groups[keys[4]] = g
			}
			if i%257 != 0 {
				g.distinct[i%1024] = true
			}
			if i%17 != 0 {
				g.sum += n
			}
			continue
		}
		for prefix := 0; prefix <= 8; prefix++ {
			parts := slices.Clone(keys)
			for j := prefix; j < 8; j++ {
				parts[j] = "NULL"
			}
			parts = append(parts, strconv.Itoa((1<<(8-prefix))-1))
			key := strings.Join(parts, "|")
			g := groups[key]
			if g == nil {
				g = &group{}
				groups[key] = g
			}
			g.count++
			if i%17 != 0 && i%31 != 0 {
				g.sum += int64(i%123-61) * n
			}
		}
	}
	var out []string
	for key, g := range groups {
		if rollup {
			out = append(out, fmt.Sprintf("%s|%d|%d", key, g.sum, g.count))
		} else {
			out = append(out, fmt.Sprintf("%s|%d|%d", key, len(g.distinct), g.sum))
		}
	}
	slices.Sort(out)
	return out
}
