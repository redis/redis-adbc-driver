// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestBindProjectedUnionOperands(t *testing.T) {
	const sql = `WITH f(d,k,ord,q,amt) AS (VALUES (1,1,10,5,12.00)),
			i(k,b,c,g,m,label) AS (VALUES (1,9,2,3,4,'wanted')),
			d(k,y) AS (VALUES (1,2001)),
			r(ord,k,qty,amt) AS (VALUES (10,1,2,2.00))
		SELECT d.y,i.b,i.c,i.g,i.m,f.q-COALESCE(r.qty,0),f.amt-COALESCE(r.amt,0.0)
		FROM f JOIN i ON f.k=i.k JOIN d ON f.d=d.k
		LEFT JOIN r ON f.ord=r.ord AND f.k=r.k WHERE i.label='wanted' AND d.y IN (2001,2002)`
	for _, tc := range []struct {
		name, query string
		want        bool
	}{
		{"exact operands and category", sql, true},
		{"unknown category expression", strings.Replace(sql, "i.label='wanted'", "i.label LIKE 'w%'", 1), false},
		{"second local condition", strings.Replace(sql, "i.label='wanted'", "i.label='wanted' AND i.m>0", 1), false},
		{"unproved default", strings.Replace(sql, "COALESCE(r.qty,0)", "COALESCE(r.qty,1)", 1), false},
		{"missing nullable returns shape", strings.Replace(sql, "LEFT JOIN r", "JOIN r", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, p := deferredTestPlan(t, tc.query)
			bound, got := bindProjectedUnionOperands(p)
			if got != tc.want {
				t.Fatalf("bound = %v, want %v", got, tc.want)
			}
			if got && (len(bound.output) != 5 || len(bound.candidates) != 4 || len(bound.operands) != 4) {
				t.Fatalf("incorrect projected groups: %+v", bound)
			}
		})
	}
}

func TestBindProjectedUnionDateFirst(t *testing.T) {
	const sql = `WITH f(d,k,ord,q,amt) AS (VALUES (1,1,10,5,12.00)),
			i(k,b,c,g,m,label) AS (VALUES (1,9,2,3,4,'wanted')),
			d(k,y) AS (VALUES (1,2001)),
			r(ord,k,qty,amt) AS (VALUES (10,1,2,2.00))
		SELECT d.y,i.b,i.c,i.g,i.m,f.q-COALESCE(r.qty,0),f.amt-COALESCE(r.amt,0.0)
		FROM f JOIN i ON f.k=i.k JOIN d ON f.d=d.k
		LEFT JOIN r ON f.ord=r.ord AND f.k=r.k WHERE i.label='wanted' AND d.y IN (2001,2002)`
	for _, tc := range []struct {
		name, query, leading string
		want                 bool
	}{
		{"independent before composite LEFT", sql, "d", true},
		{"wrong physical lead", sql, "k", false},
		{"intermediate dependency", strings.Replace(sql, "f.d=d.k", "i.k=d.k", 1), "d", false},
		{"extra INNER ON", strings.Replace(sql, "f.d=d.k", "f.d=d.k AND d.y>2000", 1), "d", false},
		{"extra LEFT ON", strings.Replace(sql, "f.k=r.k", "f.k=r.k AND r.qty>0", 1), "d", false},
		{"missing date filter", strings.Replace(sql, " AND d.y IN (2001,2002)", "", 1), "d", false},
		{"too wide date filter", strings.Replace(sql, "d.y IN (2001,2002)", "(d.y>=2000 AND d.y<=2010)", 1), "d", false},
		{"already date first", strings.Replace(sql, "JOIN i ON f.k=i.k JOIN d ON f.d=d.k",
			"JOIN d ON f.d=d.k JOIN i ON f.k=i.k", 1), "d", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, p := deferredTestPlan(t, tc.query)
			bound, ok := bindProjectedUnionOperands(p)
			if !ok {
				t.Fatal("control must still bind the ordinarily projected operands")
			}
			p.meta.join.items[0].base.SnapshotArrow = &arrowSegmentProjection{Filter: tc.leading}
			key, got := bindProjectedUnionDateFirst(p, bound)
			if got != tc.want || got && key.field() != "k" {
				t.Fatalf("reordering proof = %v with key %v, want %v", got, key.Name, tc.want)
			}
		})
	}
	seen := map[int64]struct{}{}
	for _, key := range []Value{nullValue(typeInt64), nullValue(typeInt64), intValue(typeInt64, -1), intValue(typeInt64, 0)} {
		if !rememberProjectedUnionUniqueKey(seen, key, typeInt64) {
			t.Fatal("NULL keys and distinct non-NULL keys must preserve uniqueness")
		}
	}
	if rememberProjectedUnionUniqueKey(seen, intValue(typeInt64, -1), typeInt64) {
		t.Fatal("duplicate matching item keys must retain native SQL order")
	}
}

