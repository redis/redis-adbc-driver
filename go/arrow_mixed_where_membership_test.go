// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestBoundedMixedWhereMembershipKeys(t *testing.T) {
	meta := &tableMeta{Columns: []columnMeta{
		{Name: "k", Type: typeInt32}, {Name: "other", Type: typeInt32},
	}}
	for _, test := range []struct {
		expr string
		want bool
	}{
		{"k IN (1,2,3,4,5,6,7,8,9,10)", true},
		{"k IN (1,2,3,4,5,6,7,8,9,10,11)", false},
		{"k = 1 OR other = 2", false},
		{"k = 1 OR k = NULL", false},
		{"k = 2147483648", false},
		{"k > 1", false},
		{"k NOT IN (1,2)", false},
	} {
		t.Run(test.expr, func(t *testing.T) {
			if got := boundedMixedWhereMembershipKeys(meta, parseTestExpr(t, test.expr)); got != test.want {
				t.Fatalf("admitted = %v, want %v", got, test.want)
			}
		})
	}
}

func TestMixedWhereMembershipScope(t *testing.T) {
	s := &store{}
	pin := &snapshotPin{root: "root"}
	scope := &snapshotScope{store: s, pin: pin, id: "root"}
	ctx := context.WithValue(t.Context(), snapshotContextKey{}, scope)
	if got := mixedWhereMembershipScope(ctx, s); got != scope {
		t.Fatal("matching private statement scope rejected")
	}
	for _, test := range []struct {
		name string
		set  func()
	}{
		{"different pinned root", func() { pin.root = "other" }},
		{"restricted reader", func() { s.restrictedReader = true }},
		{"restricted pin", func() { pin.reader = true }},
		{"writing scope", func() { scope.write = true }},
		{"partition scope", func() { scope.partition = true }},
	} {
		t.Run(test.name, func(t *testing.T) {
			pin.root, s.restrictedReader, pin.reader, scope.write, scope.partition = "root", false, false, false, false
			test.set()
			if got := mixedWhereMembershipScope(ctx, s); got != nil {
				t.Fatal("unproven statement scope admitted")
			}
		})
	}
}

