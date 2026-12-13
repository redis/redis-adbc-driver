// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"slices"
	"testing"
)

func TestSegmentAverageBranchesPreserveUnionTypes(t *testing.T) {
	makeLeaf := func(quantity, price ColType) *selectPlan {
		return &selectPlan{
			items: []planItem{
				{expr: &ColumnRef{Name: "fact.quantity"}, typ: quantity},
				{expr: &ColumnRef{Name: "fact.price"}, typ: price},
			},
			meta: &tableMeta{join: &joinPlan{}},
		}
	}
	quantity, price := ColType{Kind: KindInt32}, decimalType(7, 2)
	left, right := makeLeaf(quantity, price), makeLeaf(quantity, price)
	union := &selectPlan{items: left.items, setop: &setOpPlan{op: "UNION", all: true, left: left, right: right}}
	var branches []*selectPlan
	if !segmentAverageBranches(union, union.items, &branches) || len(branches) != 2 {
		t.Fatal("the union with identical source types should be eligible")
	}
	right.items[1].typ = decimalType(8, 3)
	branches = nil
	if segmentAverageBranches(union, union.items, &branches) {
		t.Fatal("a branch that requires decimal rescaling must use the normal union")
	}
}

func TestArrowNativeUnionAverage(t *testing.T) {
	if os.Getenv("REDIS_ARROW_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_EXTERNAL_TEST=1 on Redis Software with the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{
		OptionStringBackend: "arrow",
	}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_avg_a:d,q,p;public.it_avg_b:d,q,p;public.it_avg_d:d,y")
	for _, table := range []string{"it_avg_a", "it_avg_b", "it_avg_d"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_avg_a AS SELECT * FROM (VALUES
		(1,2,2.50::numeric(7,2)),(1,NULL,100.00::numeric(7,2)),(2,1,999.00::numeric(7,2))) vals(d,q,p)`)
	h.exec(`CREATE TABLE it_avg_b AS SELECT * FROM (VALUES
		(1,3,3.00::numeric(7,2)),(1,4,NULL::numeric(7,2)),(NULL,9,100.00::numeric(7,2))) vals(d,q,p)`)
	h.exec(`CREATE TABLE it_avg_d AS SELECT * FROM (VALUES (1,2000),(1,2000),(2,2001)) vals(d,y)`)
	const query = `SELECT AVG(q*p) FROM (
		SELECT a.q,a.p FROM it_avg_a a JOIN it_avg_d d ON a.d=d.d WHERE d.y=2000
		UNION ALL
		SELECT b.q,b.p FROM it_avg_b b JOIN it_avg_d d ON b.d=d.d WHERE d.y=2000) channel`
	t.Setenv("REDIS_ARROW_NATIVE_UNION_AVERAGE", "0")
	want, wantSchema := h.query(query)
	t.Setenv("REDIS_ARROW_NATIVE_UNION_AVERAGE", "1")
	got, gotSchema := h.query(query)
	if len(want) != 1 || want[0] == "NULL" || !slices.Equal(got, want) || !gotSchema.Equal(wantSchema) {
		t.Fatalf("native average = %v (%s), control = %v (%s)", got, gotSchema, want, wantSchema)
	}
	if m := projectedJoinMetrics(t, h, query); m["native_union_average_branches"] != 2 {
		t.Fatalf("expected both branches to reduce natively: %v", m)
	}
}
