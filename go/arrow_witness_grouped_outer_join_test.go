// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestArrowWitnessGroupedOuterJoin(t *testing.T) {
	if os.Getenv("REDIS_ARROW_KEY_WITNESS_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_KEY_WITNESS_EXTERNAL_TEST=1 on Redis Software with ARROW.SEGMENT.KEYWITNESS and TABLEJOIN PLAN.V5")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_group_witness_line:k,v,l,r;"+
		"public.it_group_witness_supp:k,n,name:text;public.it_group_witness_order:k,status:text;"+
		"public.it_group_witness_nation:k,name:text")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, table := range []string{"it_group_witness_line", "it_group_witness_supp", "it_group_witness_order", "it_group_witness_nation"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_group_witness_line (k BIGINT, v BIGINT, l DATE, r DATE)")
	h.exec("CREATE TABLE it_group_witness_supp (k BIGINT, n BIGINT, name VARCHAR)")
	h.exec("CREATE TABLE it_group_witness_order (k BIGINT, status VARCHAR)")
	h.exec("CREATE TABLE it_group_witness_nation (k BIGINT, name VARCHAR)")
	h.exec(`INSERT INTO it_group_witness_line
		SELECT x, 1, DATE '1995-01-03', DATE '1995-01-02' FROM generate_series(0,2047) s(x)
		UNION ALL SELECT x, 1, DATE '1995-01-03', DATE '1995-01-02' FROM generate_series(0,2047) s(x) WHERE x%7=0
		UNION ALL SELECT x, 2, CASE WHEN x%5=0 THEN DATE '1995-01-03' ELSE DATE '1995-01-01' END,
			DATE '1995-01-02' FROM generate_series(0,2047) s(x) WHERE x%13<>0
		UNION ALL SELECT 1,NULL,DATE '1995-01-03',DATE '1995-01-02'
		UNION ALL SELECT NULL,1,DATE '1995-01-03',DATE '1995-01-02'
		UNION ALL SELECT 2,2,NULL,DATE '1995-01-02'`)
	h.exec("INSERT INTO it_group_witness_supp VALUES (1,1,'west'),(1,1,'west'),(1,1,NULL),(2,2,'outside'),(NULL,1,'bad')")
	h.exec(`INSERT INTO it_group_witness_order
		SELECT x,CASE WHEN x%3=0 THEN 'O' ELSE 'F' END FROM generate_series(0,2047) s(x)
		UNION ALL SELECT x,'F' FROM generate_series(0,2047) s(x) WHERE x%3<>0 AND x%11=0`)
	h.exec("INSERT INTO it_group_witness_nation VALUES (1,'inside'),(2,'outside')")
	const query = `SELECT s.name, COUNT(*) FROM it_group_witness_supp s, it_group_witness_line l,
		it_group_witness_order o, it_group_witness_nation n
		WHERE o.status='F' AND n.name='inside' AND s.n=n.k AND o.k=l.k AND s.k=l.v AND l.l>l.r
		  AND EXISTS (SELECT 1 FROM it_group_witness_line a WHERE a.k=l.k AND a.v<>l.v)
		  AND NOT EXISTS (SELECT 1 FROM it_group_witness_line b WHERE b.k=l.k AND l.v<>b.v AND b.l>b.r)
		GROUP BY s.name ORDER BY s.name NULLS FIRST`
	want := 0
	for key := 0; key < 2048; key++ {
		if key%3 == 0 || key%5 == 0 || key%13 == 0 {
			continue
		}
		lines, orders := 1, 1
		if key%7 == 0 {
			lines++
		}
		if key%11 == 0 {
			orders++
		}
		want += lines * orders
	}
	t.Setenv("REDIS_ARROW_GROUP_WITNESS_OUTER", "0")
	h.expectRows(query, fmt.Sprintf("NULL|%d", want), fmt.Sprintf("west|%d", want*2))
	baseline := projectedJoinMetrics(t, h, query)
	t.Setenv("REDIS_ARROW_GROUP_WITNESS_OUTER", "1")
	t.Setenv("REDIS_ARROW_NATIVE_WITNESS_JOIN", "0")
	t.Setenv("REDIS_ARROW_COMPACT_WITNESS_COUNTS", "0")
	h.expectRows(query, fmt.Sprintf("NULL|%d", want), fmt.Sprintf("west|%d", want*2))
	candidate := projectedJoinMetrics(t, h, query)
	if baseline["segment_witness_outer_groups"] != 0 ||
		candidate["segment_witness_outer_groups"] == 0 ||
		candidate["segment_witness_outer_rows"] <= candidate["segment_witness_outer_groups"] ||
		candidate["managed_join_column_comparisons"] != 1 ||
		candidate["segment_semijoin_witness_pages"] == 0 ||
		candidate["rows"] >= baseline["rows"] {
		t.Fatalf("grouped reduction did not reduce decoded rows or preserve projected witnesses: before=%v after=%v", baseline, candidate)
	}
	t.Logf("decoded %d → %d rows, %d counted input rows → %d witness groups", baseline["rows"], candidate["rows"],
		candidate["segment_witness_outer_rows"], candidate["segment_witness_outer_groups"])
	t.Setenv("REDIS_ARROW_COMPACT_WITNESS_COUNTS", "1")
	h.expectRows(query, fmt.Sprintf("NULL|%d", want), fmt.Sprintf("west|%d", want*2))
	compact := projectedJoinMetrics(t, h, query)
	if candidate["compact_witness_count_rows"] != 0 ||
		compact["compact_witness_count_rows"] != candidate["segment_witness_outer_groups"] ||
		compact["segment_semijoin_witness_pages"] != candidate["segment_semijoin_witness_pages"] ||
		compact["segment_witness_outer_rows"] != candidate["segment_witness_outer_rows"] {
		t.Fatalf("compact witness counts did not consume the same projected inputs: before=%v after=%v", candidate, compact)
	}
	t.Logf("merged %d witness groups without intermediate row maps", compact["compact_witness_count_rows"])

	t.Setenv("REDIS_ARROW_NATIVE_WITNESS_JOIN", "1")
	h.expectRows(query, fmt.Sprintf("NULL|%d", want), fmt.Sprintf("west|%d", want*2))
	if os.Getenv("REDIS_ARROW_NATIVE_WITNESS_JOIN_EXTERNAL_TEST") == "1" {
		native := projectedJoinMetrics(t, h, query)
		if native["native_witness_join_plans"] != 1 || native["native_witness_join_pages"] < 1 ||
			native["native_witness_join_pruned_rows"] < 1 || native["native_witness_join_state_bytes"] < 1 ||
			native["native_witness_join_partial_groups"] >= candidate["segment_witness_outer_groups"] ||
			native["segment_semijoin_witness_pages"] != 0 {
			t.Fatalf("native join did not complete the same witnesses before grouping: before=%v after=%v", candidate, native)
		}
		other := strings.Replace(query, "b.l>b.r", "b.l>=b.r", 1)
		h.expectRows(other, fmt.Sprintf("NULL|%d", want), fmt.Sprintf("west|%d", want*2))
		if changed := projectedJoinMetrics(t, h, other); changed["native_witness_join_plans"] != 0 ||
			changed["segment_semijoin_witness_pages"] == 0 {
			t.Fatalf("a different witness comparison must retain the existing plan: %v", changed)
		}
		t.Logf("native merged %d partial groups, pruned %d probes and used %d state bytes",
			native["native_witness_join_partial_groups"], native["native_witness_join_pruned_rows"],
			native["native_witness_join_state_bytes"])
	}
}
