// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"strings"
	"testing"
)

func TestStreamedDistinctJoinAnti(t *testing.T) {
	if os.Getenv("REDIS_ARROW_TABLE_JOIN_V4_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_TABLE_JOIN_V4_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	for _, table := range []string{"it_distinct_anti_part", "it_distinct_anti_supply", "it_distinct_anti_supplier"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_distinct_anti_part (k BIGINT, brand VARCHAR, kind VARCHAR, sz INTEGER)")
	h.exec("CREATE TABLE it_distinct_anti_supply (k BIGINT, sk BIGINT)")
	h.exec("CREATE TABLE it_distinct_anti_supplier (sk BIGINT, comment VARCHAR)")
	h.exec(`INSERT INTO it_distinct_anti_part VALUES
		(1,'A','REGULAR',3),(2,'A','REGULAR',3),(3,'B','REGULAR',9),
		(4,'X','REGULAR',3),(5,'A','MEDIUM POLISHED LATHE',3),
		(6,'A','REGULAR',8),(7,NULL,'REGULAR',3)`)
	h.exec(`INSERT INTO it_distinct_anti_supply VALUES
		(1,7),(1,7),(1,8),(1,11),(1,NULL),(2,8),(2,9),(2,11),(2,NULL),
		(3,NULL),(4,8),(5,12),(6,13),(7,14)`)
	h.exec(`INSERT INTO it_distinct_anti_supply SELECT 2,9 FROM generate_series(1,800)`)
	h.exec(`INSERT INTO it_distinct_anti_supplier VALUES
		(11,'Customer unresolved Complaints'),(11,'Customer repeat Complaints'),(NULL,'Contains NULL exclusion')`)

	const query = `SELECT p.brand,p.kind,p.sz,COUNT(DISTINCT ps.sk)
		FROM it_distinct_anti_part p,it_distinct_anti_supply ps
		WHERE p.k=ps.k AND p.brand<>'X' AND p.kind NOT LIKE 'MEDIUM POLISHED%'
		  AND p.sz IN (3,9) AND ps.sk NOT IN
		    (SELECT s.sk FROM it_distinct_anti_supplier s WHERE s.comment LIKE '%Customer%Complaints%')
		GROUP BY p.brand,p.kind,p.sz ORDER BY 1,2,3`
	empty := strings.Replace(query, "%Customer%Complaints%", "%Absent%", 1)
	null := strings.Replace(query, "%Customer%Complaints%", "%NULL%", 1)
	for _, option := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_STREAMED_DISTINCT_ANTI", option)
		h.expectRows(query, "A|REGULAR|3|3")
		h.expectRows(empty, "A|REGULAR|3|4", "B|REGULAR|9|0")
		h.expectRows(null)
		metrics := projectedJoinMetrics(t, h, query)
		if (metrics["streamed_distinct_keys"] == 3) != (option == "1") {
			t.Fatalf("streamed typed distinct path with option %s: %v", option, metrics)
		}
	}
}
