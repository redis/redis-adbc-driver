// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

const mixedPrefixList = "'85669','86197','88274','83405','86475','85392','85460','80348','81792'"
const mixedPrefixPredicate = "SUBSTRING(a.zip,1,5) IN (" + mixedPrefixList + ")"
const mixedPrefixQuery = `SELECT a.zip,SUM(f.amount)
	FROM it_mixed_prefix_f f,it_mixed_prefix_a a,it_mixed_prefix_d d
	WHERE f.addr=a.k AND f.sold=d.k AND d.y=2001
	AND (` + mixedPrefixPredicate + ` OR a.state IN ('CA','WA','GA') OR f.price>500)
	GROUP BY a.zip ORDER BY a.zip NULLS FIRST`

func TestBindArrowMixedWherePrefixArms(t *testing.T) {
	const tables = `WITH
		it_mixed_prefix_f(addr,sold,price,amount) AS (VALUES
			(1,1,CAST(900 AS DECIMAL(7,2)),CAST(2 AS DECIMAL(7,2)))),
		it_mixed_prefix_a(k,zip,state) AS (VALUES (1,'85669é','CA')),
		it_mixed_prefix_d(k,y) AS (VALUES (1,2001)) `
	for _, test := range []struct {
		name, from, to string
		want           bool
	}{
		{name: "prefix and state lists compact before arm cap", want: true},
		{name: "duplicate literal", from: mixedPrefixList, to: mixedPrefixList + ",'85669'", want: true},
		{name: "non-ASCII literal", from: "'86197'", to: "'é6197'"},
		{name: "short literal", from: "'86197'", to: "'8619'"},
		{name: "NULL literal", from: "'86197'", to: "NULL"},
		{name: "non-leading substring", from: "SUBSTRING(a.zip,1,5)", to: "SUBSTRING(a.zip,2,5)"},
		{name: "subquery inside OR", from: mixedPrefixPredicate, to: "a.zip IN (SELECT zip FROM it_mixed_prefix_a)"},
		{name: "too many literal terms", from: mixedPrefixList, to: mixedPrefixList + ",'12345','12346','12347','12348'"},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, plan := deferredTestPlan(t, tables+strings.Replace(mixedPrefixQuery, test.from, test.to, 1))
			for _, item := range plan.meta.join.items {
				var rows int64 = 1
				projection := &arrowSegmentProjection{Scales: map[string]int32{}, Strings: map[string]bool{},
					Pages: []arrowSegmentBounds{{Rows: 1, IPCBytes: 96}}}
				for _, col := range item.base.Columns {
					if col.Type.Kind == KindString {
						projection.Strings[col.field()] = true
					} else {
						projection.Scales[col.field()] = col.Type.Scale
					}
				}
				item.base.SnapshotRows, item.base.SnapshotArrow = &rows, projection
			}
			where := wherePlan{residual: plan.sel.Where}
			env := e.newEnv(t.Context(), plan.meta.types(), nil)
			_, legacy, _, ok := bindArrowMultiJoinAllCapabilities(plan, where, plan.aggregateCalls(), env,
				true, true, true, false, false, true, true, false, false, false)
			if ok || legacy.mixedWherePrefix {
				t.Fatal("V14 prefix must not bind without negotiated capability")
			}
			_, program, _, ok := bindArrowMultiJoinAllCapabilities(plan, where, plan.aggregateCalls(), env,
				true, true, true, false, false, true, true, false, false, true)
			if ok != test.want {
				t.Fatalf("admitted = %v, want %v", ok, test.want)
			}
			if !ok {
				return
			}
			if !program.mixedWherePrefix || len(program.WhereArms) != 1 || len(program.WhereArms[0]) != 3 {
				t.Fatalf("unexpected grouped program: %+v", program)
			}
			arms := program.WhereArms[0]
			prefix := arms[0][0]
			if prefix.Kind != "text_prefix_in" || prefix.Value != nil || prefix.Op != "" ||
				!slices.Equal(prefix.Values, []string{"80348", "81792", "83405", "85392", "85460", "85669", "86197", "86475", "88274"}) ||
				arms[1][0].Kind != "text_in" || arms[2][0].Kind != "numeric" {
				t.Fatalf("wrong prefix/state/numeric atoms: %+v", arms)
			}
		})
	}
}

func TestArrowMixedWherePrefixPrepareFallback(t *testing.T) {
	for _, message := range []string{
		"ERR unknown command 'ARROW.SEGMENT.TABLEJOIN.PLAN.V14'",
		"ERR invalid Arrow segment table join",
	} {
		if used, err := arrowTableJoinError(t.Context(), arrowTableJoinMixedWherePrefixCommand, errors.New(message)); used || err != nil {
			t.Fatalf("definitive refusal did not fall back: %v, %v", used, err)
		}
	}
	used, err := arrowTableJoinError(t.Context(), arrowTableJoinMixedWherePrefixCommand, errors.New("NOPERM live role denied"))
	if !used || err == nil {
		t.Fatalf("explicit native read must retain ACL error: %v, %v", used, err)
	}
}

func TestArrowMixedWherePrefixArmsLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_MIXED_WHERE_PREFIX_ARMS_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with ARROW.SEGMENT.TABLEJOIN.PLAN.V14")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_mixed_prefix_f:addr,sold,price,amount;public.it_mixed_prefix_a:k,zip:text,state;public.it_mixed_prefix_d:k,y")
	t.Setenv("REDIS_ARROW_MIXED_WHERE_ARMS", "1")
	tables := []string{"it_mixed_prefix_f", "it_mixed_prefix_a", "it_mixed_prefix_d"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_mixed_prefix_f AS SELECT addr,sold,CAST(price AS DECIMAL(7,2)) AS price,CAST(amount AS DECIMAL(7,2)) AS amount
		FROM (VALUES (1,1,900,2),(2,1,10,5),(3,1,10,9),(4,1,900,7),(5,1,NULL,11),(6,1,NULL,13),(7,1,900,17)) v(addr,sold,price,amount)`)
	h.exec(`CREATE TABLE it_mixed_prefix_a AS SELECT * FROM (VALUES
		(1,'85669é','CA'),(1,'85669é','CA'),(2,'8566','TX'),(3,'é85669','TX'),(4,NULL,'TX'),
		(5,'outside','WA'),(6,'outside','TX'),(7,'86197','TX')) v(k,zip,state)`)
	h.exec(`CREATE TABLE it_mixed_prefix_d AS SELECT * FROM (VALUES (1,2001),(2,2000)) v(k,y)`)
	for _, mode := range []string{"0", "1"} {
		t.Setenv(arrowMixedWherePrefixOption, mode)
		h.expectRows(mixedPrefixQuery, "NULL|7.00", "85669é|4.00", "86197|17.00", "outside|11.00")
		m := projectedJoinMetrics(t, h, mixedPrefixQuery)
		if mode == "1" && (m["managed_mixed_where_prefix_plans"] != 1 || m["managed_mixed_where_leaves"] != 3) ||
			mode == "0" && m["managed_mixed_where_prefix_plans"] != 0 {
			t.Fatalf("mode %s: unexpected native prefix receipt: %v", mode, m)
		}
	}
}
