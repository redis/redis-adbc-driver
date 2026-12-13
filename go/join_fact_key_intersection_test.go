// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"os"
	"strings"
	"testing"
)

func TestDisjointJoinFactKeys(t *testing.T) {
	a := &starDimRows{ints: map[int64]starChain{1: {}, 2: {}}}
	b := &starDimRows{ints: map[int64]starChain{3: {}}}
	if !disjointJoinFactKeys(a, b) || !disjointJoinFactKeys(b, a) {
		t.Fatal("disjoint integer keys did not prove an empty intersection")
	}
	b.ints[2] = starChain{}
	if disjointJoinFactKeys(a, b) {
		t.Fatal("overlapping integer keys proved an empty intersection")
	}
	if disjointJoinFactKeys(a, nil) || disjointJoinFactKeys(a, &starDimRows{strs: map[string]starChain{"x": {}}}) {
		t.Fatal("unavailable or incompatible buckets proved an empty intersection")
	}
}

func TestSQLStreamJoinDisjointFactKeys(t *testing.T) {
	if os.Getenv("REDIS_URI") == "" || os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_URI and REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "")
	tables := []string{"it_fact_keys_fact", "it_fact_keys_dim", "it_fact_keys_source", "it_fact_keys_region"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec("CREATE TABLE it_fact_keys_fact (item_id BIGINT, region_id BIGINT, qty BIGINT)")
	h.exec(`INSERT INTO it_fact_keys_fact SELECT CAST(5 + (n % 2) * 2 AS BIGINT), 1, 1
		FROM generate_series(1, 128) s(n)`)
	h.exec("CREATE TABLE it_fact_keys_dim (item_id BIGINT, color VARCHAR)")
	h.exec("INSERT INTO it_fact_keys_dim VALUES (5,'other'), (7,'blue'), (7,'blue'), (NULL,'blue')")
	h.exec("CREATE TABLE it_fact_keys_source (item_id BIGINT, amount BIGINT)")
	h.exec("INSERT INTO it_fact_keys_source VALUES (5,10), (7,1), (NULL,10)")
	h.exec("CREATE TABLE it_fact_keys_region (id BIGINT, divisor BIGINT)")
	h.exec("INSERT INTO it_fact_keys_region VALUES (1,0), (2,1)")
	const query = `WITH c AS (SELECT item_id FROM it_fact_keys_source GROUP BY item_id HAVING SUM(amount) > 5)
		SELECT f.region_id, COUNT(*), SUM(f.qty) FROM it_fact_keys_fact f, it_fact_keys_region r, c, it_fact_keys_dim i
		WHERE f.region_id = r.id AND f.item_id = c.item_id AND f.item_id = i.item_id AND i.color = 'blue' GROUP BY f.region_id`
	const receipt = "streamed_join_empty_fact_keys"
	t.Setenv("REDIS_ARROW_JOIN_FACT_KEY_INTERSECTION", "0")
	h.expectRows(query)
	if got := projectedJoinMetrics(t, h, query)[receipt]; got != 0 {
		t.Fatalf("disabled proof short-circuited %d joins", got)
	}
	t.Setenv("REDIS_ARROW_JOIN_FACT_KEY_INTERSECTION", "1")
	h.expectRows(query)
	if got := projectedJoinMetrics(t, h, query)[receipt]; got != 1 {
		t.Fatalf("disjoint nonempty dimensions short-circuited %d joins, want one", got)
	}
	overlap := strings.Replace(query, "SUM(amount) > 5", "SUM(amount) > 0", 1)
	h.expectRows(overlap, "1|128|128")
	if got := projectedJoinMetrics(t, h, overlap)[receipt]; got != 0 {
		t.Fatalf("overlapping dimensions short-circuited %d joins", got)
	}
	effect := strings.Replace(query, " GROUP BY f.region_id", " AND 10 / r.divisor > 2 GROUP BY f.region_id", 1)
	for _, enabled := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_JOIN_FACT_KEY_INTERSECTION", enabled)
		if err := h.execErr(effect); err == nil || !strings.Contains(err.Error(), "division by zero") {
			t.Fatalf("proof gate %s returned %v, want division by zero", enabled, err)
		}
	}
}
