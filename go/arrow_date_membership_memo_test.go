// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
)

func TestArrowDateMembershipMemoProof(t *testing.T) {
	meta := &tableMeta{Schema: "public", Name: "date_dim", SnapshotAccessID: "date",
		Columns:       []columnMeta{{Name: "day", Type: typeDate}, {Name: "week", Type: typeInt32}},
		SnapshotArrow: &arrowSegmentProjection{Data: "date-segment", Scales: map[string]int32{"day": 0, "week": 0}}}
	body := func(outer, inner *tableMeta, alias string, literal Literal) *Subquery {
		sub := &Subquery{Kind: SubqueryIn, X: &ColumnRef{Name: "week", Qualifier: alias}, plan: &selectPlan{
			meta: inner, items: []planItem{{expr: &ColumnRef{Name: "week", Qualifier: alias}, typ: typeInt32}},
			sel: &SelectStmt{Where: &Binary{Op: "=", L: &ColumnRef{Name: "day", Qualifier: alias}, R: &literal}},
		}}
		return &Subquery{Kind: SubqueryIn, plan: &selectPlan{meta: outer,
			items: []planItem{{expr: &ColumnRef{Name: "day", Qualifier: alias}, typ: typeDate}},
			sel:   &SelectStmt{Where: sub}}}
	}
	prove := func(sq *Subquery) ([]arrowDateMembershipProofTerm, bool) {
		var proof []arrowDateMembershipProofTerm
		ok := arrowDateMembershipProof(sq, &proof)
		return proof, ok
	}
	literal := Literal{V: stringValue("2000-06-30"), Unknown: true}
	sq := body(meta, meta, "first", literal)
	original, ok := prove(sq)
	if !ok || len(original) != 4 {
		t.Fatalf("proof failed: %v", original)
	}
	dup, ok := prove(body(meta, meta, "second", literal))
	if !ok || !slices.EqualFunc(original, dup, equalArrowDateMembershipProofTerm) {
		t.Fatal("identically bound columns did not match across aliases")
	}
	different := *meta
	different.KeyPrefix = "other-generation:"
	for _, changed := range []*Subquery{
		body(meta, &different, "second", literal),
		body(&different, meta, "second", literal),
		body(meta, meta, "first", Literal{V: stringValue("2000-06-29"), Unknown: true}),
		body(meta, meta, "first", Literal{V: intValue(typeDate, 0)}),
	} {
		if proof, ok := prove(changed); !ok || slices.EqualFunc(original, proof, equalArrowDateMembershipProofTerm) {
			t.Fatal("different source or literal shared the same DATE membership proof")
		}
	}
	scaled := *meta
	scaled.SnapshotArrow = &arrowSegmentProjection{Scales: map[string]int32{"day": 0, "week": 1}}
	if _, ok := prove(body(meta, &scaled, "first", literal)); ok {
		t.Fatal("accepted a differently scaled physical key")
	}
	if _, ok := prove(body(meta, meta, "first", Literal{V: nullValue(typeDate)})); ok {
		t.Fatal("accepted a NULL comparison in DATE membership proof")
	}
	ctx := context.Background()
	s := &store{restrictedReader: true}
	pin := &snapshotPin{}
	snapshot := &snapshotScope{store: s, pin: pin}
	ctx = context.WithValue(ctx, snapshotContextKey{}, snapshot)
	e := &executor{store: s, cache: newExecCache()}
	if e.arrowDateMembershipMemoScope(ctx).pin != nil {
		t.Fatal("restricted principal used statement DATE membership memo")
	}
	s.restrictedReader = false
	scope := e.arrowDateMembershipMemoScope(ctx)
	e.cache.dateMemberships = []arrowDateMembershipMemoEntry{{scope: scope, proof: original,
		rows: [][]Value{{intValue(typeDate, 0)}}}}
	for _, scope := range []arrowDateMembershipMemoScope{
		{snapshot: snapshot, pin: &snapshotPin{}},
		{snapshot: &snapshotScope{}, pin: pin},
		{snapshot: snapshot, pin: pin, transport: &executionTransport{}},
	} {
		if e.findArrowDateMembership(ctx, scope, original) != nil {
			t.Fatal("DATE membership hit crossed its original read scope")
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if e.findArrowDateMembership(canceled, scope, original) != nil {
		t.Fatal("canceled statement read a memoized result")
	}
}

func TestArrowDateMembershipMemoLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_V10_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software and the Arrow module")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_date_memo_fact:d,k,q;public.it_date_memo_dates:d,w,day")
	t.Setenv("REDIS_ARROW_BOUNDED_DATE_MEMBERSHIP", "1")
	t.Setenv("REDIS_ARROW_NATIVE_DATE_MEMBERSHIP", "1")
	for _, name := range []string{"it_date_memo_fact", "it_date_memo_dates"} {
		h.exec("DROP TABLE IF EXISTS " + name)
		t.Cleanup(func() { h.exec("DROP TABLE IF EXISTS " + name) })
	}
	h.exec(`CREATE TABLE it_date_memo_fact AS SELECT * FROM (VALUES (1,1,8),(2,1,4),(3,2,7)) AS f(d,k,q)`)
	h.exec(`CREATE TABLE it_date_memo_dates AS SELECT * FROM (VALUES
		(1,7,DATE '2000-01-02'),(2,7,DATE '2000-01-03'),(3,8,DATE '2000-01-09'),(4,8,CAST(NULL AS DATE))) d(d,w,day)`)
	arm := func(tag, day string) string {
		return fmt.Sprintf(`SELECT f.k,SUM(f.q) q FROM it_date_memo_fact f,it_date_memo_dates d
			WHERE f.d=d.d AND d.day IN (SELECT %s.day FROM it_date_memo_dates %s
				WHERE %s.w IN (SELECT z.w FROM it_date_memo_dates z WHERE z.day='%s'))
			GROUP BY f.k`, tag, tag, tag, day)
	}
	query := func(a, b string) string {
		return "WITH a AS (" + a + "), b AS (" + b + ") SELECT a.k,a.q,b.q FROM a,b WHERE a.k=b.k"
	}
	same := query(arm("x", "2000-01-02"), arm("y", "2000-01-02"))
	failed := query(arm("x", "2000-01-02"), arm("y", "not-a-date"))
	for _, mode := range []string{"0", "1"} {
		t.Setenv("REDIS_ARROW_BOUNDED_DATE_MEMBERSHIP_MEMO", mode)
		h.expectRows(same, "1|12|12")
		h.expectError(failed, "invalid input syntax for type date")
		m := projectedJoinMetrics(t, h, same)
		if m["lowered_date_memberships"] != 2 ||
			(m["shared_bounded_date_membership_hits"] == 1) != (mode == "1") {
			t.Fatalf("memo mode %s got %v", mode, m)
		}
	}
	nulls := query(arm("x", "2000-01-09"), arm("y", "2000-01-09"))
	h.expectRows(nulls, "2|7|7")
	if m := projectedJoinMetrics(t, h, nulls); m["shared_bounded_date_membership_hits"] != 0 {
		t.Fatalf("memoized a membership returning NULL: %v", m)
	}
}
