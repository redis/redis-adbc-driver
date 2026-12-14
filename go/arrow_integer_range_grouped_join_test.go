// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"errors"
	"os"
	"strings"
	"testing"
)

const arrowIntegerRangeTestQuery = `
	SELECT w.prefix, m.label,
		SUM(CASE WHEN (f.ship-f.sold <= 30) THEN 1 ELSE 0 END),
		SUM(CASE WHEN (f.ship-f.sold > 30) AND (f.ship-f.sold <= 60) THEN 1 ELSE 0 END),
		SUM(CASE WHEN (f.ship-f.sold > 60) AND (f.ship-f.sold <= 90) THEN 1 ELSE 0 END),
		SUM(CASE WHEN (f.ship-f.sold > 90) AND (f.ship-f.sold <= 120) THEN 1 ELSE 0 END),
		SUM(CASE WHEN (f.ship-f.sold > 120) THEN 1 ELSE 0 END)
	FROM it_rg_f f, (SELECT SUBSTRING(name,1,20) AS prefix,* FROM it_rg_w) w,
	     it_rg_m m, it_rg_d d
	WHERE f.wh=w.k AND f.mode=m.k AND f.ship=d.k AND d.month BETWEEN 1200 AND 1211
	GROUP BY w.prefix,m.label ORDER BY w.prefix NULLS FIRST,m.label`

func TestBindArrowIntegerRangeGroups(t *testing.T) {
	const sources = `WITH
		it_rg_f(ship,sold,wh,mode) AS (VALUES (CAST(1000 AS INTEGER),CAST(970 AS INTEGER),1,2)),
		it_rg_w(k,name) AS (VALUES (1,'warehouse')),
		it_rg_m(k,label) AS (VALUES (2,'mode')),
		it_rg_d(k,month) AS (VALUES (CAST(1000 AS INTEGER),1200))`
	e, plan := deferredTestPlan(t, sources+arrowIntegerRangeTestQuery)
	calls := plan.aggregateCalls()
	if len(calls) != 5 {
		t.Fatalf("want five original CASE aggregates, got %d", len(calls))
	}
	proof := arrowFixedBinding{star: true, tableJoin: true}
	for i, call := range calls {
		got := proof.joinIntRange(plan.meta, call.Args[0].(*Case))
		if got.expr == nil || got.expr.Op != "int_range" || got.expr.Input.Op != "sub" || got.expr.Input.Bits != 32 {
			t.Fatalf("case %d lost its checked integer subtraction: %+v", i, got.expr)
		}
		if i == 0 && (got.expr.LowerExclusive != nil || *got.expr.UpperInclusive != 30) ||
			i == 4 && (got.expr.UpperInclusive != nil || *got.expr.LowerExclusive != 120) {
			t.Fatalf("case %d lost its exact endpoints: %+v", i, got.expr)
		}
	}
	for _, query := range []string{
		strings.Replace(arrowIntegerRangeTestQuery, "<= 30", "<= 30.5", 1),
		strings.Replace(arrowIntegerRangeTestQuery, "THEN 1 ELSE 0", "THEN 1 ELSE 2", 1),
		strings.Replace(arrowIntegerRangeTestQuery, "f.ship-f.sold <= 60", "f.ship-f.ship <= 60", 1),
	} {
		_, unsupported := deferredTestPlan(t, sources+query)
		test := unsupported.aggregateCalls()
		i := 0
		if strings.Contains(query, "f.ship-f.ship") {
			i = 1
		}
		if got := proof.joinIntRange(unsupported.meta, test[i].Args[0].(*Case)); got.expr != nil {
			t.Fatalf("admitted nonmatching range: %s", query)
		}
	}
	// Bind the same pure projection's resolved lineage independently of
	// the in-memory unit fixture's managed segment admission.
	pop, err := e.pushCTEs(plan.sel.With)
	if err != nil {
		t.Fatal(err)
	}
	defer pop()
	inner, err := e.planSelect(t.Context(), plan.sel.Joins[0].Select, nil)
	if err != nil {
		t.Fatal(err)
	}
	item := plan.meta.join.items[1]
	if prefix, ok := bindArrowRangePrefixGroup(plan, inner, wherePlan{residual: plan.sel.Where}, calls, item); !ok ||
		prefix.source != "w.name" || prefix.output != "w.prefix" {
		t.Fatalf("warehouse group lineage missing: %+v", prefix)
	}
	if used, err := arrowTableJoinError(t.Context(), arrowTableJoinIntRangeCommand,
		errors.New("ERR Arrow HASH aggregate value exceeds fixed-point budget")); used || err != nil {
		t.Fatalf("speculative overflow must defer to the SQL executor: %v %v", used, err)
	}
}

