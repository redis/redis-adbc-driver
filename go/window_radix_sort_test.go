// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"slices"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestWindowRadixMatchesComparisonSort(t *testing.T) {
	const n = 2048
	for _, tt := range []struct {
		name  string
		order planOrder
		date  bool
		mixed bool
	}{
		{name: "signed integers, NULL last"},
		{name: "descending signed integers, NULL last", order: planOrder{desc: true, nullsLast: true}},
		{name: "descending dates, NULL first", order: planOrder{desc: true}, date: true},
		{name: "mixed comparison domain falls back", mixed: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ws := windowSet{no: 1, order: []planOrder{tt.order}, okeys: make([]Value, n)}
			for i := range n {
				v := int64((i*73)%251 - 124)
				switch {
				case tt.mixed && i == n-1:
					ws.okeys[i] = stringValue("17")
				case i%11 == 0:
					ws.okeys[i] = nullValue(typeNull)
				case tt.date:
					ws.okeys[i] = intValue(typeDate, v)
				case i%251 == 1:
					ws.okeys[i] = intValue(typeInt64, math.MinInt64)
				case i%251 == 2:
					ws.okeys[i] = intValue(typeInt64, math.MaxInt64)
				default:
					ws.okeys[i] = intValue(typeInt32, v)
				}
			}
			ws.perm, ws.grp = make([]int, n), make([]int, n)
			for i := range n {
				ws.perm[i] = i
			}
			want := ws
			want.perm, want.grp = slices.Clone(ws.perm), make([]int, n)
			ctx := context.Background()
			if _, err := want.orderAndMarkPartition(ctx, 0, n, false); err != nil {
				t.Fatal(err)
			}
			ws.radixSort = true
			if _, err := ws.orderAndMarkPartition(ctx, 0, n, false); err != nil {
				t.Fatal(err)
			}
			wantRadix := 1
			if tt.mixed {
				wantRadix = 0
			}
			if ws.radixPartitions != wantRadix {
				t.Fatalf("radix partition count %d, want %d", ws.radixPartitions, wantRadix)
			}
			if !slices.Equal(ws.perm, want.perm) || !slices.Equal(ws.grp, want.grp) ||
				!slices.Equal(ws.groupStart, want.groupStart) {
				t.Fatal("radix path changed row order or peer boundaries")
			}
		})
	}
}

func TestSQLWindowRadixSort(t *testing.T) {
	const query = `SELECT SUM(r), SUM(r*i) FROM
		(SELECT i, ROW_NUMBER() OVER (ORDER BY (i*10009)%65536) AS r
		 FROM generate_series(0, 65535) AS g(i)) w`
	testSQLWindowGate(t, query, "REDIS_WINDOW_RADIX_SORT", "window_radix_sort_partitions", 65536, 1,
		func(i int64) int64 { return (i*10009)%65536 + 1 })
}

func TestSQLWindowIntegerPartitions(t *testing.T) {
	const query = `SELECT SUM(r), SUM(r*i) FROM
		(SELECT i, ROW_NUMBER() OVER (PARTITION BY i%1024 ORDER BY i) AS r
		 FROM generate_series(0, 65535) AS g(i)) w`
	testSQLWindowGate(t, query, "REDIS_WINDOW_INTEGER_PARTITIONS", "window_integer_partition_rows", 65536, 65536,
		func(i int64) int64 { return i/1024 + 1 })
}

func TestSQLWindowRunningExtrema(t *testing.T) {
	const query = `SELECT SUM(m), SUM(m*i) FROM
		(SELECT i, MAX((i*73)%257) OVER
		 (PARTITION BY i%128 ORDER BY i ROWS BETWEEN UNBOUNDED PRECEDING AND CURRENT ROW) AS m
		 FROM generate_series(0, 65535) AS g(i)) w`
	var running [128]int64
	testSQLWindowGate(t, query, "REDIS_WINDOW_RUNNING_EXTREMA", "window_running_extrema_rows", 65536, 65536,
		func(i int64) int64 {
			p := i % 128
			running[p] = max(running[p], (i*73)%257)
			return running[p]
		})
}

func testSQLWindowGate(t *testing.T, query, gate, metric string, rows, enabledReceipt int64, rank func(int64) int64) {
	t.Helper()
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	var rankSum, checksum int64
	for i := int64(0); i < rows; i++ {
		r := rank(i)
		rankSum += r
		checksum += i * r
	}
	want := []string{fmt.Sprint(rankSum), fmt.Sprint(checksum)}

	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	if err := stmt.SetSqlQuery(h.ctx, query); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"0", "1"} {
		t.Setenv(gate, mode)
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
			t.Fatalf("mode %s got %v, %v, want %v", mode, got, err, want)
		}
		raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
		if err != nil {
			t.Fatal(err)
		}
		var metrics map[string]int64
		if err := json.Unmarshal([]byte(raw), &metrics); err != nil {
			t.Fatal(err)
		}
		var wantReceipt int64
		if mode == "1" {
			wantReceipt = enabledReceipt
		}
		if metrics[metric] != wantReceipt {
			t.Fatalf("mode %s returned unexpected receipt %s", mode, raw)
		}
	}
}
