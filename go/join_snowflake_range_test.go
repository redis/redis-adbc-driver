// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"os"
	"testing"
)

func TestSnowflakeProjectedRangeRequiresCompleteGeneration(t *testing.T) {
	const id = "012345678901234567890123456789ab"
	n := int64(3)
	column := columnMeta{Name: "sales.quantity", Field: "quantity", Type: typeInt32}
	projection := &arrowSegmentProjection{
		Data: id, Filter: "item", Scales: map[string]int32{"item": 0, "quantity": 0},
		Pages: []arrowSegmentBounds{
			{Rows: 2, HasFilter: true, Min: 1, Max: 2, IntegerBounds: map[string]arrowSegmentIntegerBounds{"quantity": {Min: 7, Max: 35}}},
			{Rows: 1, HasFilter: true, Min: 3, Max: 3, IntegerBounds: map[string]arrowSegmentIntegerBounds{"quantity": {Min: 100, Max: 100}}},
		},
	}
	meta := &tableMeta{KeyPrefix: snapshotRows(id), SnapshotRows: &n, SnapshotArrow: projection}
	for maximum, want := range map[bool]int64{false: 7, true: 100} {
		if value, ok := projectedSnowflakeRange(meta, column, maximum); !ok || value != want {
			t.Fatalf("maximum %v: got %d, %v, want %d", maximum, value, ok, want)
		}
	}
	meta.SnapshotOverlay = true
	if _, ok := projectedSnowflakeRange(meta, column, true); ok {
		t.Fatal("overlay does not have a single complete generation")
	}
	meta.SnapshotOverlay = false
	meta.KeyPrefix = snapshotRows("ffffffffffffffffffffffffffffffff")
	if _, ok := projectedSnowflakeRange(meta, column, true); ok {
		t.Fatal("accepted bounds for another generation")
	}
	meta.KeyPrefix = snapshotRows(id)
	n++
	if _, ok := projectedSnowflakeRange(meta, column, true); ok {
		t.Fatal("accepted partial row coverage")
	}
	n--
	delete(projection.Pages[1].IntegerBounds, "quantity")
	if _, ok := projectedSnowflakeRange(meta, column, true); ok {
		t.Fatal("accepted a page with no bound for the source column")
	}
}

func TestSnowflakePreparedRangeIgnoresNullAndPreservesStrictness(t *testing.T) {
	source := &ColumnRef{Name: "d.quantity"}
	target := &ColumnRef{Name: "f.quantity"}
	demands, ok := snowflakeRangeDemands(&Binary{Op: "<", L: target, R: source})
	if !ok || len(demands) != 2 || demands[0].op != "<" || demands[0].target != target ||
		demands[1].op != ">" || demands[1].target != source {
		t.Fatalf("invalid mirrored demands: %+v (%v)", demands, ok)
	}
	if demands[0].predicate(math.MaxInt64) != nil {
		t.Fatal("rounded an out-of-range integer into an index bound")
	}
	rows := newStarDimRows()
	for i, value := range []Value{nullValue(typeInt32), intValue(typeInt32, 3), intValue(typeInt32, -1), intValue(typeInt32, 7)} {
		rows.add(map[string]Value{"d.key": intValue(typeInt64, int64(i)), source.Name: value}, []string{"d.key"}, nil)
	}
	for maximum, want := range map[bool]int64{true: 7, false: -1} {
		bound, ok, err := preparedSnowflakeRange(context.Background(), rows, source.Name, maximum)
		if err != nil || !ok || bound != want {
			t.Fatalf("maximum %v: got %d, %v, %v, want %d", maximum, bound, ok, err, want)
		}
	}
	filter := demands[0].predicate(7)
	if b := filter.(*Binary); b.Op != "<" || b.R.(*Literal).V.I != 7 || !b.starRangeDemand {
		t.Fatalf("lost strict candidate bound: %+v", b)
	}
	if _, ok := snowflakeRangeDemands(&Binary{Op: "<", L: &ColumnRef{Name: "outer", Outer: 1}, R: source}); ok {
		t.Fatal("passed a correlated column into a fact bound")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := preparedSnowflakeRange(cancelled, rows, source.Name, true); err == nil {
		t.Fatal("cancelled extrema read succeeded")
	}
}

func TestSnowflakeProjectedJoinRange(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a Redis Software fixture with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_STAR_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_snowrange_q:k,cap")
	for _, table := range []string{"it_snowrange_f", "it_snowrange_d", "it_snowrange_q"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	oldMinimum := snowflakeMinFactRows
	snowflakeMinFactRows = 1
	t.Cleanup(func() { snowflakeMinFactRows = oldMinimum })
	h.exec(`CREATE TABLE it_snowrange_f AS SELECT * FROM (VALUES
		(1,CAST(3 AS INTEGER)),(1,CAST(6 AS INTEGER)),(1,CAST(10 AS INTEGER)),
		(1,CAST(NULL AS INTEGER)),(2,CAST(5 AS INTEGER)),(3,CAST(7 AS INTEGER))) vals(k,qty)`)
	h.exec(`CREATE TABLE it_snowrange_d AS SELECT * FROM (VALUES (1,4),(2,5),(3,6)) vals(k,cap_key)`)
	h.exec(`CREATE TABLE it_snowrange_q AS SELECT * FROM (VALUES
		(4,CAST(6 AS BIGINT)),(5,CAST(NULL AS BIGINT)),(6,CAST(9 AS BIGINT))) vals(k,cap)`)
	const inner = `SELECT COUNT(*),SUM(f.qty) FROM it_snowrange_f f JOIN it_snowrange_d d ON f.k=d.k
		JOIN it_snowrange_q q ON d.cap_key=q.k WHERE f.qty<q.cap`
	t.Setenv("REDIS_ARROW_SNOWFLAKE_RANGE_FILTER", "0")
	h.expectRows(inner, "2|10")
	if got := projectedJoinMetrics(t, h, inner)["snowflake_range_demands"]; got != 0 {
		t.Fatalf("disabled range path applied %d bound(s)", got)
	}
	t.Setenv("REDIS_ARROW_SNOWFLAKE_RANGE_FILTER", "1")
	h.expectRows(inner, "2|10")
	if got := projectedJoinMetrics(t, h, inner)["snowflake_range_demands"]; got != 1 {
		t.Fatalf("expected the counter for the safe range, got %d", got)
	}
	const outer = `SELECT f.k,f.qty,q.cap FROM it_snowrange_f f JOIN it_snowrange_d d ON f.k=d.k
		LEFT JOIN it_snowrange_q q ON d.cap_key=q.k AND f.qty<q.cap ORDER BY f.k,f.qty NULLS LAST`
	h.expectRows(outer, "1|3|6", "1|6|NULL", "1|10|NULL", "1|NULL|NULL", "2|5|NULL", "3|7|9")
	if got := projectedJoinMetrics(t, h, outer)["snowflake_range_demands"]; got != 0 {
		t.Fatalf("outer ON predicate supplied %d bound(s)", got)
	}
}
