// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// TPC-DS Q72's d3.d_date > d1.d_date + 5 is date arithmetic, which a streamed
// join refused as a residual: d1.d_date + 5 fails for a date within five days
// of the date32 range, and the streamed join evaluates it on other rows than
// the eager one. The join now streams once no row of d1, through the filters
// the eager join pushes into its scan, is that close; otherwise it falls back
// before reading any row, and returns the eager join's error.
//
// dd's row 7 is 2147483646 days after the epoch, beyond PostgreSQL's DATE
// range but a date32 that date arithmetic reaches.
func dateGuardDates(unsafe bool, n int) string {
	base := time.Date(1994, 1, 1, 0, 0, 0, 0, time.UTC)
	var rows []string
	for k := 1; k <= n; k++ {
		d := fmt.Sprintf("CAST('%s' AS DATE)", base.AddDate(0, 0, (k*37)%90).Format("2006-01-02"))
		if k == 7 && unsafe {
			d = "CAST('5874897-12-31' AS DATE) + 2440740"
		}
		rows = append(rows, fmt.Sprintf("(%d, %s)", k, d))
	}
	return ", dd(d_key, d_date) AS (VALUES " + strings.Join(rows, ",") + ") "
}

var dateGuardQueries = map[string]string{
	// Q72: both dates hang off orders, the lineitem fact's branch.
	"in branch": `SELECT o_orderkey, d1.d_date, d3.d_date, COUNT(*) FROM lineitem JOIN orders ON l_orderkey = o_orderkey
		JOIN dd d1 ON o_custkey = d1.d_key JOIN dd d3 ON o_orderkey = d3.d_key JOIN supplier ON l_suppkey = s_suppkey
		WHERE d3.d_date > d1.d_date + 5 GROUP BY o_orderkey, d1.d_date, d3.d_date`,
	"minus and literal first": `SELECT l_orderkey, d1.d_date, d3.d_date FROM lineitem JOIN orders ON l_orderkey = o_orderkey
		JOIN dd d1 ON o_custkey = d1.d_key JOIN dd d3 ON o_orderkey = d3.d_key JOIN supplier ON l_suppkey = s_suppkey
		WHERE d1.d_date - 3 > d3.d_date OR 20 + d1.d_date <= d3.d_date`,
	// Q72 whole: also a LEFT JOIN off the branch and a fact-branch residual.
	"Q72": `SELECT d1.d_date, SUM(CASE WHEN c_custkey IS NULL THEN 1 ELSE 0 END), COUNT(*)
		FROM lineitem JOIN orders ON l_orderkey = o_orderkey JOIN dd d1 ON o_custkey = d1.d_key
		JOIN dd d3 ON o_orderkey = d3.d_key JOIN supplier ON l_suppkey = s_suppkey
		LEFT JOIN customer ON o_custkey = c_custkey AND c_nationkey = 1
		WHERE d3.d_date > d1.d_date + 5 AND l_qty < o_custkey GROUP BY d1.d_date`,
	// Across branches: a residual of the whole shape on complete rows.
	"across branches": `SELECT l_orderkey, o_orderdate, d_date FROM lineitem JOIN orders ON l_orderkey = o_orderkey
		JOIN dd ON l_qty = d_key JOIN supplier ON l_suppkey = s_suppkey WHERE o_orderdate > d_date + 5`,
}

func dateGuardRun(t *testing.T, q string, minFact int64) ([]string, string, error) {
	t.Helper()
	old := snowflakeMinFactRows
	snowflakeMinFactRows = minFact
	defer func() { snowflakeMinFactRows = old }()
	ps, err := ParseScript(snowflakeFixture() + q)
	if err != nil {
		t.Fatal(err)
	}
	e := &executor{cache: newExecCache(), diagnostics: &executionDiagnostics{}}
	p, err := e.planSelect(context.Background(), ps[0].Stmt.(*SelectStmt), nil)
	if err != nil {
		t.Fatal(err)
	}
	streamed := e.diagnostics.plan.Load() != nil && strings.Contains(string(*e.diagnostics.plan.Load()), "streaming_snowflake_join")
	rows, err := e.runSelect(context.Background(), p, nil)
	streamed = streamed || e.diagnostics.plan.Load() != nil && strings.Contains(string(*e.diagnostics.plan.Load()), `"kind":"streaming_snowflake_join"`)
	var out []string
	for _, r := range rows {
		var fields []string
		for _, v := range r {
			fields = append(fields, partitionValueString(v)+"/"+v.T.Kind.String())
		}
		out = append(out, strings.Join(fields, "|"))
	}
	sort.Strings(out)
	kind := "eager"
	if streamed {
		kind = "streaming_snowflake_join"
	}
	return out, kind, err
}

