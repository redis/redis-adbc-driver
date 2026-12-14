// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"strings"
	"testing"
)

const fourSumStoreCTE = `WITH channel AS (
	SELECT s.site, SUM(u.sales) AS sales, SUM(u.profit) AS profit,
		SUM(u.returns_) AS returns_, SUM(u.loss) AS loss
	FROM (
		SELECT k,d,amount AS sales,net AS profit,
			CAST(0 AS DECIMAL(7,2)) AS returns_,CAST(0 AS DECIMAL(7,2)) AS loss
		FROM it_four_sum_sales
		UNION ALL
		SELECT k,d,CAST(0 AS DECIMAL(7,2)),CAST(0 AS DECIMAL(7,2)),amount,net
		FROM it_four_sum_returns
	) u, it_four_sum_date d, it_four_sum_store s
	WHERE u.k=s.k AND u.d=d.k AND d.day BETWEEN CAST('2000-08-23' AS DATE) AND CAST('2000-09-06' AS DATE)
	GROUP BY s.site
) SELECT site,sales,profit,returns_,loss FROM channel ORDER BY site`

func TestJoinedUnionFourSumWideDimensionBounds(t *testing.T) {
	for _, tc := range []struct {
		rows                   int64
		gate, wantWide, wantOK bool
	}{
		{0, true, false, false},
		{1024, false, false, true},
		{11718, false, false, false},
		{11718, true, true, true},
		{16384, true, true, true},
		{16385, true, false, false},
	} {
		wide, ok := joinedUnionFourSumGroupRows(&tc.rows, tc.gate)
		if wide != tc.wantWide || ok != tc.wantOK {
			t.Fatalf("rows %d, gate %t: wide %t, admitted %t", tc.rows, tc.gate, wide, ok)
		}
	}
	if wide, ok := joinedUnionFourSumGroupRows(nil, true); wide || ok {
		t.Fatal("admitted a dimension with no pinned row bound")
	}
}

func TestJoinedUnionFourSumTargetsOnlyFirstUnion(t *testing.T) {
	for _, tc := range []struct {
		old, replacement string
		want             bool
	}{
		{want: true},
		{old: "UNION ALL", replacement: "UNION"},
		{old: ") u, it_four_sum_date d, it_four_sum_store s", replacement: ") u LEFT JOIN it_four_sum_date d ON u.d=d.k, it_four_sum_store s"},
		{old: "FROM it_four_sum_returns", replacement: "FROM it_four_sum_returns LEFT JOIN it_four_sum_sales ON it_four_sum_sales.k=it_four_sum_returns.k"},
	} {
		sql := strings.Replace(fourSumStoreCTE, tc.old, tc.replacement, 1)
		parsed, err := ParseScript(sql)
		if err != nil {
			t.Fatal(err)
		}
		query := parsed[0].Stmt.(*SelectStmt)
		body := query.With[0].Select
		target := joinedUnionFourSumTarget(body)
		if got := target != nil && target == body.FromSelect; got != tc.want {
			t.Errorf("%q: first UNION target %v, want %v", tc.old, got, tc.want)
		}
	}
}

func TestArrowJoinedUnionFourSumsLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_JOINED_UNION_SUM_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with native multiway joins")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_four_sum_sales:d,k,amount,net;"+
		"public.it_four_sum_returns:d,k,amount,net;public.it_four_sum_date:k,day;"+
		"public.it_four_sum_store:k,site:text;public.it_four_sum_wide:k,site:text")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	tables := []string{"it_four_sum_sales", "it_four_sum_returns", "it_four_sum_date", "it_four_sum_store", "it_four_sum_wide"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_four_sum_sales AS SELECT k,d,CAST(amount AS DECIMAL(7,2)) AS amount,
		CAST(net AS DECIMAL(7,2)) AS net FROM (VALUES
		(1,10,5,-2),(1,10,5,-2),(3,11,NULL,NULL),(4,99,500,500),(NULL,10,500,500)
	) v(k,d,amount,net)`)
	h.exec(`CREATE TABLE it_four_sum_returns AS SELECT k,d,CAST(amount AS DECIMAL(7,2)) AS amount,
		CAST(net AS DECIMAL(7,2)) AS net FROM (VALUES
		(1,10,2,-3),(2,11,NULL,NULL),(4,99,500,500),(NULL,10,500,500)
	) v(k,d,amount,net)`)
	h.exec(`CREATE TABLE it_four_sum_date AS SELECT k,CAST(day AS DATE) AS day FROM (VALUES
		(10,'2000-08-23'),(10,'2000-08-23'),(11,'2000-09-06'),(99,'2000-09-07')) v(k,day)`)
	h.exec(`CREATE TABLE it_four_sum_store AS SELECT * FROM (VALUES (1,'A'),(1,'A'),(2,'B'),(3,'C'),(4,'D')) v(k,site)`)
	const metric = "managed_joined_union_four_sum_arms"
	want := []string{"A|40.00|-16.00|8.00|-12.00", "B|0.00|0.00|NULL|NULL", "C|NULL|NULL|0.00|0.00"}
	for _, mode := range []string{"0", "1"} {
		t.Setenv(joinedUnionFourSumOption, mode)
		h.expectRows(fourSumStoreCTE, want...)
		m := projectedJoinMetrics(t, h, fourSumStoreCTE)
		if mode == "1" && (m[metric] != 2 || m["managed_multi_join_plans"] != 2) ||
			mode == "0" && m[metric] != 0 {
			t.Fatalf("mode %s: expected two native UNION arms only when enabled: %v", mode, m)
		}
	}
	// A complete physical projection allows native consideration, but the
	// group-dimension budget still declines when the wide option is off.
	// Both off cases must retain the same ordinary deferred UNION read.
	h.exec(`CREATE TABLE it_four_sum_wide AS
		SELECT k,site FROM it_four_sum_store UNION ALL
		SELECT CAST(n AS INTEGER),'unused' FROM generate_series(50,1090) AS g(n)`)
	wideQuery := strings.ReplaceAll(fourSumStoreCTE, "it_four_sum_store", "it_four_sum_wide")
	t.Setenv(joinedUnionFourSumWideDimensionOption, "0")
	t.Setenv(joinedUnionFourSumOption, "0")
	fallback := projectedJoinMetrics(t, h, wideQuery)
	t.Setenv(joinedUnionFourSumOption, "1")
	h.expectRows(wideQuery, want...)
	declined := projectedJoinMetrics(t, h, wideQuery)
	for _, name := range []string{metric, "managed_multi_join_attempts", "rows", "ipc_bytes", "wire_batches"} {
		if declined[name] != fallback[name] {
			t.Fatalf("declined native UNION changed ordinary %s: off %v, declined %v", name, fallback, declined)
		}
	}
	t.Setenv(joinedUnionFourSumWideDimensionOption, "1")
	h.expectRows(wideQuery, want...)
	if m := projectedJoinMetrics(t, h, wideQuery); m[metric] != 2 || m["managed_joined_union_wide_group_arms"] != 2 {
		t.Fatalf("wide group dimension did not activate: %v", m)
	}

	nonZero := strings.Replace(fourSumStoreCTE, "CAST(0 AS DECIMAL(7,2)) AS returns_", "CAST(1 AS DECIMAL(7,2)) AS returns_", 1)
	mixed := strings.Replace(fourSumStoreCTE, "amount AS sales", "CAST(amount AS DECIMAL(8,2)) AS sales", 1)
	h.expectRows(nonZero, "A|40.00|-16.00|16.00|-12.00", "B|0.00|0.00|NULL|NULL", "C|NULL|NULL|1.00|0.00")
	h.expectRows(mixed, want...)
	for _, sql := range []string{nonZero, mixed} {
		if m := projectedJoinMetrics(t, h, sql); m[metric] != 0 {
			t.Fatalf("unsupported branches did not use ordinary execution: %v", m)
		}
	}
}
