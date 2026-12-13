// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"testing"
)

func TestArrowProjectedConditionalShare(t *testing.T) {
	if os.Getenv("REDIS_ARROW_TABLE_JOIN_V4_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_TABLE_JOIN_V4_EXTERNAL_TEST=1 on Redis Software with projected table joins")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_share_line:pk,sk,ok,price,discount;"+
		"public.it_share_part:pk,kind;public.it_share_supplier:sk,nk;"+
		"public.it_share_order:d,ok,ck;public.it_share_customer:ck,nk;"+
		"public.it_share_nation:nk,rk,name;public.it_share_region:rk,name")
	t.Setenv("REDIS_ARROW_SEGMENT_SPARSE_PROBE", "0")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	for _, table := range []string{"it_share_line", "it_share_part", "it_share_supplier", "it_share_order",
		"it_share_customer", "it_share_nation", "it_share_region"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_share_line (pk BIGINT, sk BIGINT, ok BIGINT, price DECIMAL(15,2), discount DECIMAL(15,2))")
	h.exec("CREATE TABLE it_share_part (pk BIGINT, kind VARCHAR)")
	h.exec("CREATE TABLE it_share_supplier (sk BIGINT, nk BIGINT)")
	h.exec("CREATE TABLE it_share_order (d DATE, ok BIGINT, ck BIGINT)")
	h.exec("CREATE TABLE it_share_customer (ck BIGINT, nk BIGINT)")
	h.exec("CREATE TABLE it_share_nation (nk BIGINT, rk BIGINT, name VARCHAR)")
	h.exec("CREATE TABLE it_share_region (rk BIGINT, name VARCHAR)")
	h.exec("INSERT INTO it_share_part VALUES (1,'STEEL'),(2,'OTHER')")
	h.exec("INSERT INTO it_share_part SELECT x, 'OTHER' FROM generate_series(3,66) AS s(x)")
	h.exec("INSERT INTO it_share_supplier VALUES (11,1),(12,2),(13,3),(14,9)")
	h.exec("INSERT INTO it_share_customer VALUES (21,2),(22,3)")
	h.exec("INSERT INTO it_share_nation VALUES (1,1,'BRAZIL'),(2,1,'CANADA'),(3,2,NULL)")
	h.exec("INSERT INTO it_share_region VALUES (1,'AMERICA'),(2,'OTHER')")
	h.exec(`INSERT INTO it_share_order VALUES
		(DATE '1995-01-01',31,21),(DATE '1996-01-01',32,21),
		(DATE '1995-01-01',33,22),(DATE '1997-01-01',34,21)`)
	h.exec(`INSERT INTO it_share_line VALUES
		(1,11,31,10.00,0.20),(1,12,31,10.00,0.10),(1,13,31,5.00,0.00),
		(1,14,31,100.00,0.00),(2,11,31,200.00,0.00),(1,11,33,300.00,0.00),
		(1,11,32,NULL,0.00),(1,12,34,NULL,0.00)`)
	const sql = `SELECT yr,
		CAST(SUM(CASE WHEN nation='BRAZIL' THEN volume ELSE 0 END) AS DECIMAL(20,4)),
		CAST(SUM(volume) AS DECIMAL(20,4))
	FROM (
		SELECT EXTRACT(YEAR FROM o.d) AS yr,l.price*(1-l.discount) AS volume,n2.name AS nation
		FROM it_share_part p,it_share_supplier s,it_share_line l,it_share_order o,it_share_customer c,
		     it_share_nation n1,it_share_nation n2,it_share_region r
		WHERE p.pk=l.pk AND s.sk=l.sk AND l.ok=o.ok AND o.ck=c.ck AND c.nk=n1.nk AND n1.rk=r.rk
		  AND r.name='AMERICA' AND s.nk=n2.nk
		  AND o.d BETWEEN DATE '1995-01-01' AND DATE '1997-12-31' AND p.kind='STEEL'
	) x GROUP BY yr ORDER BY yr`
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_DERIVED_CONDITIONAL_SHARE", mode)
		h.expectRows(sql, "1995|8.0000|22.0000", "1996|NULL|NULL", "1997|0.0000|NULL")
		if metrics := projectedJoinMetrics(t, h, sql); (metrics["managed_derived_join_plans"] == 1 && metrics["managed_expanded_join_plans"] == 1) != (mode == "1") {
			t.Fatalf("expected conditional reduction to select with mode %s: %v", mode, metrics)
		}
	}
	h.exec("INSERT INTO it_share_nation VALUES (9,1,'OTHER')")
	h.expectRows(sql, "1995|8.0000|122.0000", "1996|NULL|NULL", "1997|0.0000|NULL")
	if metrics := projectedJoinMetrics(t, h, sql); metrics["managed_derived_join_plans"] != 0 {
		t.Fatalf("expected discontinuous dimension keys to fall back: %v", metrics)
	}
}