func TestSnowflakeDateArithmeticResidual(t *testing.T) {
	for name, q := range dateGuardQueries {
		t.Run(name, func(t *testing.T) {
			q := dateGuardDates(false, 125) + q
			e, p, jp := snowflakeTestShape(t, q)
			s, ok := e.planSnowflakeShape(context.Background(), jp, map[string]bool{}, p.sel.Where)
			if !ok || len(s.dateGuards) == 0 {
				t.Fatalf("admitted %v with guards %v", ok, s)
			}
			for _, g := range s.dateGuards {
				if g.item == s.fact || !strings.HasPrefix(g.col, jp.items[g.item].prefix) {
					t.Fatalf("guard %+v, fact %d", g, s.fact)
				}
			}
			want, wantKind, err := dateGuardRun(t, q, math.MaxInt64)
			if err != nil || wantKind != "eager" || len(want) == 0 {
				t.Fatalf("eager %q: %d rows, %v", wantKind, len(want), err)
			}
			for _, minFact := range []int64{1, 200} {
				got, kind, err := dateGuardRun(t, q, minFact)
				if err != nil || kind != "streaming_snowflake_join" {
					t.Fatalf("min fact %d: plan %q, %v", minFact, kind, err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("min fact %d: got %d rows %.300v\nwant %d rows %.300v", minFact, len(got), got, len(want), want)
				}
			}
		})
	}
}

// An unsafe date falls back to the eager join before any row is joined, so
// the outcome is the eager join's: its error where it evaluates that date
// (in branch, Q72), its rows where it does not (an OR decided by its other side,
// or a date no row joins). A pushed filter that excludes the date from the
// operand's rows keeps the streamed join.
func TestSnowflakeDateGuardFallsBack(t *testing.T) {
	for name, q := range dateGuardQueries {
		t.Run(name, func(t *testing.T) {
			q := dateGuardDates(true, 125) + q
			e, p, jp := snowflakeTestShape(t, q)
			e.diagnostics = &executionDiagnostics{}
			handled, err := e.streamJoinPages(context.Background(), jp, map[string]bool{}, p.sel.Where, nil, false, func([]map[string]Value) error {
				t.Fatal("a fact page was joined")
				return nil
			})
			if handled || err != nil {
				t.Fatalf("handled %v, %v", handled, err)
			}
			var plan map[string]any
			if raw := e.diagnostics.plan.Load(); raw == nil || json.Unmarshal(*raw, &plan) != nil || plan["reason"] != "date_arithmetic_range" {
				t.Fatalf("plan %v", plan)
			}
			wantRows, _, want := dateGuardRun(t, q, math.MaxInt64)
			if (want != nil) != (name == "in branch" || name == "Q72") || want != nil && !strings.Contains(want.Error(), "date out of range") {
				t.Fatalf("eager: %d rows, %v", len(wantRows), want)
			}
			got, kind, err := dateGuardRun(t, q, 1)
			if kind == "streaming_snowflake_join" || fmt.Sprint(err) != fmt.Sprint(want) || !reflect.DeepEqual(got, wantRows) {
				t.Fatalf("streamed %q: %d rows, %v; want %d rows, %v", kind, len(got), err, len(wantRows), want)
			}
		})
	}
	q := dateGuardDates(true, 125) + strings.Replace(dateGuardQueries["in branch"], "WHERE ", "WHERE d1.d_key <> 7 AND ", 1)
	want, _, err := dateGuardRun(t, q, math.MaxInt64)
	if err != nil || len(want) == 0 {
		t.Fatalf("eager: %d rows, %v", len(want), err)
	}
	got, kind, err := dateGuardRun(t, q, 1)
	if err != nil || kind != "streaming_snowflake_join" || !reflect.DeepEqual(got, want) {
		t.Fatalf("filtered unsafe date: plan %q, %v\ngot %.300v\nwant %.300v", kind, err, got, want)
	}
}

// The guard reads its operand's rows once more: never the streamed fact's.
func TestSnowflakeDateGuardRefusesFactOperand(t *testing.T) {
	q := dateGuardDates(false, 40) + `SELECT COUNT(*) FROM orders JOIN customer ON o_custkey = c_custkey JOIN dd ON c_custkey = d_key
		WHERE o_orderdate + 5 < d_date`
	e, p, jp := snowflakeTestShape(t, q)
	if s, ok := e.planSnowflakeShape(context.Background(), jp, map[string]bool{}, p.sel.Where); ok {
		t.Fatalf("fact operand admitted: fact %d, guards %+v", s.fact, s.dateGuards)
	}
}
