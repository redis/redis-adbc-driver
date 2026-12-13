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

func crossProbeFixture(probeRows int) (*starShape, *colStore) {
	target, source := newStarDimRows(), newStarDimRows()
	for i := int64(0); i < 1024; i++ {
		week := intValue(typeInt64, i%13)
		if i%17 == 0 {
			week = nullValue(typeInt64)
		}
		target.add(map[string]Value{"inv.item": intValue(typeInt64, i%4), "inv.week": week}, []string{"inv.item"}, nil)
	}
	target.drop(func(i int) bool { return i == 40 })
	for _, p := range [][2]int64{{0, 1}, {1, 2}, {1, 3}, {2, -1}, {3, 99}} {
		week := intValue(typeInt64, p[1])
		if p[1] == -1 {
			week = nullValue(typeInt64)
		}
		source.add(map[string]Value{"sold.id": intValue(typeInt64, p[0]), "sold.week": week}, []string{"sold.id"}, nil)
	}
	shape := &starShape{
		snowflake: true,
		dims: []starDimension{
			{factCols: []string{"item"}, dimCols: []string{"inv.item"}, rows: target},
			{factCols: []string{"day"}, dimCols: []string{"sold.id"}, rows: source},
		},
		crossKeys: []snowflakeCrossKey{{a: 0, b: 1, aCol: "inv.week", bCol: "sold.week"}},
		residual:  &Binary{Op: "=", L: &ColumnRef{Name: "inv.week"}, R: &ColumnRef{Name: "sold.week"}},
	}
	page := &colStore{}
	for i := 0; i < probeRows; i++ {
		page.add(map[string]Value{"item": intValue(typeInt64, int64(i%4)), "day": intValue(typeInt64, int64(i%4))}, nil)
	}
	return shape, page
}

func TestSnowflakeCrossKeyProbe(t *testing.T) {
	t.Setenv("REDIS_ARROW_SNOWFLAKE_EARLY_INTEGER_RESIDUAL", "1")
	// Derive the full stream independently so a reordered duplicate, missing
	// row or falsely narrowed multi-match source is observable.
	var want [][3]int32
	for f := int32(0); f < 4; f++ {
		for inv := int32(0); inv < 1024; inv++ {
			if inv == 40 || inv%17 == 0 || inv%4 != f {
				continue
			}
			switch {
			case f == 0 && inv%13 == 1:
				want = append(want, [3]int32{f, inv, 0})
			case f == 1 && inv%13 == 2:
				want = append(want, [3]int32{f, inv, 1})
			case f == 1 && inv%13 == 3:
				want = append(want, [3]int32{f, inv, 2})
			}
		}
	}
	for _, gate := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_SNOWFLAKE_CROSS_KEY_PROBE", gate)
		metrics := &arrowHashScanMetrics{}
		ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics)
		shape, page := crossProbeFixture(4)
		if err := shape.bindSnowflakeCrossProbe(ctx); err != nil {
			t.Fatal(err)
		}
		var got [][3]int32
		selected := make([]int32, 2)
		if err := probeArrowJoinColumns(ctx, shape, page, selected, func(_ *colStore, row int) error {
			got = append(got, [3]int32{int32(row), selected[0], selected[1]})
			return nil
		}, func() bool { return false }); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("gate %s produced %v; expected %v", gate, got, want)
		}
		lookups := metrics.snowflakeCrossKeyLookups.Load()
		if gate == "0" && lookups != 0 || gate == "1" && lookups != 3 {
			t.Fatalf("gate %s recorded %d compound lookups", gate, lookups)
		}
	}
}

func TestSQLSnowflakeCrossKeyProbe(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on verified Redis Software with the Arrow module")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_STAR_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "0")
	t.Setenv("REDIS_ARROW_STAR_RANGE_DEMAND", "0")
	oldFact := snowflakeMinFactRows
	snowflakeMinFactRows = 1
	t.Cleanup(func() { snowflakeMinFactRows = oldFact })
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	tables := []string{"it_sfc_sales", "it_sfc_sold", "it_sfc_inv", "it_sfc_stock_date", "it_sfc_zone"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_sfc_sales AS SELECT i AS id, i%1400 AS item,
		CAST(i%256 AS VARCHAR) AS sold, CAST('a' AS VARCHAR) AS zone FROM generate_series(0,1535) g(i)`)
	h.exec(`CREATE TABLE it_sfc_sold AS SELECT CAST(i AS VARCHAR) AS id, i%8 AS week,
		CASE WHEN i<8 THEN 1 ELSE 0 END AS yr FROM generate_series(0,255) g(i)`)
	h.exec(`CREATE TABLE it_sfc_inv AS SELECT i%1400 AS item, i/1400 AS stock_day, i%11 AS qty FROM generate_series(0,2799) g(i)`)
	h.exec(`CREATE TABLE it_sfc_stock_date AS SELECT i AS id, i AS week FROM generate_series(0,1) g(i)`)
	h.exec(`CREATE TABLE it_sfc_zone AS SELECT CAST('a' AS VARCHAR) AS zone`)
	const sql = `SELECT COUNT(*),SUM(f.id),SUM(i.qty) FROM it_sfc_sales f
		JOIN it_sfc_inv i ON f.item=i.item JOIN it_sfc_sold s ON f.sold=s.id
		JOIN it_sfc_stock_date b ON i.stock_day=b.id JOIN it_sfc_zone z ON f.zone=z.zone
		WHERE s.yr=1 AND s.week=b.week`
	var count, fact, stock int64
	for i := int64(0); i < 1536; i++ {
		day := i % 256
		if day < 2 {
			count++
			fact += i
			stock += (i%1400 + 1400*day) % 11
		}
	}
	want := fmt.Sprintf("%d|%d|%d", count, fact, stock)
	for _, gate := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_SNOWFLAKE_CROSS_KEY_PROBE", gate)
		h.expectRows(sql, want)
		metrics := projectedJoinMetrics(t, h, sql)
		lookups, built := metrics["snowflake_cross_key_lookups"], metrics["snowflake_cross_key_build_rows"]
		if gate == "0" && (lookups != 0 || built != 0) || gate == "1" && (lookups != 12 || built != 2800) {
			t.Fatalf("gate %s recorded %d cross probes across %d build rows; diagnostics %v", gate, lookups, built, metrics)
		}
		t.Logf("gate %s recorded %d cross probes across %d build rows", gate, lookups, built)
	}
}

func BenchmarkSnowflakeCrossKeyProbe(b *testing.B) {
	for _, gate := range []string{"0", "1"} {
		b.Run(fmt.Sprintf("gate=%s", gate), func(b *testing.B) {
			b.Setenv("REDIS_ARROW_SNOWFLAKE_CROSS_KEY_PROBE", gate)
			ctx := context.Background()
			shape, page := crossProbeFixture(1024)
			if err := shape.bindSnowflakeCrossProbe(ctx); err != nil {
				b.Fatal(err)
			}
			selected := make([]int32, 2)
			for b.Loop() {
				if err := probeArrowJoinColumns(ctx, shape, page, selected,
					func(_ *colStore, _ int) error { return nil }, func() bool { return false }); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
