// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"os"
	"testing"
)

func TestSnowflakeDimensionBoundsExactJoin(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on a Redis Software fixture with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_STAR_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "0")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_bounds_fact:ship,buy,id;public.it_bounds_date:k,bucket")
	for _, table := range []string{"it_bounds_fact", "it_bounds_date", "it_bounds_bucket"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	minimum := snowflakeMinFactRows
	snowflakeMinFactRows = 1
	t.Cleanup(func() { snowflakeMinFactRows = minimum })
	h.exec(`CREATE TABLE it_bounds_fact (ship BIGINT, buy BIGINT, id BIGINT)`)
	h.exec(`INSERT INTO it_bounds_fact SELECT 500+i%1000, 8192+i%512, i
		FROM generate_series(0,32767) AS v(i) UNION ALL SELECT NULL, 8192, -1`)
	h.exec(`CREATE TABLE it_bounds_date (k BIGINT, bucket BIGINT)`)
	h.exec(`INSERT INTO it_bounds_date SELECT i,i%5 FROM generate_series(0,16383) AS v(i)`)
	h.exec("CREATE TABLE it_bounds_bucket (k BIGINT)")
	h.exec("INSERT INTO it_bounds_bucket VALUES (0),(1),(2),(3),(4)")
	const query = `SELECT COUNT(*),SUM(f.ship),SUM(f.buy)
		FROM it_bounds_fact f JOIN it_bounds_date ship ON f.ship=ship.k
		JOIN it_bounds_bucket w ON ship.bucket=w.k
		JOIN it_bounds_date buy ON f.buy=buy.k`
	var ship, buy int64
	for i := int64(0); i < 32768; i++ {
		ship += 500 + i%1000
		buy += 8192 + i%512
	}
	want := fmt.Sprintf("32768|%d|%d", ship, buy)
	var fallbackRows int64
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_SNOWFLAKE_DIMENSION_BOUNDS", mode)
		h.expectRows(query, want)
		m := projectedJoinMetrics(t, h, query)
		if mode == "0" {
			if m["snowflake_dimension_bounds"] != 0 {
				t.Fatalf("disabled bound gate emitted counters: %v", m)
			}
			fallbackRows = m["rows"]
		} else {
			t.Logf("exact bounds %d, decoded rows %d -> %d", m["snowflake_dimension_bounds"], fallbackRows, m["rows"])
			if m["snowflake_dimension_bounds"] != 4 || m["rows"] >= fallbackRows {
				t.Fatalf("expected four bounds and fewer decoded rows than %d, got %v", fallbackRows, m)
			}
		}
	}
	// The inferred inclusive lower bound cannot relax a user predicate.
	var strictCount, strictShip, strictBuy int64
	for i := int64(0); i < 32768; i++ {
		if i%1000 != 0 {
			strictCount++
			strictShip += 500 + i%1000
			strictBuy += 8192 + i%512
		}
	}
	const left = `SELECT COUNT(*),COUNT(ship.k),SUM(f.buy)
		FROM it_bounds_fact f LEFT JOIN it_bounds_date ship ON f.ship=ship.k
		JOIN it_bounds_date buy ON f.buy=buy.k`
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_SNOWFLAKE_DIMENSION_BOUNDS", mode)
		h.expectRows(query+" WHERE ship.k>500", fmt.Sprintf("%d|%d|%d", strictCount, strictShip, strictBuy))
		h.expectRows(left, fmt.Sprintf("32769|32768|%d", buy+8192))
		h.expectError(query+" WHERE 1/(f.id-1)>0", "division by zero")
	}

}
