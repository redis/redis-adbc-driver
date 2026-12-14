// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"reflect"
	"sort"
	"testing"
)

// TPC-DS Q72 LEFT JOINs promotion and catalog_returns to catalog_sales, a
// branch of the inventory fact. An outer item joined to a non-fact table was
// refused, so the whole join ran eagerly and held every joined row. It is now
// a leaf of that table's branch, which the branch's own join (eager, or a
// nested streamed snowflake) keeps a LEFT JOIN. In the fixture, orders is the
// branch of the lineitem fact; customers 40 and every 17th order's have NULL
// keys, and customer key 41 has no row.
var outerBranchQueries = map[string]string{
	"leaf": `SELECT l_orderkey, l_price, o_custkey, c_custkey, c_nationkey
		FROM lineitem JOIN orders ON l_orderkey = o_orderkey JOIN supplier ON l_suppkey = s_suppkey
		LEFT JOIN customer ON o_custkey = c_custkey AND c_nationkey < 4 WHERE s_nationkey < 5`,
	// Q72: two outer leaves, one deeper in the branch, a residual inside the
	// branch, one between the fact and the branch, and CASE over the outer
	// columns.
	"Q72": `SELECT n_name, o_orderdate,
		SUM(CASE WHEN c2.c_custkey IS NULL THEN 1 ELSE 0 END) AS no_promo,
		SUM(CASE WHEN c2.c_custkey IS NOT NULL THEN 1 ELSE 0 END) AS promo,
		COUNT(r_name), COUNT(*)
		FROM lineitem JOIN orders ON l_orderkey = o_orderkey
		JOIN customer c1 ON o_custkey = c1.c_custkey
		JOIN nation ON c1.c_nationkey = n_nationkey
		JOIN supplier ON l_suppkey = s_suppkey
		LEFT JOIN customer c2 ON o_custkey = c2.c_custkey AND c2.c_nationkey = 1
		LEFT JOIN region ON n_regionkey = r_regionkey AND r_name <> 'ASIA'
		WHERE n_nationkey < o_orderkey AND l_qty < o_custkey AND s_nationkey <> 3
		GROUP BY n_name, o_orderdate ORDER BY n_name, o_orderdate`,
	"anti join": `SELECT l_orderkey, l_suppkey, o_custkey FROM lineitem JOIN orders ON l_orderkey = o_orderkey
		JOIN supplier ON l_suppkey = s_suppkey LEFT JOIN customer ON o_custkey = c_custkey AND c_nationkey < 3
		WHERE c_custkey IS NULL`,
	// A condition on the outer member and another branch applies after the
	// extension, to complete rows.
	"cross-branch residual": `SELECT l_orderkey, s_nationkey, c_nationkey FROM lineitem JOIN orders ON l_orderkey = o_orderkey
		JOIN supplier ON l_suppkey = s_suppkey LEFT JOIN customer ON o_custkey = c_custkey
		WHERE c_nationkey IS NULL OR c_nationkey < s_nationkey`,
	// A later inner join's ON reads the outer member and its partner. Unlike
	// WHERE, nothing re-checks it on the result: it must stay a residual of
	// the whole shape, not a condition of the branch's join, where the outer
	// columns are still missing.
	"later ON on the member": `SELECT l_orderkey, o_orderkey, o_custkey, c_custkey FROM lineitem JOIN orders ON l_orderkey = o_orderkey
		LEFT JOIN customer ON o_custkey = c_custkey AND c_nationkey < 4
		JOIN supplier ON l_suppkey = s_suppkey AND (c_custkey IS NULL OR c_custkey > o_orderkey)`,
	"composite ON": `SELECT l_orderkey, o_orderkey, o_custkey, c2.c_custkey
		FROM lineitem JOIN orders ON l_orderkey = o_orderkey JOIN supplier ON l_suppkey = s_suppkey
		JOIN customer c1 ON o_custkey = c1.c_custkey
		LEFT JOIN customer c2 ON c2.c_custkey = c1.c_custkey AND c2.c_nationkey = c1.c_nationkey AND c2.c_custkey > 5`,
}

