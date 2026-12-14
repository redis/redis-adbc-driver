// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"strings"
	"testing"
)

const groupedMembershipSQL = `SELECT d.k, SUM(f.amount)
	FROM it_native_member_fact f, it_native_member_dim d
	WHERE f.k = d.k AND d.k IN (SELECT k FROM it_native_member_dim WHERE selected = 1)
	GROUP BY d.k ORDER BY d.k`

func TestArrowGroupedMembershipLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_FILTER_NATIVE_GROUP_MEMBERSHIP_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with native Arrow joins")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_native_member_fact:k,amount;public.it_native_member_dim:k,selected")
	names := []string{"it_native_member_fact", "it_native_member_dim"}
	h.dropTables(names...)
	t.Cleanup(func() { h.dropTables(names...) })
	h.exec(`CREATE TABLE it_native_member_fact AS SELECT k, CAST(amount AS DECIMAL(7,2)) AS amount
		FROM (VALUES (1,10),(1,-2),(2,20),(3,NULL),(4,100),(NULL,99)) v(k,amount)`)
	h.exec(`CREATE TABLE it_native_member_dim AS SELECT * FROM
		(VALUES (1,1),(1,1),(2,0),(3,1),(4,0),(NULL,1)) v(k,selected)`)
	for _, flag := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_FILTER_NATIVE_GROUP_MEMBERSHIP", flag)
		h.expectRows(groupedMembershipSQL, "1|16.00", "3|NULL")
		got := projectedJoinMetrics(t, h, groupedMembershipSQL)
		if flag == "1" && got["managed_grouped_membership_plans"] != 1 ||
			flag == "0" && got["managed_grouped_membership_plans"] != 0 {
			t.Fatalf("typed group membership dispatch %s: %v", flag, got)
		}
	}
	bad := strings.Replace(groupedMembershipSQL, "d.k IN", "d.k NOT IN", 1)
	h.expectRows(bad)
	if got := projectedJoinMetrics(t, h, bad)["managed_grouped_membership_plans"]; got != 0 {
		t.Fatalf("negated membership used the positive group filter: %d", got)
	}
}
