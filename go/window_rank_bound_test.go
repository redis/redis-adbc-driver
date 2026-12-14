// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func boundedRankRun(t *testing.T, query, enabled string) ([][]Value, int64, int64) {
	t.Helper()
	t.Setenv(boundedWindowRankOption, enabled)
	stmts, err := ParseScript(query)
	if err != nil {
		t.Fatal(err)
	}
	metrics := &arrowHashScanMetrics{}
	ctx := context.WithValue(context.Background(), arrowHashScanMetricsKey{}, metrics)
	e := &executor{cache: newExecCache()}
	p, err := e.planSelect(ctx, stmts[0].Stmt.(*SelectStmt), nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := e.runSelect(ctx, p, nil)
	if err != nil {
		t.Fatal(err)
	}
	return rows, metrics.boundedRankInputs.Load(), metrics.boundedRankRows.Load()
}

func TestBoundedWindowRankPeersAndNullOrder(t *testing.T) {
	const q = `SELECT * FROM (SELECT p,id,v,RANK() OVER(PARTITION BY p ORDER BY v %s) rk
		FROM (SELECT p,id,CAST(v AS DECIMAL(19,2)) v FROM (VALUES
		('a',10,90071992547409.93),('a',14,7.0),('a',11,8.0),('a',13,8.00),('a',12,8.0),('a',15,NULL),
		(NULL,20,3.0),(NULL,21,NULL),(NULL,22,3.00),(NULL,23,NULL),(NULL,24,2.00),
		('z',30,NULL),('z',31,NULL),('z',32,NULL),('z',33,NULL)) src(p,id,v)) typed) r
		WHERE r.rk<=3 ORDER BY p NULLS FIRST,id LIMIT 11 OFFSET 1`
	for _, order := range []string{"DESC", "DESC NULLS LAST", "ASC", "ASC NULLS FIRST"} {
		t.Run(order, func(t *testing.T) {
			query := fmt.Sprintf(q, order)
			want, _, _ := boundedRankRun(t, query, "0")
			got, input, kept := boundedRankRun(t, query, "1")
			if input != 15 || kept <= 9 || kept >= input || !reflect.DeepEqual(got, want) {
				t.Fatalf("bounded %d→%d: got %v, want %v", input, kept, got, want)
			}
		})
	}
}

func TestBoundedWindowRankRollup(t *testing.T) {
	// The category subtotal and 98 detail rows precede a four-way tie. Every
	// boundary peer must reach the final lexicographic LIMIT calculation.
	values := make([]string, 0, 107)
	for i := range 106 {
		amount := 98 - i
		if i >= 98 {
			amount = min(0, 101-i)
		}
		values = append(values, fmt.Sprintf("('a',%d,%d)", i, amount))
	}
	values = append(values, "(NULL,200,1)")
	q := `SELECT * FROM (SELECT category,id,amount,RANK() OVER(PARTITION BY category ORDER BY amount DESC) rk
		FROM (SELECT category,id,SUM(CAST(v AS DECIMAL(10,2))) amount
		FROM (VALUES ` + strings.Join(values, ",") + `) data(category,id,v)
		GROUP BY ROLLUP(category,id)) subtotals) ranked
		WHERE rk<=100 ORDER BY category NULLS FIRST,id DESC NULLS FIRST,amount,rk LIMIT 20`
	want, _, _ := boundedRankRun(t, q, "0")
	got, input, kept := boundedRankRun(t, q, "1")
	if input != 110 || kept != 106 || !reflect.DeepEqual(got, want) {
		t.Fatalf("rollup bounded %d→%d got %v, want %v", input, kept, got, want)
	}
}

func TestBoundedWindowRankFallback(t *testing.T) {
	const q = `SELECT * FROM (SELECT p,id,%s OVER(PARTITION BY p ORDER BY v DESC) rk%s
		FROM (VALUES ('a',1,5),('a',2,2),('a',3,5),('b',4,6)) vals(p,id,v)%s) r
		WHERE %s ORDER BY id`
	for _, tc := range []struct{ fn, projection, child, predicate string }{
		{"DENSE_RANK()", "", "", "rk<=2"},
		{"RANK()", ",id+1 AS generated", "", "rk<=2"},
		{"RANK()", ",ROW_NUMBER() OVER(ORDER BY id) AS other", "", "rk<=2"},
		{"RANK()", "", " LIMIT 4", "rk<=2"},
		{"RANK()", "", "", "rk<=2 AND id>1"},
		{"RANK()", "", "", "rk<=129"},
	} {
		query := fmt.Sprintf(q, tc.fn, tc.projection, tc.child, tc.predicate)
		want, _, _ := boundedRankRun(t, query, "0")
		got, input, _ := boundedRankRun(t, query, "1")
		if input != 0 || !reflect.DeepEqual(got, want) {
			t.Fatalf("unsupported rank shape changed result: %s %v %v", query, got, want)
		}
	}
	const slots = boundedWindowRankPartitions + 1
	values := make([]string, 0, slots)
	for i := range slots {
		values = append(values, fmt.Sprintf("(%d,%d)", i, slots-i))
	}
	query := `SELECT * FROM (SELECT id,RANK() OVER(PARTITION BY id ORDER BY v DESC) rk
		FROM (VALUES ` + strings.Join(values, ",") + `) vals(id,v)) r WHERE rk<=2 ORDER BY id`
	want, _, _ := boundedRankRun(t, query, "0")
	got, input, _ := boundedRankRun(t, query, "1")
	if input != 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("partition budget fallback changed %d rows", len(got))
	}
}
