// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArrowMultiJoinTextAnyBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, predicate string
		enabled, want   bool
		anyGroups       int
	}{
		{"cross-column OR", "d.a='x' OR d.b='y'", true, true, 1},
		{"LEFT relation fallback", "d.a='x' OR d.b='y'", true, false, 0},
		{"legacy falls back", "d.a='x' OR d.b='y'", false, false, 0},
		{"same-column legacy IN", "d.a='x' OR d.a='y'", false, true, 0},
		{"mixed relations", "d.a='x' OR p.a='y'", true, false, 0},
		{"NULL literal fallback", "d.a='x' OR d.b=NULL", true, false, 0},
		{"mixed conjunction fallback", "d.a='x' OR (d.b='y' AND d.k=1)", true, false, 0},
		{"non-equality fallback", "d.a='x' OR d.b<>'y'", true, false, 0},
		{"bounded leaves", strings.Repeat("d.a='x' OR ", 16) + "d.b='y'", true, false, 0},
		{"combined groups exceed leaves", "(" + strings.Repeat("d.a='x' OR ", 8) + "d.b='y') AND (" + strings.Repeat("d.a='x' OR ", 8) + "d.b='y')", true, false, 0},
		{"ordinary plus any exceed leaves", "d.a='x' AND (" + strings.Repeat("d.a='x' OR ", 15) + "d.b='y')", true, false, 0},
		{"two OR groups AND", "(d.a='x' OR d.b='y') AND (d.a='z' OR d.b='q')", true, true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			query := `WITH f(k,v) AS (VALUES(1,10)),d(k,a,b) AS (VALUES(1,'x','y')),p(k,a) AS (VALUES(1,'z')) SELECT d.k,COUNT(*),SUM(f.v),AVG(f.v) FROM f JOIN d ON f.k=d.k JOIN p ON f.k=p.k WHERE (` + tc.predicate + `) GROUP BY d.k`
			if tc.name == "LEFT relation fallback" {
				query = strings.Replace(query, "FROM f JOIN d ON f.k=d.k JOIN p ON f.k=p.k WHERE ("+tc.predicate+")", "FROM f LEFT JOIN d ON f.k=d.k AND ("+tc.predicate+") JOIN p ON f.k=p.k", 1)
			}
			e, plan := deferredTestPlan(t, query)
			for i, item := range plan.meta.join.items {
				rows := int64(100)
				if i == 0 {
					rows = 600000
				}
				item.base.SnapshotRows = &rows
				p := &arrowSegmentProjection{Data: snapshotDataID(item.base.prefix()), Scales: map[string]int32{}, Strings: map[string]bool{}, Pages: []arrowSegmentBounds{{Rows: int(rows), IPCBytes: int(rows) * 32}}}
				for _, col := range item.base.Columns {
					if col.Type.Kind == KindString {
						p.Strings[col.field()] = true
					} else {
						p.Scales[col.field()] = int32(col.Type.Scale)
					}
				}
				item.base.SnapshotArrow = p
			}
			env := e.newEnv(context.Background(), plan.meta.types(), nil)
			_, program, _, ok := bindArrowMultiJoinOptionsAny(plan, wherePlan{residual: plan.sel.Where}, plan.aggregateCalls(), env, true, true, tc.enabled, false)
			if ok != tc.want || len(program.TextAny) != tc.anyGroups {
				t.Fatalf("bound=%v any=%+v want %v/%d", ok, program.TextAny, tc.want, tc.anyGroups)
			}
			if ok && tc.anyGroups > 0 {
				group := program.TextAny[0]
				if len(group) != 2 {
					t.Fatalf("leaves %v", group)
				}
				first, second := program.Fields[group[0].Field], program.Fields[group[1].Field]
				if first.Name == second.Name || first.Relation != second.Relation || first.Relation == 0 {
					t.Fatalf("wrong OR fields %+v %+v", first, second)
				}
			}
		})
	}
}