func TestSnowflakeOuterBranchLeafMatchesEagerJoin(t *testing.T) {
	for name, q := range outerBranchQueries {
		t.Run(name, func(t *testing.T) {
			e, p, jp := snowflakeTestShape(t, q)
			s, ok := e.planSnowflakeShape(context.Background(), jp, map[string]bool{}, p.sel.Where)
			if !ok {
				t.Fatal("outer branch leaf not admitted")
			}
			left := 0
			for _, d := range s.dims {
				if d.outer {
					t.Fatalf("outer dimension %d: every outer item is inside a branch", d.item)
				}
				if d.branch == nil {
					continue
				}
				inner := true
				for k, it := range d.branch.items {
					if it.kind == "LEFT" {
						left++
						inner = false
						if !it.nullable || it.on == nil || len(it.extra) > 0 || !jp.items[d.branchItems[k]].nullable {
							t.Fatalf("branch item %d: kind %s nullable %v on %v extra %v", k, it.kind, it.nullable, it.on, it.extra)
						}
					} else if !inner {
						t.Fatalf("branch item %d (%s) follows a LEFT JOIN", k, it.kind)
					}
				}
			}
			if want := map[string]int{"Q72": 2}[name]; left != max(want, 1) {
				t.Fatalf("%d LEFT JOIN branch items, want %d", left, max(want, 1))
			}
			want, wantKind := snowflakeRun(t, q, 1<<62)
			if wantKind == "streaming_snowflake_join" || len(want) == 0 {
				t.Fatalf("eager plan %q, %d rows", wantKind, len(want))
			}
			sort.Strings(want)
			// 1: the orders branch is itself a streamed snowflake; 200: only
			// the lineitem fact streams, and the branch joins eagerly.
			for _, minFact := range []int64{1, 200} {
				got, kind := snowflakeRun(t, q, minFact)
				if kind != "streaming_snowflake_join" {
					t.Fatalf("min fact %d: plan kind %q", minFact, kind)
				}
				sort.Strings(got)
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("min fact %d: got %d rows %.300v\nwant %d rows %.300v", minFact, len(got), got, len(want), want)
				}
			}
		})
	}
}

func TestSnowflakeOuterBranchLeafRejectsUnsafeShapes(t *testing.T) {
	for name, q := range map[string]string{
		// Its preserved side is itself NULL-extended.
		"outer partner": `SELECT COUNT(*) FROM lineitem JOIN orders ON l_orderkey = o_orderkey JOIN supplier ON l_suppkey = s_suppkey
			LEFT JOIN customer ON o_custkey = c_custkey LEFT JOIN nation ON c_nationkey = n_nationkey`,
		// Its ON joins two tables: neither join alone decides the extension.
		"two partners": `SELECT COUNT(*) FROM lineitem JOIN orders ON l_orderkey = o_orderkey JOIN supplier ON l_suppkey = s_suppkey
			LEFT JOIN customer ON o_custkey = c_custkey AND c_nationkey = s_nationkey`,
		"fact and branch partners": `SELECT COUNT(*) FROM lineitem JOIN orders ON l_orderkey = o_orderkey JOIN supplier ON l_suppkey = s_suppkey
			LEFT JOIN customer ON o_custkey = c_custkey AND c_custkey = l_qty`,
		"preserved-side ON filter": `SELECT COUNT(*) FROM lineitem JOIN orders ON l_orderkey = o_orderkey JOIN supplier ON l_suppkey = s_suppkey
			LEFT JOIN customer ON o_custkey = c_custkey AND o_orderdate > CAST('1994-06-01' AS DATE)`,
		"non-equi ON": `SELECT COUNT(*) FROM lineitem JOIN orders ON l_orderkey = o_orderkey JOIN supplier ON l_suppkey = s_suppkey
			LEFT JOIN customer ON o_custkey = c_custkey AND c_nationkey < o_orderkey`,
	} {
		t.Run(name, func(t *testing.T) {
			e, p, jp := snowflakeTestShape(t, q)
			if _, ok := e.planSnowflakeShape(context.Background(), jp, map[string]bool{}, p.sel.Where); ok {
				t.Fatal("unsafe outer shape admitted")
			}
		})
	}
}
