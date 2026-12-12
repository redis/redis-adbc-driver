// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestArrowSegmentFactReduceResults(t *testing.T) {
	if os.Getenv("REDIS_ARROW_FACTREDUCE_TEST") != "1" {
		t.Skip("set REDIS_ARROW_FACTREDUCE_TEST=1 with REDIS_URI for an Arrow segment module database")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_fact_reduce:day,units,price,label")
	h.exec("DROP TABLE IF EXISTS it_fact_reduce")
	t.Cleanup(func() { h.exec("DROP TABLE it_fact_reduce") })
	h.exec(`CREATE TABLE it_fact_reduce AS SELECT CAST(d AS BIGINT) AS day,
		CAST(q AS BIGINT) AS units, CAST(p AS DECIMAL(7,2)) AS price, label
		FROM (VALUES (1,2,3.50,'A'),(2,3,2.10,'A'),(3,3,NULL,'A'),
		(4,-1,1.50,NULL),(5,2,NULL,'B'),(6,9,1.25,'X')) v(d,q,p,label)`)

	const query = `SELECT label, COUNT(*), COUNT(price), SUM(units*price)
		FROM it_fact_reduce WHERE day < 6 GROUP BY label ORDER BY label NULLS LAST`
	want := []string{"A|3|2|13.30", "B|1|0|NULL", "NULL|1|1|-1.50"}

	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	if err := stmt.SetSqlQuery(h.ctx, query); err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_SEGMENT_FACTREDUCE", enabled)
		h.expectRows(query, want...)
		reader, _, err := stmt.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		for reader.Next() {
		}
		err = reader.Err()
		reader.Release()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := stmt.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowScanMetrics)
		if err != nil {
			t.Fatal(err)
		}
		var metrics map[string]int64
		if err := json.Unmarshal([]byte(raw), &metrics); err != nil {
			t.Fatal(err)
		}
		var commands int64
		if enabled == "1" {
			commands = 1
		}
		if metrics["managed_segment_pages"] != 1 || metrics["managed_segment_fact_reductions"] != commands {
			t.Fatalf("fact reduction %s used unexpected path: %s", enabled, raw)
		}
	}
}
