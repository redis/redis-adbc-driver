// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"os"
	"slices"
	"testing"
)

func TestArrowMultiwayDateSetBinding(t *testing.T) {
	e, plan := deferredTestPlan(t, `WITH f(d,i,q) AS (VALUES (1,1,8)),
		i(k,id) AS (VALUES (1,'Item A')),
		d(k,day) AS (VALUES (1,DATE '1969-12-31'))
		SELECT i.id,SUM(f.q) FROM f,i,d WHERE f.d=d.k AND f.i=i.k GROUP BY i.id`)
	for _, item := range plan.meta.join.items {
		rows := int64(1)
		item.base.SnapshotRows = &rows
		p := &arrowSegmentProjection{
			Pages: []arrowSegmentBounds{{Rows: 1}}, Scales: map[string]int32{}, Strings: map[string]bool{},
		}
		for _, col := range item.base.Columns {
			if col.Type.Kind == KindString {
				p.Strings[col.field()] = true
			} else {
				p.Scales[col.field()] = 0
			}
		}
		item.base.SnapshotArrow = p
	}
	date := &ColumnRef{Name: plan.meta.join.items[2].prefix + "day"}
	eq := func(day Value) Expr {
		return &Binary{Op: "=", L: date, R: &Literal{V: day}}
	}
	var want []int32
	var filter Expr
	for i := 10; i >= -10; i-- {
		term := eq(Value{T: typeDate, I: int64(i)})
		if filter == nil {
			filter = term
		} else {
			filter = &Binary{Op: "OR", L: filter, R: term}
		}
		want = append(want, int32(i))
	}
	slices.Reverse(want)
	where := wherePlan{residual: &Binary{Op: "AND", L: plan.sel.Where, R: filter}}
	env := e.newEnv(context.Background(), plan.meta.types(), nil)
	if _, _, _, ok := bindArrowMultiJoinCapabilities(plan, where, plan.aggregateCalls(), env, true, true, true, true, true); ok {
		t.Fatal("legacy protocol bound a disjoint DATE set")
	}
	_, program, choice, ok := bindArrowMultiJoinDateCapabilities(plan, where, plan.aggregateCalls(), env, true, true, true, true, true, true)
	if !ok || len(program.DateSets) != 1 {
		t.Fatalf("DATE selector unavailable: %+v", program)
	}
	set := program.DateSets[0]
	field := program.Fields[set.Field]
	if !slices.Equal(want, set.Values) || field.Name != "day" || field.Relation != slices.Index(choice.order, 2) ||
		len(program.IntegerSets) != 0 || len(program.Aggregate.Filters) != 0 {
		t.Fatalf("incorrect DATE selector: %+v in %+v", set, program)
	}
	for _, value := range []Value{
		nullValue(typeDate), intValue(typeInt64, 0), Value{T: typeDate, I: math.MaxInt32 + 1},
	} {
		predicate := &Binary{Op: "OR", L: filter, R: eq(value)}
		if _, _, ok := bindArrowTableJoinDateSet(plan.meta, predicate); ok {
			t.Errorf("accepted invalid DATE alternative: %v", value)
		}
	}
}

func TestArrowProjectedMultiwayDateSetV10(t *testing.T) {
	if os.Getenv("REDIS_ARROW_V10_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with native V10 DATE join selectors")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_v10_fact:d,i,q;public.it_v10_item:i,id:text;public.it_v10_date:d,day,w")
	for _, name := range []string{"it_v10_fact", "it_v10_item", "it_v10_date"} {
		h.exec("DROP TABLE IF EXISTS " + name)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + name) })
	}
	h.exec(`CREATE TABLE it_v10_fact AS SELECT * FROM
		(VALUES (1,1,8),(2,1,4),(3,1,16),(4,1,32),(NULL,1,64),(1,2,10)) t(d,i,q)`)
	h.exec(`CREATE TABLE it_v10_item AS SELECT * FROM (VALUES (1,'a'),(1,'a'),(2,'b')) t(i,id)`)
	h.exec(`CREATE TABLE it_v10_date AS SELECT * FROM
		(VALUES (1,DATE '1969-12-31',7),(1,DATE '1969-12-31',0),
			(2,DATE '1970-01-07',7),(3,DATE '1970-01-03',8),(4,CAST(NULL AS DATE),8)) t(d,day,w)`)
	const query = `SELECT i.id,SUM(f.q) FROM it_v10_fact f,it_v10_item i,it_v10_date d
		WHERE f.d=d.d AND f.i=i.i AND d.day IN (
			SELECT day FROM it_v10_date WHERE w IN (
				SELECT w FROM it_v10_date WHERE day='1970-01-07'))
		GROUP BY i.id ORDER BY i.id`
	t.Setenv("REDIS_ARROW_BOUNDED_DATE_MEMBERSHIP", "1")
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_NATIVE_DATE_MEMBERSHIP", mode)
		h.expectRows(query, "a|40", "b|20")
		metrics := projectedJoinMetrics(t, h, query)
		if metrics["lowered_date_memberships"] != 1 ||
			(metrics["managed_v10_join_plans"] == 1 && metrics["managed_join_date_sets"] == 1) != (mode == "1") {
			t.Fatalf("V10 mode %s got %v", mode, metrics)
		}
	}
}