func TestMixedWhereMembershipResolvesOwnedPhysicalField(t *testing.T) {
	const data = "0123456789abcdef0123456789abcdef"
	outer := columnMeta{Name: "i.id", Type: typeString}
	inner := columnMeta{Name: "id", Field: "stored_id", Type: typeString}
	for _, tc := range []struct {
		name   string
		change func(*joinItem, *columnMeta)
		want   bool
	}{
		{name: "qualified logical slot and same physical field", want: true},
		{name: "wrong owner", change: func(owner *joinItem, _ *columnMeta) { owner.prefix = "other." }},
		{name: "different physical field", change: func(_ *joinItem, rhs *columnMeta) { rhs.Field = "" }},
		{name: "different type", change: func(owner *joinItem, _ *columnMeta) {
			owner.base.Columns[0].Type = typeInt64
		}},
		{name: "encoding", change: func(owner *joinItem, _ *columnMeta) {
			owner.base.Columns[0].Encoding = "encoded"
		}},
		{name: "older stored rows", change: func(owner *joinItem, _ *columnMeta) {
			owner.base.Columns[0].MissingThrough = 1
		}},
		{name: "different projected generation", change: func(owner *joinItem, _ *columnMeta) {
			owner.base.SnapshotArrow.Data = "other"
		}},
		{name: "missing text projection", change: func(owner *joinItem, _ *columnMeta) {
			delete(owner.base.SnapshotArrow.Strings, "stored_id")
		}},
		{name: "conflicting numeric scale", change: func(owner *joinItem, _ *columnMeta) {
			owner.base.SnapshotArrow.Scales["stored_id"] = 0
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := &joinItem{prefix: "i.", base: &tableMeta{
				KeyPrefix: snapshotRows(data),
				Columns:   []columnMeta{inner},
				SnapshotArrow: &arrowSegmentProjection{Data: data, Scales: map[string]int32{},
					Strings: map[string]bool{"stored_id": true}},
			}}
			rhs := inner
			if tc.change != nil {
				tc.change(item, &rhs)
			}
			if got := sameMixedWhereMembershipField(item, outer, rhs); got != tc.want {
				t.Fatalf("admitted = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestMixedWhereMembershipArms(t *testing.T) {
	column := columnMeta{Name: "id", Type: typeString}
	var rows [][]Value
	for i := 9; i >= 1; i-- {
		rows = append(rows, []Value{stringValue(fmt.Sprint(i))})
	}
	rows = append(rows, []Value{stringValue("1")})
	arms, ok := mixedWhereMembershipArms(column, rows)
	if !ok || len(arms) != 2 || arms[0][0].column != column || arms[1][0].column != column ||
		arms[0][0].atom.Kind != "text_in" || !slices.Equal(arms[0][0].atom.Values, []string{"1", "2", "3", "4", "5", "6", "7", "8"}) ||
		arms[1][0].atom.Kind != "text_eq" || arms[1][0].atom.Value == nil || *arms[1][0].atom.Value != "9" {
		t.Fatalf("unexpected 8+1 split: %v, %v", arms, ok)
	}
	var tooMany [][]Value
	for i := range 17 {
		tooMany = append(tooMany, []Value{stringValue(fmt.Sprint(i))})
	}
	for _, bad := range [][][]Value{
		nil, append(slices.Clone(rows), []Value{nullValue(typeString)}),
		{{intValue(typeInt64, 1)}}, {{stringValue(strings.Repeat("x", 129))}},
		{{stringValue(string([]byte{0xff}))}}, tooMany,
	} {
		if got, ok := mixedWhereMembershipArms(column, bad); ok || got != nil {
			t.Fatal("unproven membership set admitted")
		}
	}
}

func TestArrowMixedWherePrefixMembershipLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_MIXED_WHERE_PREFIX_MEMBERSHIP_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with ARROW.SEGMENT.TABLEJOIN.PLAN.V14")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv(arrowMixedWherePrefixOption, "1")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_mixed_mem_f:addr,sold,item,amount;public.it_mixed_mem_a:k,zip:text;public.it_mixed_mem_d:k,y;public.it_mixed_mem_i:k,id:text;public.it_mixed_mem_copy:k,id:text")
	names := []string{"it_mixed_mem_f", "it_mixed_mem_a", "it_mixed_mem_d", "it_mixed_mem_i", "it_mixed_mem_copy"}
	h.dropTables(names...)
	t.Cleanup(func() { h.dropTables(names...) })
	h.exec(`CREATE TABLE it_mixed_mem_f AS SELECT addr,sold,item,CAST(amount AS DECIMAL(7,2)) AS amount
		FROM (VALUES (1,1,30,7),(1,1,31,11),(2,1,30,3),(2,1,32,13)) v(addr,sold,item,amount)`)
	h.exec(`CREATE TABLE it_mixed_mem_a AS SELECT * FROM (VALUES (1,'85669é'),(2,'outside')) v(k,zip)`)
	h.exec(`CREATE TABLE it_mixed_mem_d AS SELECT * FROM (VALUES (1,2001),(2,2000)) v(k,y)`)
	h.exec(`CREATE TABLE it_mixed_mem_i AS SELECT * FROM (VALUES
		(1,'alpha'),(2,'alpha'),(3,'c'),(4,'d'),(5,'e'),(6,'f'),(7,'g'),(8,'h'),(9,'i'),(10,'j'),
		(30,'alpha'),(31,'outside'),(32,NULL)) v(k,id)`)
	h.exec(`CREATE TABLE it_mixed_mem_copy AS SELECT * FROM it_mixed_mem_i`)
	const rhs = `SELECT x.id FROM it_mixed_mem_i x WHERE x.k IN (1,2,3,4,5,6,7,8,9,10)`
	const query = `SELECT a.zip,SUM(f.amount) FROM it_mixed_mem_f f,it_mixed_mem_a a,it_mixed_mem_d d,it_mixed_mem_i i
		WHERE f.addr=a.k AND f.sold=d.k AND f.item=i.k AND d.y=2001
		AND (SUBSTRING(a.zip,1,5) IN ('85669','86197') OR i.id IN (` + rhs + `))
		GROUP BY a.zip ORDER BY a.zip`
	want := []string{"85669é|18.00", "outside|3.00"}
	for _, flag := range []string{"0", "1"} {
		t.Setenv(arrowMixedWhereMembershipOption, flag)
		h.expectRows(query, want...)
		metrics := projectedJoinMetrics(t, h, query)
		if flag == "1" && (metrics["managed_mixed_where_membership_plans"] != 1 || metrics["managed_mixed_where_leaves"] != 3) ||
			flag == "0" && (metrics["managed_mixed_where_membership_plans"] != 0 || metrics["managed_multi_join_attempts"] != 0) {
			t.Fatalf("mode %s: unexpected native membership receipt: %v", flag, metrics)
		}
	}
	for _, query := range []string{
		strings.Replace(query, rhs, strings.Replace(rhs, "9,10", "9,32", 1), 1),
		strings.Replace(query, rhs, strings.Replace(rhs, "it_mixed_mem_i", "it_mixed_mem_copy", 1), 1),
		strings.Replace(query, rhs, strings.Replace(rhs, "9,10", "9,10,33", 1), 1),
	} {
		h.expectRows(query, want...)
		metrics := projectedJoinMetrics(t, h, query)
		if metrics["managed_mixed_where_membership_plans"] != 0 || metrics["managed_multi_join_attempts"] != 0 {
			t.Fatalf("unproven native membership plan: %v", metrics)
		}
	}
}
