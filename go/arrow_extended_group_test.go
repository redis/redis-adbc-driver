// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"testing"
)

func TestArrowExtendedGroupingRequiresExtendedTableJoin(t *testing.T) {
	dec := ColType{Kind: KindDecimal, Precision: 15, Scale: 2}
	meta := &tableMeta{Columns: []columnMeta{
		{Name: "id", Type: typeInt64}, {Name: "balance", Type: dec},
		{Name: "a", Type: typeString}, {Name: "b", Type: typeString}, {Name: "c", Type: typeString},
		{Name: "d", Type: typeString}, {Name: "e", Type: typeString}, {Name: "value", Type: dec},
	}}
	plan := &selectPlan{meta: meta, sel: &SelectStmt{}}
	for _, c := range meta.Columns[:7] {
		expr := &ColumnRef{Name: c.Name}
		plan.sel.GroupBy = append(plan.sel.GroupBy, expr)
		plan.items = append(plan.items, planItem{expr: expr})
	}
	e := &executor{}
	env := e.newEnv(context.Background(), meta.types(), nil)
	calls := []*Func{{Name: "SUM", Args: []Expr{&ColumnRef{Name: "value"}}}}
	if _, ok := bindArrowFixedPlanOptions(plan, wherePlan{}, calls, env, false, false, true, false); ok {
		t.Fatal("legacy table join must retain the earlier grouping limit")
	}
	if _, ok := bindArrowFixedPlanOptions(plan, wherePlan{}, calls, env, false, false, false, true); ok {
		t.Fatal("standalone reducers must retain the earlier grouping limit")
	}
	bound, ok := bindArrowFixedPlanOptions(plan, wherePlan{}, calls, env, false, false, true, true)
	if !ok || len(bound.groups) != 7 || bound.groupLimit != arrowExtendedJoinGroupLimit ||
		bound.groups[1].Type != dec || *bound.spec.Scales[bound.spec.Groups[1]] != 2 {
		t.Fatalf("unexpected exact decimal group binding %+v", bound)
	}
}

func TestArrowExtendedJoinDecimalAndWideGroups(t *testing.T) {
	if os.Getenv("REDIS_ARROW_TABLE_JOIN_V4_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with ARROW.SEGMENT.TABLEJOIN.PLAN.V4")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION",
		"public.it_v4_group_customer:k,n,name:text,balance,address:text,phone:text,note:text;"+
			"public.it_v4_group_orders:k,c;public.it_v4_group_fact:o,price,flag:text;public.it_v4_group_nation:n,label:text")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, name := range []string{"customer", "orders", "fact", "nation"} {
		table := "it_v4_group_" + name
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_v4_group_customer AS SELECT * FROM (VALUES
 (1,1,'Alice',CAST(-12.34 AS DECIMAL(15,2)),'West','111','first account'),
 (2,1,'Ben',CAST(0.05 AS DECIMAL(15,2)),'East','222',NULL)
 ) c(k,n,name,balance,address,phone,note)`)
	h.exec("CREATE TABLE it_v4_group_orders AS SELECT * FROM (VALUES (11,1),(12,2)) o(k,c)")
	h.exec(`CREATE TABLE it_v4_group_fact AS SELECT o, CAST(price AS DECIMAL(15,2)) AS price, flag FROM (VALUES
 (11,CAST(58.20 AS DECIMAL(15,2)),'R'),(11,41.80,'R'),(12,10.00,'R'),(12,7.00,'N')
 ) f(o,price,flag)`)
	h.exec("CREATE TABLE it_v4_group_nation AS SELECT * FROM (VALUES (1,'Canada')) n(n,label)")
	const query = `SELECT c.k,c.name,c.balance,c.address,c.phone,c.note,n.label,SUM(f.price)
 FROM it_v4_group_customer c, it_v4_group_orders o, it_v4_group_fact f, it_v4_group_nation n
 WHERE c.k=o.c AND o.k=f.o AND n.n=c.n AND f.flag='R'
 GROUP BY c.k,c.name,c.balance,c.address,c.phone,c.note,n.label ORDER BY c.k`
	want := []string{"1|Alice|-12.34|West|111|first account|Canada|100.00", "2|Ben|0.05|East|222|NULL|Canada|10.00"}
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "0")
	h.expectRows(query, want...)
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "1")
	h.expectRows(query, want...)
	if m := projectedJoinMetrics(t, h, query); m["managed_v4_join_plans"] != 1 {
		t.Fatalf("expected one projected table join for exact decimal and wide groups: %v", m)
	}
}
