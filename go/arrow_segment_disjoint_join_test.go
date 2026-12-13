// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"strings"
	"testing"
)

func TestArrowProjectedDisjointJoinBranches(t *testing.T) {
	if os.Getenv("REDIS_ARROW_TABLE_JOIN_V4_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_TABLE_JOIN_V4_EXTERNAL_TEST=1 on Redis Software with projected table joins")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_branch_line:d,sk,ok,price,discount;"+
		"public.it_branch_supplier:sk,nk;public.it_branch_order:ok,ck;"+
		"public.it_branch_customer:ck,nk;public.it_branch_nation:nk,name")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	for _, table := range []string{"it_branch_line", "it_branch_supplier", "it_branch_order", "it_branch_customer", "it_branch_nation"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec("CREATE TABLE it_branch_nation (nk BIGINT, name VARCHAR)")
	h.exec("CREATE TABLE it_branch_supplier (sk BIGINT, nk BIGINT)")
	h.exec("CREATE TABLE it_branch_customer (ck BIGINT, nk BIGINT)")
	h.exec("CREATE TABLE it_branch_order (ok BIGINT, ck BIGINT)")
	h.exec("CREATE TABLE it_branch_line (d DATE, sk BIGINT, ok BIGINT, price DECIMAL(15,2), discount DECIMAL(15,2))")
	h.exec("INSERT INTO it_branch_nation VALUES (1,'FRANCE'),(2,'GERMANY'),(3,NULL)")
	h.exec("INSERT INTO it_branch_supplier VALUES (11,1),(12,2),(13,3)")
	h.exec("INSERT INTO it_branch_customer VALUES (21,2),(22,1),(23,3)")
	h.exec("INSERT INTO it_branch_order VALUES (31,21),(32,22),(33,23)")
	h.exec(`INSERT INTO it_branch_line VALUES
		(DATE '1995-02-01',11,31,10.00,0.10),(DATE '1995-02-01',11,31,10.00,0.10),
		(DATE '1996-05-01',12,32,50.00,0.20),(DATE '1996-05-01',12,32,NULL,0.20),
		(DATE '1994-12-31',11,31,100.00,0.10),(DATE '1995-02-01',11,32,100.00,0.10),
		(DATE '1995-02-01',11,33,100.00,0.10),(DATE '1995-02-01',13,31,100.00,0.10)`)

	const query = `SELECT source, destination, yr, CAST(SUM(amount) AS DECIMAL(18,4)) FROM (
		SELECT a.name AS source,b.name AS destination,EXTRACT(YEAR FROM l.d) AS yr,l.price*(1-l.discount) AS amount
		FROM it_branch_line l,it_branch_supplier s,it_branch_order o,it_branch_customer c,it_branch_nation a,it_branch_nation b
		WHERE s.sk=l.sk AND o.ok=l.ok AND c.ck=o.ck AND a.nk=s.nk AND b.nk=c.nk
		AND ((a.name='FRANCE' AND b.name='GERMANY') OR (a.name='GERMANY' AND b.name='FRANCE'))
		AND l.d BETWEEN DATE '1995-01-01' AND DATE '1996-12-31'
	) AS shipping GROUP BY source,destination,yr ORDER BY source,destination,yr`
	t.Setenv("REDIS_ARROW_DISJOINT_JOIN_BRANCHES", "0")
	h.expectRows(query, "FRANCE|GERMANY|1995|18.0000", "GERMANY|FRANCE|1996|40.0000")
	if baseline := projectedJoinMetrics(t, h, query); baseline["managed_derived_join_plans"] != 0 {
		t.Fatalf("expected ordinary execution without branch expansion: %v", baseline)
	}
	t.Setenv("REDIS_ARROW_DISJOINT_JOIN_BRANCHES", "1")
	h.expectRows(query, "FRANCE|GERMANY|1995|18.0000", "GERMANY|FRANCE|1996|40.0000")
	if candidate := projectedJoinMetrics(t, h, query); candidate["managed_derived_join_plans"] != 1 ||
		candidate["managed_table_join_plans"] != 2 {
		t.Fatalf("expected two prepared branches in one derived reduction: %v", candidate)
	}

	overlap := strings.Replace(query, "a.name='GERMANY' AND b.name='FRANCE'", "a.name='FRANCE' AND b.name='GERMANY'", 1)
	h.expectRows(overlap, "FRANCE|GERMANY|1995|18.0000")
	if metrics := projectedJoinMetrics(t, h, overlap); metrics["managed_derived_join_plans"] != 0 {
		t.Fatalf("expected overlapping branches to use the original execution: %v", metrics)
	}
}
