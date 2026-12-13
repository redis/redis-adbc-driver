// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestFixedWidthFullJoinMatchesLegacy(t *testing.T) {
	const rows = 1024
	keys := []equiPair{
		{left: &ColumnRef{Name: "left.k"}, right: &ColumnRef{Name: "right.k"}},
		{left: &ColumnRef{Name: "left.d"}, right: &ColumnRef{Name: "right.d"}},
	}
	left, right := make([]map[string]Value, rows), make([]map[string]Value, rows)
	for i := range rows {
		left[i] = map[string]Value{"left.k": intValue(typeInt64, int64(i%900)),
			"left.d": intValue(typeDate, int64(i%113-57)), "left.id": intValue(typeInt64, int64(i)),
		}
		right[i] = map[string]Value{"right.k": intValue(typeInt32, int64(i%900)),
			"right.d": intValue(typeDate, int64(i%113-57)), "right.id": intValue(typeInt64, int64(i)),
		}
	}
	right[3]["right.d"] = nullValue(typeDate)
	delete(left[4], "left.k")
	right[500]["right.k"], right[500]["right.d"] = right[5]["right.k"], right[5]["right.d"]
	metrics := &arrowHashScanMetrics{}
	env := &evalEnv{
		ctx: context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics),
		types: map[string]ColType{"left.k": typeInt64, "right.k": typeInt32,
			"left.d": typeDate, "right.d": typeDate, "left.id": typeInt64, "right.id": typeInt64},
	}
	e := &executor{}
	filters := []Expr{&Binary{Op: "<", L: &ColumnRef{Name: "right.id"}, R: &Literal{V: intValue(typeInt64, 800)}}}
	t.Setenv("REDIS_FIXED_WIDTH_FULL_JOIN", "0")
	want, err := e.joinRows(env, "FULL", left, right, keys, filters)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("REDIS_FIXED_WIDTH_FULL_JOIN", "1")
	got, err := e.joinRows(env, "FULL", left, right, keys, filters)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("changed FULL join output or order, got %d rows and %v, want %d rows", len(got), err, len(want))
	}
	if got := metrics.fixedWidthFullJoinRows.Load(); got != rows*2 {
		t.Fatalf("fixed-width receipt = %d, want %d", got, rows*2)
	}
	right[3]["right.d"] = stringValue("1990-01-01")
	if index, err := buildFixedWidthFullIndex(env, left, right, keys); err != nil || index != nil {
		t.Fatalf("unexpected index for heterogeneous input, error %v", err)
	}
}

func TestSQLFixedWidthFullJoin(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 with the Arrow Software fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	const query = `WITH l AS (
		SELECT i AS lk, DATE '2000-01-01' + CAST(i%32 AS INTEGER) AS ld, i AS lv
		FROM generate_series(0,32767) g(i)), r AS (
		SELECT i AS rk, DATE '2000-01-01' + CAST(i%32 AS INTEGER) AS rd, i AS rv
		FROM generate_series(8192,40959) g(i))
		SELECT COUNT(*), COUNT(lv), COUNT(rv), SUM(COALESCE(lv,0)+COALESCE(rv,0))
		FROM l FULL JOIN r ON lk=rk AND ld=rd`
	const total = int64(32768) * (32767 + 8192 + 40959) / 2
	want := []string{"40960", "32768", "32768", fmt.Sprint(total)}
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	if err := stmt.SetSqlQuery(h.ctx, query); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_FIXED_WIDTH_FULL_JOIN", mode)
		reader, _, err := stmt.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for reader.Next() {
			batch := reader.RecordBatch()
			for col := range int(batch.NumCols()) {
				got = append(got, batch.Column(col).ValueStr(0))
			}
		}
		err = reader.Err()
		reader.Release()
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("gate %s got %v, %v, want %v", mode, got, err, want)
		}
		raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
		if err != nil {
			t.Fatal(err)
		}
		var metrics map[string]int64
		if err := json.Unmarshal([]byte(raw), &metrics); err != nil {
			t.Fatal(err)
		}
		var wantRows int64
		if mode == "1" {
			wantRows = 65536
		}
		if metrics["fixed_width_full_join_rows"] != wantRows {
			t.Fatalf("gate %s yielded unexpected metrics %s", mode, raw)
		}
	}
}
