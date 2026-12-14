// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
)

func TestColumnarTypedJoinKeys(t *testing.T) {
	integer := func(i int64) Value { return intValue(typeInt64, i) }
	dim := newStarDimRows()
	for _, row := range []map[string]Value{
		{"x": integer(0), "y": integer(-1)},
		{"x": integer(0), "y": integer(-1)},
		{"x": integer(0), "y": integer(0)},
	} {
		dim.add(row, []string{"x", "y"}, nil)
	}
	page := &colStore{}
	for _, row := range []map[string]Value{
		{"a": integer(0), "b": integer(-1)},
		{"a": integer(0), "b": nullValue(typeInt64)},
		{"a": integer(0)},
		{"a": integer(-2), "b": integer(-1)},
		{"a": nullValue(typeInt64), "b": integer(0)},
		{"b": integer(0)},
		{"a": integer(0), "b": integer(0)},
	} {
		page.add(row, nil)
	}
	shape := &starShape{dims: []starDimension{
		{factCols: []string{"a", "b"}, rows: dim, outer: true},
	}}
	for _, gate := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_COLUMNAR_TYPED_JOIN_KEYS", gate)
		metrics := &arrowHashScanMetrics{}
		ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics)
		selected := make([]int32, 1)
		var got [][2]int
		err := probeArrowJoinColumns(ctx, shape, page, selected, func(_ *colStore, row int) error {
			got = append(got, [2]int{row, int(selected[0])})
			return nil
		}, func() bool { return false })
		miss := int(outerMiss)
		want := [][2]int{{0, 0}, {0, 1}, {1, miss}, {2, miss}, {3, miss}, {4, miss}, {5, miss}, {6, 2}}
		wantLookups := int64(0)
		if gate == "1" {
			wantLookups = 3
		}
		if err != nil || !slices.Equal(got, want) || metrics.columnarTypedJoinKeyLookups.Load() != wantLookups {
			t.Fatalf("gate %s produced %v, %d typed lookups, error %v", gate, got, metrics.columnarTypedJoinKeyLookups.Load(), err)
		}
	}
}

func TestSQLColumnarTypedJoinKeys(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_STAR_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "0")
	t.Setenv("REDIS_ARROW_SNOWFLAKE_RANGE_FILTER", "0")
	t.Setenv("REDIS_ARROW_COLUMNAR_PROBE", "1")
	oldMinimum := snowflakeMinFactRows
	snowflakeMinFactRows = 1
	t.Cleanup(func() { snowflakeMinFactRows = oldMinimum })
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	tables := []string{"it_typed_probe_fact", "it_typed_probe_dim", "it_typed_probe_bridge", "it_typed_probe_outer"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_typed_probe_fact AS
		SELECT x AS seq,CAST(x%4 AS VARCHAR) AS k,x%4 AS probe_key,x%23 AS qty FROM generate_series(0,1023) g(x)`)
	h.exec(`CREATE TABLE it_typed_probe_dim AS
		SELECT x AS dkey,CAST(x%4 AS VARCHAR) AS k FROM generate_series(0,19) g(x)`)
	h.exec(`CREATE TABLE it_typed_probe_bridge AS
		SELECT x AS bkey,x+2 AS stock FROM generate_series(0,19) g(x)`)
	// The outer key requires actual integer probes without generating a
	// fact-side membership filter that can take a different scan path.
	h.exec(`CREATE TABLE it_typed_probe_outer AS
		SELECT x AS okey FROM generate_series(0,2) g(x)`)
	const sql = `SELECT COUNT(*),SUM(f.seq),SUM(b.stock),COUNT(o.okey)
		FROM it_typed_probe_fact f JOIN it_typed_probe_dim d ON f.k=d.k
		JOIN it_typed_probe_bridge b ON d.dkey=b.bkey
		LEFT JOIN it_typed_probe_outer o ON f.probe_key=o.okey WHERE b.stock < f.qty`
	var count, sumFact, sumStock, matchedOuter int64
	for fact := int64(0); fact < 1024; fact++ {
		for stock := fact%4 + 2; stock <= 21; stock += 4 {
			if stock < fact%23 {
				count++
				sumFact += fact
				sumStock += stock
				if fact%4 < 3 {
					matchedOuter++
				}
			}
		}
	}
	want := fmt.Sprintf("%d|%d|%d|%d", count, sumFact, sumStock, matchedOuter)
	for _, gate := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_COLUMNAR_TYPED_JOIN_KEYS", gate)
		h.expectRows(sql, want)
		metrics := projectedJoinMetrics(t, h, sql)
		lookups := metrics["columnar_typed_join_key_lookups"]
		if metrics["columnar_join_probe_rows"] != 1024 || (lookups > 0) != (gate == "1") {
			t.Fatalf("gate %s recorded %d columnar rows and %d typed lookups", gate, metrics["columnar_join_probe_rows"], lookups)
		}
		t.Logf("gate %s probed %d fact rows with %d typed lookups", gate, metrics["columnar_join_probe_rows"], lookups)
	}
}

func BenchmarkColumnarTypedJoinKeys(b *testing.B) {
	const width, pageRows = 4, 1024
	shape := &starShape{}
	page := &colStore{}
	names := []string{"k0", "k1", "k2", "k3"}
	for _, name := range names {
		dim := newStarDimRows()
		for key := int64(0); key < 256; key++ {
			dim.add(map[string]Value{"d": intValue(typeInt64, key)}, []string{"d"}, nil)
		}
		shape.dims = append(shape.dims, starDimension{factCols: []string{name}, rows: dim})
	}
	for row := range pageRows {
		values := make(map[string]Value, width)
		for i, name := range names {
			values[name] = intValue(typeInt64, int64((row*(2*i+1)+i)%256))
		}
		page.add(values, nil)
	}
	for _, gate := range []string{"0", "1"} {
		b.Run("gate="+gate, func(b *testing.B) {
			b.Setenv("REDIS_ARROW_COLUMNAR_TYPED_JOIN_KEYS", gate)
			selected := make([]int32, width)
			ctx := context.Background()
			emit := func(_ *colStore, _ int) error { return nil }
			stopped := func() bool { return false }
			b.ReportAllocs()
			for b.Loop() {
				if err := probeArrowJoinColumns(ctx, shape, page, selected, emit, stopped); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
