// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"math"
	"os"
	"reflect"
	"strings"
	"testing"
)

const sharedCTERankNeighborSQL = `WITH v1 AS (
	SELECT p,CAST(n AS BIGINT) rn,label FROM (VALUES
		('P',1,'lag-a'),('P',1,'lag-b'),('P',2,'center'),('P',3,'lead-a'),('P',3,NULL),
		('P',NULL,'null-rank'),(NULL,1,'null-key-lag'),(NULL,2,'null-key-center'),(NULL,3,'null-key-lead'),
		('p',2,'different-case')) d(p,n,label))
	SELECT a.label,b.label,c.label FROM v1 a,v1 b,v1 c
	WHERE a.p=b.p AND a.p=c.p AND a.rn=b.rn+1 AND a.rn=c.rn-1`

func TestSharedCTERankNeighborBinding(t *testing.T) {
	for _, tc := range []struct {
		name, sql string
		want      bool
	}{
		{"normal", sharedCTERankNeighborSQL, true},
		{"reversed equality operands", strings.Replace(sharedCTERankNeighborSQL, "a.rn=c.rn-1", "c.rn-1=a.rn", 1), true},
		{"larger shift", strings.Replace(sharedCTERankNeighborSQL, "b.rn+1", "b.rn+2", 1), false},
		{"same shift", strings.Replace(sharedCTERankNeighborSQL, "c.rn-1", "c.rn+1", 1), false},
		{"additional predicate", sharedCTERankNeighborSQL + " AND a.label='center'", false},
		{"computed projection", strings.Replace(sharedCTERankNeighborSQL, "a.label,b.label,c.label", "LOWER(a.label),b.label,c.label", 1), false},
		{"order and limit", sharedCTERankNeighborSQL + " ORDER BY a.label LIMIT 2", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, plan := deferredTestPlan(t, tc.sql)
			got := bindSharedCTERankNeighbors(plan, scanRequest{meta: plan.meta, where: wherePlan{residual: plan.sel.Where}})
			if (got != nil) != tc.want {
				t.Fatalf("unexpected positional admission: %v", got != nil)
			}
		})
	}
}

func TestSharedCTERankNeighborRows(t *testing.T) {
	_, plan := deferredTestPlan(t, sharedCTERankNeighborSQL)
	req := scanRequest{meta: plan.meta, where: wherePlan{residual: plan.sel.Where}}
	b := bindSharedCTERankNeighbors(plan, req)
	if b == nil {
		t.Fatal("ordinary materialized shared CTE was refused")
	}
	rows, used, err := b.run(t.Context())
	want := [][]Value{
		{stringValue("center"), stringValue("lag-a"), stringValue("lead-a")},
		{stringValue("center"), stringValue("lag-a"), nullValue(typeString)},
		{stringValue("center"), stringValue("lag-b"), stringValue("lead-a")},
		{stringValue("center"), stringValue("lag-b"), nullValue(typeString)},
	}
	if err != nil || !used || len(rows) != len(want) {
		t.Fatalf("rows=%v used=%t err=%v", rows, used, err)
	}
	for i, row := range rows {
		for j, value := range row {
			if value.Null != want[i][j].Null || value.S != want[i][j].S {
				t.Fatalf("wrong null, duplicate, or scan order at row %d column %d: %+v", i, j, value)
			}
		}
	}
	for _, value := range []int64{math.MinInt64, math.MaxInt64, int64(len(b.input) + 1)} {
		invalid := *b
		invalid.input = append([][]Value(nil), b.input...)
		invalid.input[0] = append([]Value(nil), b.input[0]...)
		invalid.input[0][b.rank] = intValue(typeInt64, value)
		if rows, used, err := invalid.run(t.Context()); used || len(rows) != 0 || err != nil {
			t.Fatalf("rank outside the bounded domain should fall back: %v, %t, %v", rows, used, err)
		}
	}
	tooMany := *b
	tooMany.input = nil
	for repeat := 0; repeat < 100; repeat++ {
		tooMany.input = append(tooMany.input, b.input[:5]...)
	}
	if rows, used, err := tooMany.run(t.Context()); used || len(rows) != 0 || err != nil {
		t.Fatalf("duplicate fanout should fall back before output: %d, %t, %v", len(rows), used, err)
	}
}

func TestArrowSharedCTERankNeighbors(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" || os.Getenv("REDIS_URI") == "" {
		t.Skip("requires an Arrow backend fixture")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv(sharedCTERankNeighborsOption, "0")
	want, _ := h.query(sharedCTERankNeighborSQL)
	t.Setenv(sharedCTERankNeighborsOption, "1")
	got, _ := h.query(sharedCTERankNeighborSQL)
	if len(want) != 4 || !reflect.DeepEqual(got, want) {
		t.Fatalf("shared CTE result or scan order changed: %v vs %v", got, want)
	}
	if m := projectedJoinMetrics(t, h, sharedCTERankNeighborSQL); m["shared_cte_rank_neighbor_plans"] != 1 ||
		m["shared_cte_rank_neighbor_input_rows"] != 10 || m["shared_cte_rank_neighbor_output_rows"] != 4 {
		t.Fatalf("expected exactly one shared window join: %v", m)
	}
}
