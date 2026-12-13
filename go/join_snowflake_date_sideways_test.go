// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"math"
	"os"
	"testing"
)

func TestSnowflakeDateSidewaysBound(t *testing.T) {
	rows := newStarDimRows()
	for i, days := range []int64{9, 2, 15} {
		rows.add(map[string]Value{"d.k": intValue(typeInt64, int64(i)), "d.day": intValue(typeDate, days)}, []string{"d.k"}, nil)
	}
	rows.add(map[string]Value{"d.k": intValue(typeInt64, 9), "d.day": nullValue(typeDate)}, []string{"d.k"}, nil)
	source := &starDimension{rows: rows}
	for _, test := range []struct {
		op    string
		shift int64
		want  int64
	}{{">", 5, 7}, {"<=", -5, 10}, {">", math.MinInt32 - 4, 0}} {
		way := snowflakeSideways{srcCol: "d.day", dstCol: "s.day", dateOp: test.op, dateShift: test.shift}
		expr, err := way.filter(context.Background(), source, 0)
		if test.shift < math.MinInt32 {
			if err != nil || expr != nil {
				t.Fatalf("unrepresentable shifted lower bound: %v, %v", expr, err)
			}
			continue
		}
		b, ok := expr.(*Binary)
		if err != nil || !ok || b.Op != test.op || b.R.(*Literal).V != intValue(typeDate, test.want) {
			t.Fatalf("bound for %s %+d is %v, %v", test.op, test.shift, expr, err)
		}
	}
}

func TestSQLSnowflakeDateSidewaysBound(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on verified Redis Software with the Arrow module")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_STAR_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "0")
	oldFact, oldDimension := snowflakeMinFactRows, snowflakeParallelDimensionRows
	snowflakeMinFactRows, snowflakeParallelDimensionRows = 4096, 2048
	t.Cleanup(func() { snowflakeMinFactRows, snowflakeParallelDimensionRows = oldFact, oldDimension })
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "2",
	}))
	tables := []string{"it_sfd_sales", "it_sfd_sold", "it_sfd_ship"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_sfd_sales AS SELECT i AS id, i%32 AS sold, i%4096 AS shipped FROM generate_series(0,8191) g(i)`)
	h.exec(`CREATE TABLE it_sfd_sold AS SELECT i AS id, i%2 AS season, DATE '2000-01-01' + CAST(i+3000 AS INTEGER) AS day FROM generate_series(0,31) g(i)`)
	h.exec(`CREATE TABLE it_sfd_ship AS SELECT i AS id, DATE '2000-01-01' + CAST(i AS INTEGER) AS day FROM generate_series(0,4095) g(i)`)
	const sql = `SELECT COUNT(*),SUM(f.id),SUM(s.id) FROM it_sfd_sales f
		JOIN it_sfd_sold d ON f.sold=d.id JOIN it_sfd_ship s ON f.shipped=s.id
		WHERE d.season=1 AND s.day>d.day+5`
	var count, sales, ships int64
	for i := int64(0); i < 8192; i++ {
		if i%2 == 1 && i%4096 > i%32+3005 {
			count++
			sales += i
			ships += i % 4096
		}
	}
	want := fmt.Sprintf("%d|%d|%d", count, sales, ships)
	var baseline int64
	for _, gate := range []string{"", "0", "1"} {
		t.Setenv("REDIS_ARROW_SNOWFLAKE_DATE_SIDEWAYS", gate)
		h.expectRows(sql, want)
		metrics := projectedJoinMetrics(t, h, sql)
		bounds, rows := metrics["snowflake_date_sideways_demands"], metrics["rows"]
		if gate != "1" {
			baseline = rows
			if bounds != 0 {
				t.Fatalf("disabled date demand recorded %d bounds", bounds)
			}
		} else if bounds != 1 || baseline-rows < 3007 {
			t.Fatalf("indexed date bound decoded %d of %d baseline rows with %d bounds; metrics %v", rows, baseline, bounds, metrics)
		}
		t.Logf("gate %q decoded %d rows and recorded %d date demands", gate, rows, bounds)
	}
}
