// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strings"
	"testing"
)

const projectedProfitQuery = `SELECT nation, o_year, SUM(amount) AS sum_profit FROM (
	SELECT n_name AS nation, EXTRACT(YEAR FROM o_orderdate) AS o_year,
		l_extendedprice * (1 - l_discount) - ps_supplycost * l_quantity AS amount
	FROM q9_part, q9_supplier, q9_lineitem, q9_partsupp, q9_orders, q9_nation
	WHERE s_suppkey=l_suppkey AND ps_suppkey=l_suppkey AND ps_partkey=l_partkey
	AND p_partkey=l_partkey AND o_orderkey=l_orderkey AND s_nationkey=n_nationkey
	AND p_name LIKE '%green%'
) AS profit
GROUP BY nation,o_year ORDER BY nation,o_year DESC`

const projectedProfitCTEs = `WITH
	q9_part(p_partkey,p_name) AS (VALUES (1,'forest green'),(2,'GREEN')),
	q9_supplier(s_suppkey,s_nationkey) AS (VALUES (7,17)),
	q9_lineitem(l_partkey,l_suppkey,l_orderkey,l_extendedprice,l_discount,l_quantity) AS (
		SELECT p,s,o,price::NUMERIC(15,2),discount::NUMERIC(15,2),qty::NUMERIC(15,2)
		FROM (VALUES (1,7,10,50.00,0.10,2.00),(1,7,11,100.00,0.00,1.00),
			(1,7,12,20.00,0.00,1.00),(2,7,11,100.00,0.00,1.00)) v(p,s,o,price,discount,qty)),
	q9_partsupp(ps_partkey,ps_suppkey,ps_supplycost) AS (
		SELECT p,s,cost::NUMERIC(15,2) FROM (VALUES (1,7,4.00),(1,8,100.00),(2,7,5.00)) v(p,s,cost)),
	q9_orders(o_orderkey,o_orderdate) AS (VALUES (10,DATE '1994-12-31'),(11,DATE '1994-01-01'),(12,DATE '1995-01-01')),
	q9_nation(n_nationkey,n_name) AS (VALUES (17,'NORWAY')) `

func TestArrowDerivedJoinProfitBinding(t *testing.T) {
	parsed, err := ParseScript(projectedProfitCTEs + projectedProfitQuery)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sel := parsed[0].Stmt.(*SelectStmt)
	e := &executor{cache: newExecCache(), planOnly: true}
	outer, err := e.planSelect(ctx, sel, nil)
	if err != nil {
		t.Fatal(err)
	}
	pop, err := e.pushCTEs(sel.With)
	if err != nil {
		t.Fatal(err)
	}
	defer pop()
	inner, err := e.planSelect(ctx, sel.FromSelect, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range inner.meta.join.items {
		rows := int64(1)
		item.base.SnapshotRows = &rows
		projection := &arrowSegmentProjection{
			Pages:  []arrowSegmentBounds{{Rows: 1}},
			Scales: map[string]int32{}, Strings: map[string]bool{},
		}
		for _, col := range item.base.Columns {
			if col.Type.Kind == KindString {
				projection.Strings[col.field()] = true
			} else {
				projection.Scales[col.field()] = col.Type.Scale
			}
		}
		item.base.SnapshotArrow = projection
	}
	lower, groups, aggs, ok := bindArrowDerivedJoin(outer, inner, outer.aggregateCalls())
	if !ok || len(groups) != 2 || groups[0].year || !groups[1].year || groups[1].output.Type.Kind != KindDecimal {
		t.Fatalf("derived profit group binding = %+v, admitted = %t", groups, ok)
	}
	env := e.newEnv(ctx, inner.meta.types(), nil)
	wp := wherePlan{residual: inner.sel.Where}
	if _, _, _, ok := bindArrowMultiJoinOptions(lower, wp, aggs, env, true, false, false); ok {
		t.Fatal("the legacy command accepted LIKE")
	}
	_, program, _, ok := bindArrowMultiJoinOptions(lower, wp, aggs, env, true, true, false)
	if !ok || len(program.Dimensions) != 5 || len(program.TextFilters) != 1 {
		t.Fatalf("profit join plan = %+v, admitted = %t", program, ok)
	}
	text := program.TextFilters[0]
	if text.Op != "like" || text.Value == nil || *text.Value != "%green%" || program.Fields[text.Field].Name != "p_name" {
		t.Fatalf("LIKE filter = %+v", text)
	}
	if program.Fields[program.Aggregate.Groups[1]].Name != "o_orderdate" {
		t.Fatalf("expected YEAR on the projected order date: %+v", program)
	}
}

func TestArrowProjectedProfitJoin(t *testing.T) {
	if os.Getenv("REDIS_ARROW_TABLE_JOIN_V4_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_TABLE_JOIN_V4_EXTERNAL_TEST=1 on Redis Software with ARROW.SEGMENT.TABLEJOIN.PLAN.V4")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow", OptionStringQueryWorkers: "1",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.q9_part:p_partkey,p_name:text;public.q9_supplier:s_suppkey,s_nationkey;public.q9_lineitem:l_partkey,l_suppkey,l_orderkey,l_extendedprice,l_discount,l_quantity;public.q9_partsupp:ps_partkey,ps_suppkey,ps_supplycost;public.q9_orders:o_orderkey,o_orderdate;public.q9_nation:n_nationkey,n_name:text")
	for _, table := range []string{"q9_part", "q9_supplier", "q9_lineitem", "q9_partsupp", "q9_orders", "q9_nation"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
		cte := strings.TrimSpace(strings.TrimPrefix(projectedProfitCTEs, "WITH"))
		h.exec("CREATE TABLE " + table + " AS WITH " + cte + " SELECT * FROM " + table)
	}

	query := strings.Replace(projectedProfitQuery, "SUM(amount)", "CAST(SUM(amount) AS DECIMAL(18,4))", 1)
	const wantFirst, wantSecond = "NORWAY|1995|16.0000", "NORWAY|1994|133.0000"
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "0")
	h.expectRows(query, wantFirst, wantSecond)
	t.Setenv("REDIS_ARROW_SEGMENT_TABLE_JOIN", "1")
	h.expectRows(query, wantFirst, wantSecond)
	m := projectedJoinMetrics(t, h, projectedProfitQuery)
	if m["managed_v4_join_plans"] != 1 || m["managed_derived_join_plans"] != 1 ||
		m["managed_table_join_build_pages"] != 5 {
		t.Fatalf("expected one projected profit join over five build pages: %v", m)
	}
}
