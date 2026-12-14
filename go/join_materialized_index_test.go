// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestMaterializedJoinIndexRangeCases(t *testing.T) {
	const rows = 1024
	pair := []equiPair{{left: &ColumnRef{Name: "l"}, right: &ColumnRef{Name: "r"}}}
	for _, tt := range []struct {
		name                  string
		leftStart, rightStart int64
		dense, disjoint       bool
	}{
		{"negative dense", -1100, -800, true, false},
		{"disjoint extremes", math.MinInt64, math.MaxInt64 - rows, false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			left, right := make([]map[string]Value, rows), make([]map[string]Value, rows)
			for i := range rows {
				left[i] = map[string]Value{"l": intValue(typeInt64, tt.leftStart+int64(i))}
				right[i] = map[string]Value{"r": intValue(typeInt64, tt.rightStart+int64(i)),
					"row": intValue(typeInt64, int64(i))}
			}
			left[4]["l"], right[5]["r"] = nullValue(typeInt64), nullValue(typeInt64)
			right[16]["r"] = right[15]["r"]
			metrics := &arrowHashScanMetrics{}
			env := &evalEnv{ctx: context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics),
				types: map[string]ColType{"l": typeInt64, "r": typeInt64, "row": typeInt64}}
			e := &executor{}
			t.Setenv("REDIS_DENSE_MATERIALIZED_JOIN", "1")
			t.Setenv("REDIS_DISJOINT_MATERIALIZED_JOIN", "1")
			for _, kind := range []string{"INNER", "LEFT"} {
				t.Setenv("REDIS_FIXED_WIDTH_MATERIALIZED_JOIN", "0")
				want, err := e.joinRows(env, kind, left, right, pair, nil)
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("REDIS_FIXED_WIDTH_MATERIALIZED_JOIN", "1")
				got, err := e.joinRows(env, kind, left, right, pair, nil)
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("%s join changed result or order, got %d rows (%v), want %d", kind, len(got), err, len(want))
				}
			}
			if metrics.fixedWidthMaterializedJoinRows.Load() != 4*rows ||
				(metrics.denseJoinBuildRows.Load() == 2*rows) != tt.dense ||
				(metrics.disjointJoinInputs.Load() == 2) != tt.disjoint {
				t.Fatalf("unexpected receipts %s", metrics.json())
			}
		})
	}
}

func TestSQLMaterializedJoinIndexGates(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 with the Arrow Software fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	const leftSum = int64(32768) * 32767 / 2
	const matchingSum = leftSum + int64(24576)*(8192+32767)/2
	for _, tt := range []struct {
		name, left, right, gate, receipt string
		matches, sum, count              int64
	}{
		{"sparse", "i*8192", "i*8192", "REDIS_FIXED_WIDTH_MATERIALIZED_JOIN", "fixed_width_materialized_join_rows",
			24576, matchingSum, 65536},
		{"dense", "i", "i", "REDIS_DENSE_MATERIALIZED_JOIN", "dense_join_build_rows",
			24576, matchingSum, 32768},
		{"disjoint", "i-65536", "i", "REDIS_DISJOINT_MATERIALIZED_JOIN", "disjoint_join_inputs",
			0, leftSum, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("REDIS_FIXED_WIDTH_MATERIALIZED_JOIN", "1")
			t.Setenv("REDIS_DENSE_MATERIALIZED_JOIN", "1")
			t.Setenv("REDIS_DISJOINT_MATERIALIZED_JOIN", "1")
			query := fmt.Sprintf(`WITH l AS (SELECT %s AS lk, i AS lv FROM generate_series(0,32767) g(i)),
				r AS (SELECT %s AS rk, i AS rv FROM generate_series(8192,40959) g(i))
				SELECT COUNT(*), COUNT(rv), SUM(lv+COALESCE(rv,0)) FROM l LEFT JOIN r ON lk=rk`, tt.left, tt.right)
			want := []string{"32768", fmt.Sprint(tt.matches), fmt.Sprint(tt.sum)}
			stmt, err := h.conn.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close(h.ctx)
			if err := stmt.SetSqlQuery(h.ctx, query); err != nil {
				t.Fatal(err)
			}
			for _, gate := range []string{"0", "1"} {
				t.Setenv(tt.gate, gate)
				reader, _, err := stmt.ExecuteQuery(h.ctx)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for reader.Next() {
					batch := reader.RecordBatch()
					for i := range int(batch.NumCols()) {
						got = append(got, batch.Column(i).ValueStr(0))
					}
				}
				err = reader.Err()
				reader.Release()
				if err != nil || !slices.Equal(got, want) {
					t.Fatalf("gate %s got %v (%v), want %v", gate, got, err, want)
				}
				raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
				if err != nil {
					t.Fatal(err)
				}
				var metrics map[string]int64
				if err := json.Unmarshal([]byte(raw), &metrics); err != nil {
					t.Fatal(err)
				}
				var count int64
				if gate == "1" {
					count = tt.count
				}
				if metrics[tt.receipt] != count {
					t.Fatalf("gate %s got receipt %s=%d, want %d", gate, tt.receipt, metrics[tt.receipt], count)
				}
			}
		})
	}
}
