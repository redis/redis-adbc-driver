// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// TPC-DS Q72's d1.d_week_seq = d2.d_week_seq is a residual between two
// branches of the inventory fact: d1, filtered to one year, hangs off
// catalog_sales, and d2 joins inventory itself. The streamed join kept every
// d2 date, so inventory's key demand could not follow d1's year. A side
// without filters of its own is now read after the other, through its
// values, and rows of either side whose value the other lacks, or a NULL,
// drop before the demand. In wk, every 13th week is NULL.
func crossKeyWeeks() string {
	var rows []string
	for k := 1; k <= 60; k++ {
		week := fmt.Sprint(k / 7)
		if k%13 == 0 {
			week = "NULL"
		}
		rows = append(rows, fmt.Sprintf("(%d, %s)", k, week))
	}
	return ", wk(w_key, w_week) AS (VALUES " + strings.Join(rows, ",") + ") "
}

var crossKeyQueries = map[string]string{
	"Q72 weeks": crossKeyWeeks() + `SELECT o_orderkey, w1.w_week, w2.w_key, COUNT(*) FROM lineitem JOIN orders ON l_orderkey = o_orderkey
		JOIN wk w1 ON o_custkey = w1.w_key JOIN wk w2 ON l_partkey = w2.w_key JOIN supplier ON l_suppkey = s_suppkey
		WHERE w1.w_week = w2.w_week AND w1.w_key < 15 GROUP BY o_orderkey, w1.w_week, w2.w_key`,
	// The whole of TPC-H Q5, whose c_nationkey = s_nationkey has NULLs on
	// both sides.
	"Q5": snowflakeQueries["q5"],
	// The WHERE equality rejects w1's NULL extension, so the LEFT JOIN is an
	// inner join (reduceOuterJoins). An outer item joins only through its own
	// ON, a tree edge, so no equality between branches reads one.
	"reduced LEFT JOIN": crossKeyWeeks() + `SELECT l_orderkey, w1.w_week, w2.w_key FROM lineitem JOIN orders ON l_orderkey = o_orderkey
		LEFT JOIN wk w1 ON o_custkey = w1.w_key JOIN wk w2 ON l_partkey = w2.w_key JOIN supplier ON l_suppkey = s_suppkey
		WHERE w1.w_week = w2.w_week AND w2.w_key > 3`,
	// The side without filters of its own is a branch: its member w1 reads
	// only w2's weeks.
	"branch read sideways": crossKeyWeeks() + `SELECT l_orderkey, w1.w_week, w2.w_key FROM lineitem JOIN orders ON l_orderkey = o_orderkey
		JOIN wk w1 ON o_custkey = w1.w_key JOIN wk w2 ON l_partkey = w2.w_key JOIN supplier ON l_suppkey = s_suppkey
		WHERE w2.w_key < 12 AND w1.w_week = w2.w_week`,
}

// crossKeySideways are the dimensions each query reads sideways: those
// without filters of their own (w2, or the orders branch). Both of Q5's
// branches have filters.
var crossKeySideways = map[string]float64{"Q72 weeks": 1, "Q5": 0, "reduced LEFT JOIN": 1, "branch read sideways": 1}

func TestSnowflakeCrossKeysReduceDimensions(t *testing.T) {
	for name, q := range crossKeyQueries {
		t.Run(name, func(t *testing.T) {
			e, p, jp := snowflakeTestShape(t, q)
			s, ok := e.planSnowflakeShape(context.Background(), jp, map[string]bool{}, p.sel.Where)
			if !ok || len(s.crossKeys) != 1 {
				t.Fatalf("admitted %v, cross keys %+v", ok, s)
			}
			e.diagnostics = &executionDiagnostics{}
			var streamed []string
			handled, err := e.streamJoinPages(context.Background(), jp, map[string]bool{}, p.sel.Where, nil, false, func(rows []map[string]Value) error {
				for _, r := range rows {
					streamed = append(streamed, fmt.Sprint(len(r)))
				}
				return nil
			})
			if !handled || err != nil {
				t.Fatalf("handled %v, %v", handled, err)
			}
			var plan map[string]any
			if raw := e.diagnostics.plan.Load(); raw == nil || json.Unmarshal(*raw, &plan) != nil {
				t.Fatal("no plan")
			}
			dropped, _ := plan["cross_key_dropped"].(float64)
			sideways, _ := plan["sideways_filters"].(float64)
			if sideways != crossKeySideways[name] || dropped == 0 && sideways == 0 {
				t.Fatalf("%v dimension rows dropped, %v sideways filters: %v", dropped, sideways, plan)
			}
			want, _ := snowflakeRun(t, q, 1<<62)
			got, kind := snowflakeRun(t, q, 1)
			if kind != "streaming_snowflake_join" || len(want) == 0 {
				t.Fatalf("plan %q, %d eager rows", kind, len(want))
			}
			sort.Strings(got)
			sort.Strings(want)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %d rows %.300v\nwant %d rows %.300v", len(got), got, len(want), want)
			}
		})
	}
}

// Only equalities between two branches reduce: not a branch's own residual,
// one with the fact, or another comparison.
func TestSnowflakeCrossKeysOnlyBetweenInnerBranches(t *testing.T) {
	for name, q := range map[string]string{
		"inside a branch": crossKeyWeeks() + `SELECT COUNT(*) FROM lineitem JOIN orders ON l_orderkey = o_orderkey
			JOIN wk w1 ON o_custkey = w1.w_key JOIN wk w2 ON o_orderkey = w2.w_key JOIN supplier ON l_suppkey = s_suppkey
			WHERE w1.w_week = w2.w_week`,
		"with the fact": crossKeyWeeks() + `SELECT COUNT(*) FROM lineitem JOIN orders ON l_orderkey = o_orderkey
			JOIN supplier ON l_suppkey = s_suppkey WHERE l_partkey = o_custkey`,
		"inequality": crossKeyWeeks() + `SELECT COUNT(*) FROM lineitem JOIN orders ON l_orderkey = o_orderkey
			JOIN wk w1 ON o_custkey = w1.w_key JOIN wk w2 ON l_partkey = w2.w_key JOIN supplier ON l_suppkey = s_suppkey
			WHERE w1.w_week < w2.w_week`,
	} {
		t.Run(name, func(t *testing.T) {
			e, p, jp := snowflakeTestShape(t, q)
			s, ok := e.planSnowflakeShape(context.Background(), jp, map[string]bool{}, p.sel.Where)
			if !ok {
				t.Fatal("not admitted")
			}
			if len(s.crossKeys) != 0 {
				t.Fatalf("cross keys %+v", s.crossKeys)
			}
			want, _ := snowflakeRun(t, q, 1<<62)
			got, kind := snowflakeRun(t, q, 1)
			if kind != "streaming_snowflake_join" || !reflect.DeepEqual(got, want) {
				t.Fatalf("plan %q: got %v, want %v", kind, got, want)
			}
		})
	}
}
