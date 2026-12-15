// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"strings"
	"testing"
)

func TestBindCompactJoinedSet(t *testing.T) {
	query := `WITH f(cust, day) AS (VALUES (1, 2)),
		d(dk, sold, month) AS (VALUES (2, CAST('2001-01-01' AS date), 1200)),
		c(ck, surname, given) AS (VALUES (1, 'N', 'F'))
	SELECT DISTINCT c.surname, c.given, d.sold
	FROM f, d, c WHERE f.day = d.dk AND f.cust = c.ck AND d.month BETWEEN 1200 AND 1211`
	bind := func(q string) (*selectPlan, [3]columnMeta, bool) {
		t.Helper()
		ps, err := ParseScript(q)
		if err != nil {
			t.Fatal(err)
		}
		e := &executor{cache: newExecCache()}
		plan, err := e.planSelect(context.Background(), ps[0].Stmt.(*SelectStmt), nil)
		if err != nil {
			t.Fatal(err)
		}
		lower, _, fields, ok := bindCompactJoinedSet(context.Background(), plan)
		return lower, fields, ok
	}
	lower, fields, ok := bind(query)
	if !ok || len(lower.meta.join.items) != 2 || lower.items[0].name != "f.cust" ||
		lower.items[1].name != "d.sold" || fields[0].field() != "ck" ||
		fields[1].field() != "surname" || fields[2].field() != "given" {
		t.Fatalf("incorrect compact join binding: %v, fields %v", ok, fields)
	}
	for i, scales := range []map[string]int32{
		{"cust": 0, "day": 0},
		{"dk": 0, "sold": 0, "month": 0},
	} {
		item := lower.meta.join.items[i]
		base := *item.base
		base.SnapshotArrow = &arrowSegmentProjection{Scales: scales}
		item.base = &base
	}
	_, wire, bound := bindArrowTableJoin(lower, wherePlan{residual: lower.sel.Where}, []*Func{{Name: "COUNT", Star: true}},
		&evalEnv{ctx: context.Background()}, 1)
	if !bound || len(wire.Keys) != 1 || len(wire.Aggregate.Groups) != 2 || len(wire.Aggregate.Filters) != 2 {
		t.Fatalf("compact native tuple binding failed: %v, program %+v", bound, wire)
	}
	if _, _, ok := bind(query + " AND c.given = 'F'"); ok {
		t.Fatal("removed a customer relation with its own filter")
	}
	if _, _, ok := bind(strings.Replace(query, " AND f.cust = c.ck", "", 1)); ok {
		t.Fatal("removed a customer relation without its key equality")
	}
}
