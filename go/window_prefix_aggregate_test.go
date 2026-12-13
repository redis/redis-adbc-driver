// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestCompactWindowSumWideningAndOverflow(t *testing.T) {
	ws := windowSet{parts: []int{0, 4}, perm: []int{0, 1, 2, 3}}
	typ := decimalType(38, 2)
	in := []Value{nullValue(typ), decimalValue(big.NewInt(math.MaxInt64), 38, 2),
		decimalValue(big.NewInt(1), 38, 2), decimalValue(big.NewInt(-2), 38, 2)}
	got := make([]Value, len(in))
	ctx := context.Background()
	used, err := ws.compactWindowSum(ctx, typ, in, got)
	if err != nil || !used || !got[0].Null ||
		got[1].D.String() != "9223372036854775807" ||
		got[2].D.String() != "9223372036854775808" ||
		got[3].D.String() != "9223372036854775806" {
		t.Fatalf("unexpected decimal prefixes %v, selected=%v, err=%v", got, used, err)
	}
	in[1] = intValue(typeInt64, math.MaxInt64)
	in[2] = intValue(typeInt64, 1)
	in[3] = intValue(typeInt64, -2)
	if _, err := ws.compactWindowSum(ctx, typeInt64, in, got); sqlState(err) != stateNumericRange {
		t.Fatalf("expected integer aggregate overflow, got %v", err)
	}
}

func TestSQLWindowPrefixAggregateGates(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	const n = 32768
	const prefix = `SELECT SUM(s), SUM(s*i) FROM
		(SELECT i, SUM(CAST((i%%19)-9 AS %s)) OVER
		(PARTITION BY i%%16 ORDER BY i ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS s
		FROM generate_series(0,32767) AS g(i)) w`
	const shared = `SELECT SUM(a), SUM(b) FROM
		(SELECT FIRST_VALUE(i) OVER w AS a, LAST_VALUE(i) OVER w AS b
		FROM generate_series(0,32767) AS g(i) WINDOW w AS (PARTITION BY i%64 ORDER BY i)) q`
	var first, second int64
	var running [16]int64
	for i := int64(0); i < n; i++ {
		running[i%16] += i%19 - 9
		first += running[i%16]
		second += i * running[i%16]
	}
	for _, test := range []struct {
		name, gate, metric, query string
		want                      [2]int64
	}{
		{"prefix", "REDIS_WINDOW_PREFIX_AGGREGATES", "window_prefix_aggregate_rows", fmt.Sprintf(prefix, "INTEGER"), [2]int64{first, second}},
		{"compact", "REDIS_WINDOW_COMPACT_PREFIX_SUM", "window_compact_sum_rows", fmt.Sprintf(prefix, "DECIMAL(12,2)"), [2]int64{first, second}},
		{"shared", "REDIS_WINDOW_SHARED_FRAME", "window_shared_frame_rows", shared, [2]int64{n / 64 * 63 * 64 / 2, n * (n - 1) / 2}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("REDIS_WINDOW_PREFIX_AGGREGATES", "1")
			t.Setenv("REDIS_WINDOW_COMPACT_PREFIX_SUM", "0")
			stmt, err := h.conn.NewStatement(h.ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer stmt.Close(h.ctx)
			if err := stmt.SetSqlQuery(h.ctx, test.query); err != nil {
				t.Fatal(err)
			}
			for _, mode := range []string{"0", "1"} {
				t.Setenv(test.gate, mode)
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
				if err != nil || len(got) != 2 {
					t.Fatalf("mode %s got %v and %v", mode, got, err)
				}
				for i, cell := range got {
					value, ok := new(big.Rat).SetString(cell)
					if !ok || value.Cmp(new(big.Rat).SetInt64(test.want[i])) != 0 {
						t.Fatalf("mode %s result %d = %s, want %d", mode, i, cell, test.want[i])
					}
				}
				raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
				if err != nil {
					t.Fatal(err)
				}
				var metrics map[string]int64
				if err := json.Unmarshal([]byte(raw), &metrics); err != nil {
					t.Fatal(err)
				}
				want := int64(0)
				if mode == "1" {
					want = n
				}
				if metrics[test.metric] != want {
					t.Fatalf("mode %s receipt %s = %d, want %d", mode, test.metric, metrics[test.metric], want)
				}
			}
		})
	}
}
