// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"math"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestFilteredTailDayRanges(t *testing.T) {
	for _, tc := range []struct {
		predicate string
		want      []int64
	}{
		{"d.dom BETWEEN 1 AND 3 OR d.dom BETWEEN 25 AND 28", []int64{1, 2, 3, 25, 26, 27, 28}},
		{"d.dom BETWEEN 1 AND 9 OR d.dom BETWEEN 25 AND 28", nil},
		{"d.dom BETWEEN 1 AND 3 OR d.other BETWEEN 25 AND 28", nil},
		{"d.dom BETWEEN 3 AND 1 OR d.dom BETWEEN 25 AND 28", nil},
	} {
		_, plan := deferredTestPlan(t, "WITH d(dom,other) AS (VALUES (1,1)) SELECT d.dom FROM d WHERE "+tc.predicate)
		lowered := filteredTailRangeOR(plan.meta, plan.sel.Where)
		if tc.want == nil {
			if lowered != nil {
				t.Fatalf("admitted unsupported ranges %s", tc.predicate)
			}
			continue
		}
		ref, got, ok := bindArrowTableJoinIntegerSet(plan.meta, lowered)
		if !ok || ref.field() != "dom" || !slices.Equal(got, tc.want) {
			t.Fatalf("expected exact seven integer alternatives, got %v %v", got, ok)
		}
	}
}

func TestFilteredTailClosedRangeOwner(t *testing.T) {
	for _, tc := range []struct {
		where string
		owner int
	}{
		{"d.dom BETWEEN 1 AND 2", 1},
		{"d.dom BETWEEN -3 AND 2 AND s.dom IN (1, 2)", 1},
		{"s.dom BETWEEN 1 AND 2", 2},
		{"d.dom BETWEEN 1 AND 9", 0},
		{"d.dom BETWEEN 3 AND 1", 0},
		{"d.dom BETWEEN NULL AND 2", 0},
		{"d.dom >= 1 AND s.dom <= 2", 0},
		{"d.dom BETWEEN 1 AND 2 AND s.dom BETWEEN 1 AND 2", 0},
		{"f.dom BETWEEN 1 AND 2", 0},
	} {
		t.Run(tc.where, func(t *testing.T) {
			_, plan := deferredTestPlan(t, "WITH f(dom) AS (VALUES (1)),d(dom) AS (VALUES (1)),s(dom) AS (VALUES (1)) SELECT f.dom FROM f,d,s WHERE "+tc.where)
			if got := filteredTailClosedRangeOwner(plan.meta, conjuncts(plan.sel.Where, nil)); got != tc.owner {
				t.Fatalf("interval owner = %d, want %d", got, tc.owner)
			}
		})
	}
}

func TestFilteredTailGuardedRatio(t *testing.T) {
	for _, tc := range []struct {
		predicate string
		want      bool
	}{
		{"(CASE WHEN h.veh > 0 THEN (h.dep*1.000)/h.veh ELSE NULL END)>1.2", true},
		{"(CASE WHEN h.alt > 0 THEN (h.dep*1.000)/h.veh ELSE NULL END)>1.2", false},
		{"(CASE WHEN h.veh >= 0 THEN (h.dep*1.000)/h.veh ELSE NULL END)>1.2", false},
		{"(CASE WHEN h.veh > 0 THEN (h.dep*1.000)/(h.veh+h.alt) ELSE NULL END)>1.2", false},
		{"(CASE WHEN h.veh > 0 THEN (h.dep*1.000)/h.veh ELSE 1 END)>1.2", false},
	} {
		_, plan := deferredTestPlan(t, "WITH h(dep,veh,alt) AS (VALUES (2,1,1)) SELECT h.dep FROM h WHERE "+tc.predicate)
		if got := filteredTailGuardedRatio(plan.sel.Where, plan.meta.types()); got != tc.want {
			t.Fatalf("ratio proof for %s = %v, want %v", tc.predicate, got, tc.want)
		}
	}
}

func TestMergeFilteredTailCountMultiplicity(t *testing.T) {
	bound := &filteredTailCount{key: columnMeta{Name: "h", Type: typeInt64},
		groups: [2]columnMeta{{Name: "ticket", Type: typeInt64}, {Name: "customer", Type: typeInt64}}}
	count := &Func{Name: "COUNT", Star: true}
	i := func(n int64) Value { return intValue(typeInt64, n) }
	null := nullValue(typeInt64)
	row := func(ticket, customer, household Value, n int64) aggGroup {
		return aggGroup{rep: map[string]Value{"ticket": ticket, "customer": customer, "h": household},
			results: map[*Func]Value{count: i(n)}}
	}
	partial := []aggGroup{row(i(10), i(1), i(1), 2), row(i(10), i(1), i(2), 1),
		row(i(10), i(1), i(3), 7), row(i(10), i(1), null, 19), row(i(11), null, i(2), 3)}
	groups, ok, err := mergeFilteredTailCounts(t.Context(), bound, count, partial, map[int64]int64{1: 2, 2: 1, 3: 0})
	if err != nil || !ok || len(groups) != 2 || groups[0].results[count].I != 5 ||
		groups[1].results[count].I != 3 || !groups[1].rep["customer"].Null {
		t.Fatalf("incorrect exact weighted counts: %v %v %v", groups, ok, err)
	}
	for _, tc := range []struct {
		rows    []aggGroup
		weights map[int64]int64
	}{
		{[]aggGroup{row(i(10), i(1), i(1), math.MaxInt64)}, map[int64]int64{1: 2}},
		{[]aggGroup{row(i(10), i(1), i(1), math.MaxInt64), row(i(10), i(1), i(2), 1)}, map[int64]int64{1: 1, 2: 1}},
	} {
		if groups, ok, err := mergeFilteredTailCounts(t.Context(), bound, count, tc.rows, tc.weights); groups != nil || ok || err != nil {
			t.Fatalf("overflow must decline atomically: %v %v %v", groups, ok, err)
		}
	}
}

func TestFilteredTailHouseholdCountLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_FILTERED_TAIL_COUNT_EXTERNAL_TEST") != "1" {
		t.Skip("requires Redis Software with native V12 integer OR")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	t.Setenv("REDIS_ARROW_LOCAL_INTEGER_OR", "")
	t.Setenv("REDIS_ARROW_SEGMENT_PROJECTION", "public.it_ft_f:d,s,h,t,c;public.it_ft_d:k,dom,y;"+
		"public.it_ft_s:k,county;public.it_ft_h:k,dep,veh,pot:text")
	tables := []string{"it_ft_f", "it_ft_d", "it_ft_s", "it_ft_h", "it_ft_c"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec(`CREATE TABLE it_ft_f AS SELECT * FROM (VALUES
		(1,1,1,10,7),(1,1,1,10,7),(1,1,4,10,7),(1,1,2,10,7),(1,1,3,10,7),
		(1,1,NULL,10,7),(1,1,5,10,7),(1,2,1,10,7),(2,1,1,10,7),(1,1,1,11,NULL)) v(d,s,h,t,c)`)
	h.exec(`CREATE TABLE it_ft_d AS SELECT * FROM (VALUES (1,3,1999),(2,4,1999)) v(k,dom,y)`)
	h.exec(`CREATE TABLE it_ft_s AS SELECT * FROM (VALUES (1,'Williamson County'),(2,'Other')) v(k,county)`)
	h.exec(`CREATE TABLE it_ft_h AS SELECT * FROM (VALUES
		(1,2,1,'Unknown'),(1,3,2,'>10000'),(2,9,0,'Unknown'),(3,6,5,'Unknown'),
		(4,3,2,'Unknown'),(5,9,1,'No'),(NULL,9,1,'Unknown')) v(k,dep,veh,pot)`)
	h.exec(`CREATE TABLE it_ft_c AS SELECT * FROM (VALUES (7,'customer'),(8,'other')) v(k,name)`)
	const query = `SELECT c.name,dn.t,dn.c,dn.n FROM (
		SELECT f.t,f.c,COUNT(*) AS n FROM it_ft_f f,it_ft_d d,it_ft_s s,it_ft_h h
		WHERE f.d=d.k AND f.s=s.k AND f.h=h.k
		AND (d.dom BETWEEN 1 AND 3 OR d.dom BETWEEN 25 AND 28)
		AND d.y IN (1999,1999+1,1999+2) AND s.county='Williamson County'
		AND (h.pot='Unknown' OR h.pot='>10000') AND h.veh>0
		AND (CASE WHEN h.veh>0 THEN h.dep*1.000/h.veh ELSE NULL END)>1.2
		GROUP BY f.t,f.c) dn,it_ft_c c WHERE dn.c=c.k AND dn.n BETWEEN 4 AND 5 ORDER BY c.name,dn.t`
	for _, gate := range []string{"0", "1", ""} {
		t.Setenv(filteredTailCountOption, gate)
		h.expectRows(query, "customer|10|7|5")
		m := projectedJoinMetrics(t, h, query)
		if (m["filtered_tail_count_plans"] == 1) != (gate != "0") ||
			gate != "0" && (m["filtered_tail_count_groups"] != 2 || m["managed_local_integer_or_plans"] != 1) {
			t.Fatalf("gate %s: incorrect exact grouping receipt: %v", gate, m)
		}
	}
	t.Setenv(filteredTailCountOption, "")
	closed := strings.Replace(query, "(d.dom BETWEEN 1 AND 3 OR d.dom BETWEEN 25 AND 28)", "d.dom BETWEEN 1 AND 3", 1)
	closed = strings.Replace(closed, "s.county='Williamson County'", "s.county IN ('Williamson County','Missing')", 1)
	for _, gate := range []string{"0", "1", ""} {
		t.Setenv(filteredTailClosedRangeOption, gate)
		h.expectRows(closed, "customer|10|7|5")
		m := projectedJoinMetrics(t, h, closed)
		if (m["filtered_tail_count_plans"] == 1) != (gate != "0") {
			t.Fatalf("closed range gate %s: expected exact routing, got %v", gate, m)
		}
	}

}