func TestArrowMultiJoinTextAnyExternal(t *testing.T) {
	if os.Getenv("REDIS_ARROW_TEXT_ANY_EXTERNAL_TEST") != "1" {
		t.Skip("set REDIS_ARROW_TEXT_ANY_EXTERNAL_TEST=1 on a verified Software fixture with Arrow V7")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow", OptionStringQueryWorkers: "1"}))
	t.Setenv("REDIS_ARROW_SEGMENT_MULTI_JOIN", "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_any_f:k,v;public.it_any_d:k,a,b;public.it_any_p:k,pad")
	for _, table := range []string{"it_any_f", "it_any_d", "it_any_p"} {
		h.exec("DROP TABLE IF EXISTS " + table)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + table) })
	}
	h.exec(`CREATE TABLE it_any_f AS SELECT * FROM (VALUES(1,10),(1,NULL),(2,-5),(3,7),(4,100),(NULL,9)) v(k,v)`)
	h.exec(`CREATE TABLE it_any_d AS SELECT * FROM (VALUES(1,'N',NULL),(1,NULL,'N'),(2,'N','Y'),(3,NULL,'Y'),(4,'Y','Y')) v(k,a,b)`)
	h.exec(`CREATE TABLE it_any_p AS SELECT * FROM (VALUES(1,1),(2,1),(3,1),(4,1)) v(k,pad)`)
	const query = `SELECT COUNT(*),SUM(f.v) FROM it_any_f f JOIN it_any_d d ON f.k=d.k JOIN it_any_p p ON f.k=p.k WHERE (d.a='N' OR d.b='N')`
	for _, test := range []struct{ sql, want string }{
		{query, "5|15"},
		{query + " AND (d.a='N' OR d.b='Y')", "3|5"},
	} {
		for _, flag := range []string{"0", "1"} {
			t.Setenv("REDIS_ARROW_SEGMENT_JOIN_TEXT_ANY", flag)
			h.expectRows(test.sql, test.want)
			metrics := projectedJoinMetrics(t, h, test.sql)
			expected := int64(0)
			if flag == "1" {
				expected = 1
			}
			if metrics["managed_join_text_any_plans"] != expected {
				t.Fatalf("flag=%s expected V7 plans=%d: %v", flag, expected, metrics)
			}
		}
	}
}

func TestOriginalTPCDS7TextAnyBinding(t *testing.T) {
	sql, err := os.ReadFile(filepath.Join("..", "benchmarks", "olap-release", "results", "canonical-sf01-ec2-2026-12-08", "current", "tpcds", "queries", "7.sql"))
	if err != nil {
		t.Fatal(err)
	}
	// Keep the original query body byte-for-byte; CTEs supply only typed test
	// schemas because the unit planner has no Redis catalog connection.
	const schemas = `WITH store_sales(ss_sold_date_sk,ss_item_sk,ss_cdemo_sk,ss_promo_sk,ss_quantity,ss_list_price,ss_coupon_amt,ss_sales_price) AS (VALUES(1,1,1,1,2,CAST(1.25 AS DECIMAL(12,2)),CAST(0.10 AS DECIMAL(12,2)),CAST(1.10 AS DECIMAL(12,2)))),customer_demographics(cd_demo_sk,cd_gender,cd_marital_status,cd_education_status) AS (VALUES(1,'M','S','College')),date_dim(d_date_sk,d_year) AS (VALUES(1,2000)),item(i_item_sk,i_item_id) AS (VALUES(1,'item')),promotion(p_promo_sk,p_channel_email,p_channel_event) AS (VALUES(1,'N','Y')) `
	e, plan := deferredTestPlan(t, schemas+string(sql))
	physical := map[string]int64{"store_sales": 288464, "customer_demographics": 192080, "date_dim": 73049, "item": 1800, "promotion": 30}
	for _, item := range plan.meta.join.items {
		rows := physical[item.alias]
		if rows == 0 {
			t.Fatalf("unexpected relation %s", item.alias)
		}
		item.base.SnapshotRows = &rows
		p := &arrowSegmentProjection{Data: snapshotDataID(item.base.prefix()), Scales: map[string]int32{}, Strings: map[string]bool{}}
		for remaining := rows; remaining > 0; remaining -= 8192 {
			n := min(remaining, 8192)
			p.Pages = append(p.Pages, arrowSegmentBounds{Rows: int(n), IPCBytes: int(n) * 32})
		}
		for _, col := range item.base.Columns {
			if col.Type.Kind == KindString {
				p.Strings[col.field()] = true
			} else {
				p.Scales[col.field()] = int32(col.Type.Scale)
			}
		}
		item.base.SnapshotArrow = p
	}
	env := e.newEnv(context.Background(), plan.meta.types(), nil)
	for _, enabled := range []bool{false, true} {
		_, program, _, ok := bindArrowMultiJoinOptionsAny(plan, wherePlan{residual: plan.sel.Where}, plan.aggregateCalls(), env, true, true, enabled, false)
		if ok != enabled {
			t.Fatalf("V7 capability=%v bound=%v program=%+v", enabled, ok, program)
		}
		if ok && (len(program.TextAny) != 1 || len(program.Dimensions) != 4) {
			t.Fatalf("lost original five-way query shape: %+v", program)
		}
	}
	// Restoring only part of the explicit fixture projection is insufficient:
	// the original coupon AVG still requires its input column.
	for _, item := range plan.meta.join.items {
		if item.alias == "store_sales" {
			delete(item.base.SnapshotArrow.Scales, "ss_coupon_amt")
		}
	}
	if _, _, _, ok := bindArrowMultiJoinOptionsAny(plan, wherePlan{residual: plan.sel.Where}, plan.aggregateCalls(), env, true, true, true, false); ok {
		t.Fatal("V7 cannot bypass a missing required projected aggregate input")
	}

}

