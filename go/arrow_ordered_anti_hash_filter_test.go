// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"testing"
)

func TestArrowAntiHashSortSupported(t *testing.T) {
	for _, gate := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_ORDERED_ANTI_HASHFILTER", gate)
		if !arrowAntiHashSortSupported(nil) {
			t.Fatal("unordered requests must retain existing eligibility")
		}
		if arrowAntiHashSortSupported([]sortKey{{field: rowIDField}}) != (gate == "1") {
			t.Fatalf("unexpected ascending row ID admission for gate %s", gate)
		}
		for _, order := range [][]sortKey{
			{{field: rowIDField, desc: true}},
			{{field: "score"}},
			{{field: rowIDField}, {field: "score"}},
		} {
			if arrowAntiHashSortSupported(order) {
				t.Fatalf("admitted unsupported order %v", order)
			}
		}
	}
}

func TestArrowOrderedAntiHashFilter(t *testing.T) {
	if os.Getenv("REDIS_ARROW_ANTI_HASHFILTER_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_ANTI_HASHFILTER_EXTERNAL_TEST=1 on Redis Software with ARROW.HASHFILTER.ANTIBITMAP")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_KEYSET", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_ANTI_HASHFILTER", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_ordered_anti_orders:o_custkey,o_orderkey")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, table := range []string{"it_ordered_anti_customer", "it_ordered_anti_orders"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_ordered_anti_customer (c_custkey BIGINT, c_phone VARCHAR(15), c_acctbal DECIMAL(15,2))")
	// Physical IDs increase as customer keys decrease. This makes any
	// accidental sorting by the correlation key visible in the output.
	h.exec(`INSERT INTO it_ordered_anti_customer
		SELECT x, CASE WHEN x%5=0 THEN '13-555-111' ELSE '31-555-222' END,
		x%1000 - 100 FROM generate_series(4000,1,-1) s(x)`)
	h.exec("CREATE TABLE it_ordered_anti_orders (o_custkey BIGINT, o_orderkey BIGINT)")
	h.exec(`INSERT INTO it_ordered_anti_orders SELECT (x%1500)*2, x
		FROM generate_series(1,48000) s(x) UNION ALL SELECT NULL,0`)
	const inner = `SELECT c_custkey, SUBSTRING(c_phone FROM 1 FOR 2) AS cntrycode, c_acctbal
		FROM it_ordered_anti_customer
		WHERE SUBSTRING(c_phone FROM 1 FOR 2) IN ('13','31','23','29','30','18','17')
		AND c_acctbal > (SELECT AVG(c_acctbal) FROM it_ordered_anti_customer
			WHERE c_acctbal > 0.00
			AND SUBSTRING(c_phone FROM 1 FOR 2) IN ('13','31','23','29','30','18','17'))
		AND NOT EXISTS (SELECT * FROM it_ordered_anti_orders WHERE o_custkey = c_custkey)`
	const grouped = "SELECT cntrycode, COUNT(*), SUM(c_acctbal) FROM (" + inner +
		") c GROUP BY cntrycode ORDER BY cntrycode"
	var keys []string
	var count, sum [2]int
	for k := 4000; k > 0; k-- {
		balance := k%1000 - 100
		if balance <= 450 || k < 3000 && k%2 == 0 {
			continue
		}
		keys = append(keys, strconv.Itoa(k))
		group := 1
		if k%5 == 0 {
			group = 0
		}
		count[group]++
		sum[group] += balance
	}
	want := []string{
		fmt.Sprintf("13|%d|%d.00", count[0], sum[0]),
		fmt.Sprintf("31|%d|%d.00", count[1], sum[1]),
	}
	var baselineBytes int64
	for _, gate := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_ORDERED_ANTI_HASHFILTER", gate)
		h.expectRows(grouped, want...)
		rows, _ := h.query("SELECT c_custkey FROM (" + inner + ") c")
		if !slices.Equal(keys, rows) {
			t.Fatalf("gate %s: ordered scan returned %d customer keys, want %d in row-ID order", gate, len(rows), len(keys))
		}
		m := projectedJoinMetrics(t, h, grouped)
		if gate == "0" {
			baselineBytes = m["ipc_bytes"]
			if m["segment_semijoin_hash_filtered_rows"] != 0 {
				t.Fatalf("disabled ordered anti filter ran: %v", m)
			}
		} else if m["segment_semijoin_hash_filtered_rows"] == 0 || m["ipc_bytes"] >= baselineBytes {
			t.Fatalf("ordered anti filter did not reduce IPC from %d bytes: %v", baselineBytes, m)
		}
		t.Logf("gate %s filtered %d rows and sent %d IPC bytes", gate, m["segment_semijoin_hash_filtered_rows"], m["ipc_bytes"])
	}
}
