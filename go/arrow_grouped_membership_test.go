// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"slices"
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

func TestArrowNativeGroupMembershipPredicate(t *testing.T) {
	for _, tc := range []struct {
		predicate string
		want      []string
	}{
		{"category = 'keep'", []string{"keep"}},
		{"category IN ('keep', 'again', 'keep')", []string{"again", "keep"}},
		{"category IN ('')", []string{""}},
		{"category <> 'keep'", nil},
		{"category = 'keep' AND k > 1", nil},
		{"category IN ('keep', NULL)", nil},
		{"category IN ('a','b','c','d','e','f','g','h','i')", nil},
	} {
		t.Run(tc.predicate, func(t *testing.T) {
			_, plan := deferredTestPlan(t, "SELECT k FROM (VALUES (1,'keep')) d(k,category) WHERE "+tc.predicate)
			key, filter, got, ok := bindNativeGroupMembershipFilter(plan)
			if ok != (tc.want != nil) || !slices.Equal(got, tc.want) {
				t.Fatalf("bound=%v values=%q want %q", ok, got, tc.want)
			}
			if ok && (key.field() != "d.k" || filter.field() != "d.category") {
				t.Fatalf("incorrect physical RHS fields %q, %q", key.field(), filter.field())
			}
		})
	}
}

func TestArrowNativeGroupMembershipLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_NATIVE_GROUP_MEMBERSHIP_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with ARROW.SEGMENT.TABLEJOIN.PLAN.V18")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow", OptionStringArrowProfile: "fastest"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_v18_member_fact:k,amount;public.it_v18_member_dim:k,maker,category")
	t.Setenv("REDIS_ARROW_FILTER_NATIVE_GROUP_MEMBERSHIP", "")
	names := []string{"it_v18_member_fact", "it_v18_member_dim"}
	h.dropTables(names...)
	t.Cleanup(func() { h.dropTables(names...) })
	h.exec(`CREATE TABLE it_v18_member_fact AS SELECT k, CAST(amount AS DECIMAL(7,2)) AS amount
		FROM (VALUES (1,10),(1,-2),(2,20),(3,NULL),(4,100),(6,99),(10,1),(11,2),(12,3),(13,4),(NULL,99)) v(k,amount)`)
	h.exec(`CREATE TABLE it_v18_member_dim AS SELECT * FROM
		(VALUES (1,101,'keep'),(1,101,'other'),(2,102,NULL),(3,103,'keep'),
		        (4,104,'other'),(5,104,'again'),(NULL,105,'keep'),(6,NULL,'keep')) v(k,maker,category)`)
	const query = `SELECT d.maker, SUM(f.amount)
		FROM it_v18_member_fact f, it_v18_member_dim d
		WHERE f.k = d.k AND d.maker IN (SELECT maker FROM it_v18_member_dim WHERE category IN ('keep','again'))
		GROUP BY d.maker ORDER BY d.maker`
	t.Setenv(arrowNativeGroupedMembershipOption, "0")
	h.expectRows(query, "101|16.00", "103|NULL", "104|100.00")
	if got := projectedJoinMetrics(t, h, query); got["managed_native_group_membership_plans"] != 0 {
		t.Fatalf("disabled V18 used native membership: %v", got)
	}
	// The fastest profile must select V18 without either environment opt-in.
	t.Setenv(arrowNativeGroupedMembershipOption, "")
	h.expectRows(query, "101|16.00", "103|NULL", "104|100.00")
	if got := projectedJoinMetrics(t, h, query); got["managed_native_group_membership_plans"] != 1 ||
		got["managed_native_group_membership_rhs_pages"] != 1 ||
		got["managed_native_group_membership_keys"] != 4 ||
		got["managed_native_group_membership_pruned_rows"] == 0 {
		t.Fatalf("expected activated native grouped membership: %v", got)
	}
	empty := strings.Replace(query, "IN ('keep','again')", "= 'missing'", 1)
	h.expectRows(empty)
	if got := projectedJoinMetrics(t, h, empty); got["managed_native_group_membership_plans"] != 1 {
		t.Fatalf("empty exact RHS should still use the native join: %v", got)
	}
}
