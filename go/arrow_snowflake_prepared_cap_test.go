// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"os"
	"testing"
)

func TestPreparedSnowflakeCapKeepsNarrowing(t *testing.T) {
	meta := &tableMeta{Columns: []columnMeta{{Name: "ship.day", Type: typeDate}}}
	shape := &starShape{}
	if preparedSnowflakeLeafCanNarrow(shape, 0, meta, map[string]bool{"sold.day": true}) {
		t.Fatal("an unrelated residual made the leaf look filtered")
	}
	if !preparedSnowflakeLeafCanNarrow(shape, 0, meta, map[string]bool{"ship.day": true}) {
		t.Fatal("a date-sideways target was considered unfiltered")
	}
	shape.crossKeys = []snowflakeCrossKey{{a: 0, b: 1}}
	if !preparedSnowflakeLeafCanNarrow(shape, 0, meta, nil) ||
		!preparedSnowflakeLeafCanNarrow(shape, 1, meta, nil) || preparedSnowflakeLeafCanNarrow(shape, 2, meta, nil) {
		t.Fatal("a cross equality did not protect both of its possible narrowing targets")
	}
}

func TestSQLPreparedSnowflakeCapProof(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_STAR_JOIN", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_cap_fact:id,k,amt")
	oldMinimum := snowflakeMinFactRows
	snowflakeMinFactRows = 1
	t.Cleanup(func() { snowflakeMinFactRows = oldMinimum })
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1", OptionStringAggregatePushdown: PushdownExact,
	}))
	tables := []string{"it_cap_fact", "it_cap_dim", "it_cap_returns"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_cap_fact AS SELECT i AS id, i%32 AS k, i%11 AS amt FROM generate_series(0,16383) g(i)`)
	h.exec(`CREATE TABLE it_cap_dim AS SELECT i AS id FROM generate_series(0,31) g(i)`)
	h.exec(`CREATE TABLE it_cap_returns AS SELECT i AS id FROM generate_series(0,8999) g(i)`)
	const query = `SELECT COUNT(*),SUM(f.amt),COUNT(r.id) FROM it_cap_fact f
		JOIN it_cap_dim d ON f.k=d.id LEFT JOIN it_cap_returns r ON f.id=r.id`
	var total int
	for i := 0; i < 16384; i++ {
		total += i % 11
	}
	var baselineRows int64
	for _, gate := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_PREPARED_SNOWFLAKE_CAP_PROOF", gate)
		h.expectRows(query, fmt.Sprintf("16384|%d|9000", total))
		m := projectedJoinMetrics(t, h, query)
		skips, hits, rows := m["prepared_snowflake_cap_skips"], m["prepared_snowflake_cap_hits"], m["rows"]
		if gate == "0" {
			baselineRows = rows
			if skips != 0 || hits != 1 {
				t.Fatalf("expected one prepared attempt to hit its cap, got skips=%d hits=%d, metrics %v", skips, hits, m)
			}
		} else if skips != 1 || hits != 0 || baselineRows-rows < arrowFilterKeys {
			t.Fatalf("expected one proven skip and at least %d fewer decoded rows, got skips=%d hits=%d rows=%d baseline=%d", arrowFilterKeys, skips, hits, rows, baselineRows)
		}
		t.Logf("gate %s recorded %d skips, %d cap hits and decoded %d rows", gate, skips, hits, rows)
	}
	const narrowed = query + " AND r.id<16"
	h.expectRows(narrowed, fmt.Sprintf("16384|%d|16", total))
	m := projectedJoinMetrics(t, h, narrowed)
	if m["prepared_snowflake_cap_skips"] != 0 || m["prepared_snowflake_cap_hits"] != 0 || m["managed_star_join_plans"] != 1 {
		t.Fatalf("the eligible filtered dimension must retain prepared module execution: %v", m)
	}
}
