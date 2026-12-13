// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"slices"
	"testing"
)

const joinExpressionQuery = `SELECT f.mode,
  SUM(CASE WHEN o.priority = '1-URGENT' OR o.priority = '2-HIGH' THEN 1 ELSE 0 END),
  SUM(CASE WHEN o.priority <> '1-URGENT' AND o.priority <> '2-HIGH' THEN 1 ELSE 0 END)
 FROM join_expression_orders o, join_expression_fact f
 WHERE o.k = f.k AND f.mode IN ('MAIL','SHIP') AND f.committed < f.received
   AND f.shipped < f.committed AND f.received >= CAST('1994-01-01' AS date)
 GROUP BY f.mode ORDER BY f.mode`

func TestArrowJoinExpressionBinding(t *testing.T) {
	e, p := deferredTestPlan(t, `WITH join_expression_orders(k,priority) AS (VALUES (1,'1-URGENT')),
 join_expression_fact(k,mode,shipped,committed,received) AS
 (VALUES(1,'MAIL',CAST('1994-01-01' AS date),CAST('1994-01-02' AS date),CAST('1994-01-03' AS date))) `+joinExpressionQuery)
	for _, it := range p.meta.join.items {
		projection := &arrowSegmentProjection{Scales: map[string]int32{}, Strings: map[string]bool{}}
		for _, col := range it.base.Columns {
			if col.Type.Kind == KindString {
				projection.Strings[col.field()] = true
			} else {
				projection.Scales[col.field()] = 0
			}
		}
		it.base.SnapshotArrow = projection
	}
	ctx := context.Background()
	wp, err := e.planWhere(ctx, p.sel.Where, p.meta, nil)
	if err != nil {
		t.Fatal(err)
	}
	env := e.newEnv(ctx, p.meta.types(), nil)
	if _, _, ok := bindArrowTableJoin(p, wp, p.aggregateCalls(), env, 0); ok {
		t.Fatal("legacy plan admitted new join expressions")
	}
	for _, build := range []int{0, 1} {
		bound, program, ok := bindArrowTableJoinOptions(p, wp, p.aggregateCalls(), env, build, true)
		if !ok || len(program.Comparisons) != 2 || len(program.TextFilters) != 1 || len(bound.joinCases) != 2 {
			t.Fatalf("failed to bind the query over either join orientation: %+v", program)
		}
		for _, comparison := range program.Comparisons {
			if comparison.Op != "lt" || program.Fields[comparison.Left].Build != program.Fields[comparison.Right].Build {
				t.Fatalf("unexpected date comparison: %+v", comparison)
			}
		}
	}
}

func TestArrowJoinPredicatePagesRetainsUnknownBounds(t *testing.T) {
	zero := int32(0)
	program := arrowTableJoinProgram{
		Fields: []arrowTableJoinField{{Name: "date"}, {Name: "build_key", Build: true}},
		Aggregate: arrowFixedPlan{Scales: []*int32{&zero, &zero}, Filters: []arrowFixedFilter{
			{Field: 0, Op: "ge", Value: "3"}, {Field: 0, Op: "lt", Value: "6"},
			{Field: 1, Op: "gt", Value: "100"},
		}},
	}
	projection := &arrowSegmentProjection{Filter: "key", Pages: []arrowSegmentBounds{
		{IntegerBounds: map[string]arrowSegmentIntegerBounds{"date": {Min: 0, Max: 2}}},
		{IntegerBounds: map[string]arrowSegmentIntegerBounds{"date": {Min: 3, Max: 3}, "build_key": {Min: 0, Max: 1}}},
		{}, // absent secondary bounds are inconclusive
		{IntegerBounds: map[string]arrowSegmentIntegerBounds{"date": {Min: 6, Max: 8}}},
	}}
	if got := tableJoinPredicatePages(program, projection, []int{0, 1, 2, 3}); !slices.Equal(got, []int{1, 2}) {
		t.Fatalf("expected qualifying and unknown pages, got %v", got)
	}
}

func TestArrowJoinExpressionResults(t *testing.T) {
	if os.Getenv("REDIS_ARROW_JOIN_EXPRESSION_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with ARROW.SEGMENT.TABLEJOIN.PLAN.V5")
	}
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION",
		"public.join_expression_orders:k,priority:text;public.join_expression_fact:k,mode:text,shipped,committed,received")
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	for _, name := range []string{"join_expression_orders", "join_expression_fact"} {
		h.exec("DROP TABLE IF EXISTS " + name)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + name) })
	}
	h.exec(`CREATE TABLE join_expression_orders AS SELECT * FROM (VALUES
 (1,'1-URGENT'),(2,'2-HIGH'),(3,'3-MEDIUM'),(4,NULL)) o(k,priority)`)
	h.exec(`CREATE TABLE join_expression_fact AS
 SELECT k,mode,CAST(shipped AS date) shipped,CAST(committed AS date) committed,CAST(received AS date) received
 FROM (VALUES (1,'MAIL','1994-01-01','1994-01-02','1994-01-03'),
 (2,'SHIP','1994-01-01','1994-01-02','1994-01-03'),
 (3,'MAIL','1994-01-01','1994-01-02','1994-01-03'),
 (4,'MAIL','1994-01-01','1994-01-02','1994-01-03'),
 (2,'MAIL','1994-01-02','1994-01-02','1994-01-03'),
 (2,'MAIL','1994-01-01',NULL,'1994-01-03')) f(k,mode,shipped,committed,received)`)
	for _, enabled := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_SEGMENT_JOIN_EXPRESSIONS", enabled)
		h.expectRows(joinExpressionQuery, "MAIL|1|1", "SHIP|1|0")
	}
	m := projectedJoinMetrics(t, h, joinExpressionQuery)
	if m["managed_join_expression_plans"] != 1 || m["managed_join_column_comparisons"] != 2 ||
		m["managed_join_conditional_sums"] != 2 {
		t.Fatalf("missing V5 comparison and conditional aggregate receipts: %v", m)
	}
}
