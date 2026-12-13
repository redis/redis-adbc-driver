// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"testing"
)

func TestArrowFilteredMembershipNulls(t *testing.T) {
	if os.Getenv("REDIS_ARROW_FILTERED_MEMBERSHIP_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with Arrow GROUPKEYS")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_filtered_membership:k,note:text")
	h.exec("DROP TABLE IF EXISTS it_filtered_membership")
	t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS it_filtered_membership") })
	h.exec(`CREATE TABLE it_filtered_membership AS SELECT * FROM
		(VALUES (3,'Customer Complaints'),(3,'Customer historic Complaints'),
		(NULL,'Customer Complaints'),(4,NULL),(5,'ordinary')) t(k,note)`)
	const query = `SELECT x,x NOT IN (SELECT k FROM it_filtered_membership
		WHERE note LIKE '%Customer%Complaints%')
		FROM (VALUES (3),(4),(NULL)) t(x) ORDER BY x NULLS LAST`
	for _, enabled := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_FILTERED_MEMBERSHIP", enabled)
		h.expectRows(query, "3|false", "4|NULL", "NULL|NULL")
	}
	metrics := projectedJoinMetrics(t, h, query)
	if metrics["segment_filtered_membership_pages"] != 1 || metrics["segment_filtered_membership_keys"] != 2 {
		t.Fatalf("expected one page with two distinct RHS keys including NULL, got %v", metrics)
	}
	h.expectRows(`SELECT x,x NOT IN (SELECT k FROM it_filtered_membership
		WHERE note LIKE '%no matches%')
		FROM (VALUES (3),(4),(NULL)) t(x) ORDER BY x NULLS LAST`, "3|true", "4|true", "NULL|true")
}
