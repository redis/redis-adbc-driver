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

func TestColumnarSnowflakePrunesIntegerSelections(t *testing.T) {
	ival := func(i int64) Value { return intValue(typeInt64, i) }
	const fk, qty, ak, stock, bid, tag = "f.k", "f.qty", "a.k", "a.stock", "b.id", "b.tag"
	a, b := newStarDimRows(), newStarDimRows()
	for _, v := range []Value{ival(-1), ival(5), ival(7), nullValue(typeInt64)} {
		a.add(map[string]Value{ak: ival(1), stock: v}, []string{ak}, nil)
	}
	for _, v := range []Value{ival(-2), ival(9)} {
		b.add(map[string]Value{bid: ival(1), tag: v}, []string{bid}, nil)
	}
	page := &colStore{}
	for _, v := range []Value{ival(7), ival(-1), nullValue(typeInt64)} {
		page.add(map[string]Value{fk: ival(1), qty: v}, nil)
	}
	dims := []starDimension{{factCols: []string{fk}, rows: a}, {factCols: []string{fk}, rows: b}}
	term := &Binary{Op: "<", L: &ColumnRef{Name: stock}, R: &ColumnRef{Name: qty}}
	shape := &starShape{dims: dims, snowflake: true, residual: term}
	env := &evalEnv{types: map[string]ColType{qty: typeInt64, stock: typeInt64}}

	for _, gate := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_SNOWFLAKE_EARLY_INTEGER_RESIDUAL", gate)
		selected := make([]int32, len(dims))
		var emitted int
		var got []string
		metrics := &arrowHashScanMetrics{}
		ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics)
		err := probeArrowJoinColumns(ctx, shape, page, selected, func(page *colStore, row int) error {
			emitted++
			full := mergedRow(page.rowMap(row), dims, selected)
			if ok, err := starResidualPasses(env, shape.residual, full); err != nil {
				return err
			} else if ok {
				got = append(got, fmt.Sprintf("%d|%d", full[stock].I, full[tag].I))
			}
			return nil
		}, func() bool { return false })
		wantRows, wantPruned := 24, int64(0)
		if gate == "1" {
			wantRows, wantPruned = 4, 10
		}
		want := []string{"-1|-2", "-1|9", "5|-2", "5|9"}
		if err != nil || !slices.Equal(got, want) || emitted != wantRows ||
			metrics.snowflakePrunedJoinSelections.Load() != wantPruned {
			t.Fatalf("gate %s produced %v, emitted %d, pruned %d, error %v",
				gate, got, emitted, metrics.snowflakePrunedJoinSelections.Load(), err)
		}
	}

	// A referenced field appearing in two component stores must use the
	// full row's overwrite semantics.
	page.cols = append(page.cols, newStoredCol(stock, typeInt64))
	page.ix[stock] = len(page.cols) - 1
	if checks := bindColumnarIntegerChecks(shape, page); checks != nil {
		t.Fatalf("bound an ambiguous residual: %v", checks)
	}
}

func TestSQLColumnarSnowflakeEarlyIntegerResidual(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_STAR_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "0")
	t.Setenv("REDIS_ARROW_SNOWFLAKE_RANGE_FILTER", "0")
	t.Setenv("REDIS_ARROW_COLUMNAR_PROBE", "1")
	// Keep the fixture below the parallel probe threshold. Text join keys
	// leave the fact scan free of generated integer key demands.
	oldMinimum := snowflakeMinFactRows
	snowflakeMinFactRows = 1
	t.Cleanup(func() { snowflakeMinFactRows = oldMinimum })
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	tables := []string{"it_early_snowflake_f", "it_early_snowflake_d", "it_early_snowflake_b"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_early_snowflake_f AS
		SELECT x AS seq,CAST(x%4 AS VARCHAR) AS k,x%23 AS qty FROM generate_series(0,1023) g(x)`)
	h.exec(`CREATE TABLE it_early_snowflake_d AS
		SELECT x AS dkey,CAST(x%4 AS VARCHAR) AS k FROM generate_series(0,19) g(x)`)
	h.exec(`CREATE TABLE it_early_snowflake_b AS
		SELECT x AS bkey,x+2 AS stock FROM generate_series(0,19) g(x)`)
	const sql = `SELECT COUNT(*),SUM(f.seq),SUM(b.stock)
		FROM it_early_snowflake_f f JOIN it_early_snowflake_d d ON f.k=d.k
		JOIN it_early_snowflake_b b ON d.dkey=b.bkey WHERE b.stock < f.qty`
	var count, sumFact, sumStock int64
	for fact := int64(0); fact < 1024; fact++ {
		for stock := fact%4 + 2; stock <= 21; stock += 4 {
			if stock < fact%23 {
				count++
				sumFact += fact
				sumStock += stock
			}
		}
	}
	want := fmt.Sprintf("%d|%d|%d", count, sumFact, sumStock)
	for _, gate := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_SNOWFLAKE_EARLY_INTEGER_RESIDUAL", gate)
		h.expectRows(sql, want)
		metrics := projectedJoinMetrics(t, h, sql)
		pruned := metrics["snowflake_pruned_join_selections"]
		if metrics["columnar_join_probe_rows"] == 0 || (pruned > 0) != (gate == "1") {
			t.Fatalf("gate %s recorded %d columnar rows and %d pruned selections", gate, metrics["columnar_join_probe_rows"], pruned)
		}
		t.Logf("gate %s probed %d fact rows and pruned %d selections", gate, metrics["columnar_join_probe_rows"], pruned)
	}
}