func TestMergeArrowIntegerRangePrefixGroups(t *testing.T) {
	count := &Func{Name: "SUM"}
	substring := &Func{Name: "SUBSTRING", Args: []Expr{
		&ColumnRef{Name: "raw"}, &Literal{V: intValue(typeInt64, 1)}, &Literal{V: intValue(typeInt64, 20)},
	}}
	prefix := strings.Repeat("雪", 20)
	groups := []aggGroup{
		{rep: map[string]Value{"raw": stringValue(prefix + "x"), "mode": stringValue("x")}, results: map[*Func]Value{count: intValue(typeInt64, 3)}},
		{rep: map[string]Value{"raw": stringValue(prefix + "y"), "mode": stringValue("x")}, results: map[*Func]Value{count: intValue(typeInt64, 4)}},
		{rep: map[string]Value{"raw": stringValue(prefix + "y"), "mode": stringValue("y")}, results: map[*Func]Value{count: intValue(typeInt64, 1)}},
		{rep: map[string]Value{"raw": nullValue(typeString), "mode": stringValue("x")}, results: map[*Func]Value{count: intValue(typeInt64, 0)}},
		{rep: map[string]Value{"raw": stringValue(""), "mode": stringValue("x")}, results: map[*Func]Value{count: intValue(typeInt64, 1)}},
	}
	e := &executor{sess: newSession(defaultSchema)}
	env := e.newEnv(t.Context(), map[string]ColType{"raw": typeString, "mode": typeString}, nil)
	got, ok, err := mergeArrowRangePrefixGroups(t.Context(), env, groups, []Expr{&ColumnRef{Name: "prefix"}, &ColumnRef{Name: "mode"}},
		[]*Func{count}, arrowRangePrefixGroup{expr: substring, source: "raw", output: "prefix"})
	if err != nil || !ok || len(got) != 4 {
		t.Fatalf("unexpected merged groups: %v %v %v", got, ok, err)
	}
	if got[0].rep["prefix"].S != prefix || got[0].results[count].I != 7 || got[1].results[count].I != 1 ||
		!got[2].rep["prefix"].Null || got[2].results[count].I != 0 || got[3].rep["prefix"].Null {
		t.Fatalf("substring collisions, other group keys, and NULL changed: %v", got)
	}
}

func TestArrowIntegerRangeGroupsLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_INTEGER_RANGE_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with native V11 joins")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION",
		"public.it_rg_f:ship,sold,wh,mode;public.it_rg_w:k,name;public.it_rg_m:k,label;public.it_rg_d:month,k")
	for _, table := range []string{"it_rg_f", "it_rg_w", "it_rg_m", "it_rg_d"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	prefix := strings.Repeat("雪", 20)
	h.exec("CREATE TABLE it_rg_w AS SELECT * FROM (VALUES (1,'" + prefix + "x'),(2,'" + prefix + "y'),(3,NULL),(4,'')) v(k,name)")
	h.exec("CREATE TABLE it_rg_m AS SELECT * FROM (VALUES (2,'mode')) v(k,label)")
	h.exec("CREATE TABLE it_rg_d AS SELECT * FROM (VALUES (1000,1200),(1001,1212)) v(k,month)")
	h.exec(`CREATE TABLE it_rg_f AS SELECT * FROM (VALUES
		(1000,1000,1,2),(1000,970,2,2),(1000,969,1,2),(1000,940,2,2),(1000,939,1,2),
		(1000,910,2,2),(1000,909,1,2),(1000,880,2,2),(1000,879,2,2),
		(1000,NULL,1,2),(1000,NULL,3,2),(1000,970,4,2),(1001,980,1,2)) v(ship,sold,wh,mode)`)
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_INTEGER_RANGE_GROUPS", mode)
		h.expectRows(arrowIntegerRangeTestQuery, "NULL|mode|0|0|0|0|0", "|mode|1|0|0|0|0", prefix+"|mode|2|2|2|2|1")
		m := projectedJoinMetrics(t, h, arrowIntegerRangeTestQuery)
		if (m["managed_integer_range_group_plans"] == 1) != (mode == "1") {
			t.Fatalf("mode %s: unexpected native receipt %v", mode, m)
		}
	}
}
