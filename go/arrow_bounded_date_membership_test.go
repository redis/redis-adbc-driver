// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"testing"
)

func TestArrowBoundedDateMembership(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software and the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_date_member_fact:d,k,qty;public.it_date_member_dates:d,week,day")
	for _, name := range []string{"it_date_member_fact", "it_date_member_dates"} {
		h.exec("DROP TABLE IF EXISTS " + name)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + name) })
	}
	h.exec(`CREATE TABLE it_date_member_fact AS SELECT * FROM (VALUES (1,1,8),(2,1,4),(3,2,7)) t(d,k,qty)`)
	h.exec(`CREATE TABLE it_date_member_dates AS SELECT * FROM
		(VALUES (1,7,DATE '2000-01-02'),(2,7,DATE '2000-01-03'),(3,8,DATE '2000-01-09')) t(d,week,day)`)
	query := `SELECT f.k,SUM(f.qty) FROM it_date_member_fact f,it_date_member_dates d
		WHERE f.d=d.d AND d.day IN (SELECT day FROM it_date_member_dates
			WHERE week IN (SELECT week FROM it_date_member_dates WHERE day='2000-01-02'))
		GROUP BY f.k ORDER BY f.k`
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_BOUNDED_DATE_MEMBERSHIP", mode)
		h.expectRows(query, "1|12")
		if n := projectedJoinMetrics(t, h, query)["lowered_date_memberships"]; (n == 1) != (mode == "1") {
			t.Fatalf("mode %s lowered %d date membership predicates", mode, n)
		}
	}
}
