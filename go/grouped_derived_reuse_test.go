// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"strings"
	"testing"
)

func TestReuseGroupedDerived(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software and the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, name := range []string{"it_reuse_derived_sales", "it_reuse_derived_dates"} {
		h.exec("DROP TABLE IF EXISTS " + name)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + name) })
	}
	h.exec(`CREATE TABLE it_reuse_derived_sales AS SELECT k,d,v::NUMERIC(10,2) v
		FROM (VALUES (1,7,2.00),(1,8,3.00),(2,9,NULL)) t(k,d,v)`)
	h.exec(`CREATE TABLE it_reuse_derived_dates AS SELECT * FROM (VALUES (7),(8),(9)) t(day)`)
	const group = `SELECT f.k,SUM(f.v) total FROM it_reuse_derived_sales f,it_reuse_derived_dates d
		WHERE f.d=d.day AND d.day BETWEEN 7 AND 7+2 GROUP BY f.k`
	query := "SELECT a.k,a.total::BIGINT,b.total::BIGINT FROM (" + group + ") a,(" + group + ") b WHERE a.k=b.k ORDER BY a.k"
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_REUSE_GROUPED_DERIVED", mode)
		h.expectRows(query, "1|5|5", "2|NULL|NULL")
		if n := projectedJoinMetrics(t, h, query)["reused_grouped_derived"]; (n == 1) != (mode == "1") {
			t.Fatalf("mode %s retained %d matching grouped inputs", mode, n)
		}
	}
	mismatch := strings.Replace(query, group, strings.Replace(group, "7+2", "7+1", 1), 1)
	h.expectRows(mismatch, "1|5|5")
	if n := projectedJoinMetrics(t, h, mismatch)["reused_grouped_derived"]; n != 0 {
		t.Fatalf("reused %d grouped inputs with different bounds", n)
	}
}