func TestProjectedUnionOperandsKeepGlobalDistinct(t *testing.T) {
	if os.Getenv("REDIS_ARROW_TABLE_JOIN_V4_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with native projected V4 joins")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_uo_fact:d,k,ord,q,amt,lane;public.it_uo_item:k,b,c,g,m,label;"+
		"public.it_uo_nonconstant:k,b,c,g,m,label;public.it_uo_unique:k,b,c,g,m,label;public.it_uo_date:k,y;public.it_uo_return:ord,k,qty,amt")
	t.Setenv("REDIS_ARROW_SHARED_UNION_DISTINCT", "1")
	t.Setenv(projectedUnionDateFirstOption, "0")
	for _, name := range []string{"it_uo_fact", "it_uo_item", "it_uo_nonconstant", "it_uo_unique", "it_uo_date", "it_uo_return"} {
		h.exec("DROP TABLE IF EXISTS " + name)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + name) })
	}
	h.exec(`CREATE TABLE it_uo_fact AS SELECT d,k,ord,q,CAST(amt AS DECIMAL(7,2)) AS amt,lane FROM (VALUES
		(1,1,10,5,12.00,1),(1,2,11,3,10.00,2),(1,2,12,4,11.00,3),
		(1,4,13,100,100.00,3)) t(d,k,ord,q,amt,lane)`)
	// The unreferenced item varies every output field except g, making NULL
	// the only constant across rows matching the original label filter.
	const createItem = `CREATE TABLE %s AS SELECT * FROM (VALUES
		(1,9,2,CAST(NULL AS INTEGER),4,'wanted'),(2,9,2,NULL,4,'wanted'),
		(2,9,2,NULL,4,'wanted'),(3,8,5,%s,9,'wanted'),(4,8,5,7,9,'excluded')) t(k,b,c,g,m,label)`
	h.exec(fmt.Sprintf(createItem, "it_uo_item", "NULL"))
	h.exec(`CREATE TABLE it_uo_date AS SELECT * FROM (VALUES (1,2001),(2,2002)) t(k,y)`)
	h.exec(`CREATE TABLE it_uo_return AS SELECT ord,k,qty,CAST(amt AS DECIMAL(7,2)) AS amt FROM (VALUES
		(10,1,2,2.00),(10,2,50,50.00),
		(12,2,NULL,NULL),(12,2,NULL,NULL)) t(ord,k,qty,amt)`)
	const leaf = `SELECT d.y,i.b,i.c,i.g,i.m,f.q-COALESCE(r.qty,0) qty,f.amt-COALESCE(r.amt,0.0) amt
		FROM it_uo_fact f JOIN it_uo_item i ON f.k=i.k JOIN it_uo_date d ON f.d=d.k
		LEFT JOIN it_uo_return r ON f.ord=r.ord AND f.k=r.k
		WHERE i.label='wanted' AND d.y IN (2001,2002) AND f.lane=%d`
	query := "WITH u AS (" + fmt.Sprintf(leaf, 1) + " UNION " + fmt.Sprintf(leaf, 2) + " UNION " + fmt.Sprintf(leaf, 3) +
		") SELECT y,b,c,g,m,COUNT(*),SUM(qty),SUM(amt) FROM u GROUP BY y,b,c,g,m"
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_PROJECTED_UNION_OPERANDS", mode)
		h.expectRows(query, "2001|9|2|NULL|4|2|7|21.00")
		m := projectedJoinMetrics(t, h, query)
		if m["shared_union_distincts"] != 1 ||
			(m["projected_union_operand_arms"] == 3 && m["projected_union_operand_tuples"] == 3) != (mode == "1") {
			t.Fatalf("projected mode %s did not preserve one shared DISTINCT: %v", mode, m)
		}
	}

	// Give the unreferenced matching item a non-NULL g in a fresh
	// immutable projection so the only change is the failed constant proof.
	h.exec(fmt.Sprintf(createItem, "it_uo_nonconstant", "7"))
	func() {
		store, ctx, pin := h.inspectionSnapshot(h.rawClient())
		defer pin.release()
		item := snapshotTableTest(t, store, ctx, "it_uo_nonconstant")
		if item.SnapshotArrow == nil || item.SnapshotOverlay || len(item.SnapshotSegments) != 0 {
			t.Fatal("nonconstant items require an immutable projection")
		}
	}()
	nonconstant := strings.ReplaceAll(query, "it_uo_item", "it_uo_nonconstant")
	h.expectRows(nonconstant, "2001|9|2|NULL|4|2|7|21.00")
	if m := projectedJoinMetrics(t, h, nonconstant); m["projected_union_operand_arms"] != 0 || m["shared_union_distincts"] != 1 {
		t.Fatalf("nonconstant eligible item rows must use the shared DISTINCT fallback: %v", m)
	}

	h.exec(`CREATE TABLE it_uo_unique AS SELECT DISTINCT k,b,c,g,m,label FROM it_uo_item`)
	unique := strings.ReplaceAll(query, "it_uo_item", "it_uo_unique")
	t.Setenv(projectedUnionDateFirstOption, "1")
	h.expectRows(query, "2001|9|2|NULL|4|2|7|21.00")
	if m := projectedJoinMetrics(t, h, query); m["projected_union_date_first_arms"] != 0 || m["projected_union_operand_arms"] != 3 {
		t.Fatalf("duplicate item keys must retain exactly the ordinary native route: %v", m)
	}
	h.expectRows(unique, "2001|9|2|NULL|4|2|7|21.00")
	if m := projectedJoinMetrics(t, h, unique); m["projected_union_date_first_arms"] != 3 || m["shared_union_distincts"] != 1 {
		t.Fatalf("expected three date-first arms sharing the exact global DISTINCT: %v", m)
	}
}