func TestArrowMultiJoinTextAnyWithComparison(t *testing.T) {
	e, plan := deferredTestPlan(t, `WITH f(k,v) AS (VALUES(1,10)),d(k,a,b) AS (VALUES(1,'x','y')),p(k) AS (VALUES(1))
		SELECT d.k,COUNT(*) FROM f JOIN d ON f.k=d.k JOIN p ON f.k=p.k
		WHERE (d.a='x' OR d.b='y') AND f.v>f.k GROUP BY d.k`)
	for i, item := range plan.meta.join.items {
		rows := int64(100)
		if i == 0 {
			rows = 600000
		}
		item.base.SnapshotRows = &rows
		projection := &arrowSegmentProjection{Data: snapshotDataID(item.base.prefix()), Scales: map[string]int32{}, Strings: map[string]bool{}, Pages: []arrowSegmentBounds{{Rows: int(rows), IPCBytes: int(rows) * 32}}}
		for _, col := range item.base.Columns {
			if col.Type.Kind == KindString {
				projection.Strings[col.field()] = true
			} else {
				projection.Scales[col.field()] = int32(col.Type.Scale)
			}
		}
		item.base.SnapshotArrow = projection
	}
	env := e.newEnv(context.Background(), plan.meta.types(), nil)
	for _, textAny := range []bool{false, true} {
		for _, comparisons := range []bool{false, true} {
			_, program, _, ok := bindArrowMultiJoinOptionsAny(plan, wherePlan{residual: plan.sel.Where}, plan.aggregateCalls(), env, true, true, textAny, comparisons)
			if ok != (textAny && comparisons) {
				t.Fatalf("textAny=%v comparisons=%v bound=%v", textAny, comparisons, ok)
			}
			if !ok {
				continue
			}
			if len(program.TextAny) != 1 || len(program.TextAny[0]) != 2 || len(program.Comparisons) != 1 {
				t.Fatalf("lost combined predicates: %+v", program)
			}
			comparison := program.Comparisons[0]
			left, right := program.Fields[comparison.Left], program.Fields[comparison.Right]
			if left.Name != "v" || right.Name != "k" || left.Relation != right.Relation {
				t.Fatalf("wrong comparison fields: %+v %+v", left, right)
			}
		}
	}
}
