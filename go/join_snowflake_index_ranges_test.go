// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"os"
	"testing"
)

func TestSQLParallelSnowflakeIndexRanges(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a Redis Software fixture with the Arrow module")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_STAR_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "0")
	oldFact, oldDimension := snowflakeMinFactRows, snowflakeParallelDimensionRows
	snowflakeMinFactRows, snowflakeParallelDimensionRows = 16384, 8192
	t.Cleanup(func() { snowflakeMinFactRows, snowflakeParallelDimensionRows = oldFact, oldDimension })
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "2",
	}))
	tables := []string{"it_psr_fact", "it_psr_dim", "it_psr_link", "it_psr_class"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_psr_fact AS SELECT i AS id, i%8192 AS dim_id,
		i%32 AS link_id FROM generate_series(0,32767) g(i)`)
	h.exec(`CREATE TABLE it_psr_dim AS SELECT i AS id, i%4 AS band,
		i%13 AS amount FROM generate_series(0,8191) g(i)`)
	h.exec(`CREATE TABLE it_psr_link AS SELECT i AS id, i%3 AS class_id FROM generate_series(0,31) g(i)`)
	h.exec(`CREATE TABLE it_psr_class AS SELECT i AS id FROM generate_series(0,2) g(i)`)
	const sql = `SELECT COUNT(*), SUM(f.id), SUM(d.amount) FROM it_psr_fact f
		JOIN it_psr_dim d ON f.dim_id=d.id JOIN it_psr_link l ON f.link_id=l.id
		JOIN it_psr_class c ON l.class_id=c.id WHERE d.band=1`
	var count, factSum, dimSum int64
	for i := int64(0); i < 32768; i++ {
		if i%4 == 1 {
			count++
			factSum += i
			dimSum += (i % 8192) % 13
		}
	}
	want := fmt.Sprintf("%d|%d|%d", count, factSum, dimSum)
	var baselineRows int64
	for _, gate := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_PARALLEL_SNOWFLAKE_INDEX_RANGES", gate)
		h.expectRows(sql, want)
		metrics := projectedJoinMetrics(t, h, sql)
		chunks, rows := metrics["parallel_snowflake_candidate_chunks"], metrics["rows"]
		if (chunks > 0) != (gate == "1") {
			t.Fatalf("gate %s recorded %d indexed chunks, diagnostics %v", gate, chunks, metrics)
		}
		if gate == "0" {
			baselineRows = rows
		} else if baselineRows-rows < 8192-2048 {
			t.Fatalf("indexed scan decoded %d of %d baseline rows, want to avoid at least 6144", rows, baselineRows)
		}
		t.Logf("gate %s decoded %d rows through %d indexed chunks", gate, rows, chunks)
	}
}
