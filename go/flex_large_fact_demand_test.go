// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"strings"
	"testing"
)

// With Flex, a large fact accepts a key demand above flexDemandTerms while
// its expected candidates, a fact row per term for each dimension row the
// fact has, fit the shared candidate budget: TPC-DS Q18 reads 7,062 of
// customer_demographics' 1.92M rows by the keys of 7,062 of 100,000
// customers, instead of all of them.
func TestFlexLargeFactDemandLimit(t *testing.T) {
	for _, c := range []struct {
		fact, dim int64
		want      int
	}{
		{1920800, 100000, flexDemandTermsMax},                 // Q18: 20 rows a customer at most
		{1441548, 18000, int(flexSharedCandidates.rows / 81)}, // catalog_sales by item: 81 a term
		{2880404, 2880404, flexDemandTermsMax},
		{200000, 100, flexDemandTerms},   // 2,000 rows a term: the budget allows 262
		{100000, 10000, flexDemandTerms}, // a small fact keeps flexDemandTerms
		{0, 100, flexDemandTerms},
		{100, 0, flexDemandTerms},
	} {
		if got := flexFactDemandLimit(c.fact, c.dim); got != c.want {
			t.Errorf("flexFactDemandLimit(%d, %d) = %d, want %d", c.fact, c.dim, got, c.want)
		}
	}
}

func TestFlexLargeFactDemandUnion(t *testing.T) {
	ctx := context.Background()
	fact := &tableMeta{Columns: []columnMeta{{Name: "f.a", Field: "a", Type: typeInt64, Indexed: true}}}
	const n = 7062
	rows := make([]map[string]Value, n)
	for i := range rows {
		// Odd keys: each stays its own term (integerRunUnionQuery).
		rows[i] = map[string]Value{"d.a": intValue(typeInt64, int64(2*i+1))}
	}
	dim := func(limit int, unfiltered bool) []starDimension {
		return []starDimension{{factCols: []string{"f.a"}, dimCols: []string{"d.a"}, unfiltered: unfiltered,
			demandLimit: limit, rows: starDimRowsFromBuckets(map[string][]map[string]Value{"all": rows})}}
	}
	flex := &executor{store: &store{flex: true}}
	correlated := &executor{store: &store{flex: true}, outer: &evalEnv{}}
	ram := &executor{store: &store{}}
	if !flex.largeFactDemand() || correlated.largeFactDemand() || ram.largeFactDemand() {
		t.Fatal("largeFactDemand: want Flex only, outside correlated subqueries")
	}
	large := flexFactDemandLimit(1920800, 100000)
	if demand, err := starFactDimensionDemand(ctx, fact, dim(0, false), flex.demandTermLimit()); err != nil || demand != nil {
		t.Fatalf("demand over flexDemandTerms without a large fact: %v %v", demand, err)
	}
	if demand, err := starFactDimensionDemand(ctx, fact, dim(large, true), flex.demandTermLimit()); err != nil || demand != nil {
		t.Fatalf("an unfiltered dimension's demand exceeded maxUnionTerms: %v %v", demand, err)
	}
	demand, err := starFactDimensionDemand(ctx, fact, dim(large, false), flex.demandTermLimit())
	if err != nil || demand == nil {
		t.Fatalf("large fact demand not built: %v", err)
	}
	q, pushed, err := flex.unionTerm(ctx, demand, fact, flex.newEnv(ctx, fact.types(), nil))
	if err != nil || !pushed || strings.Count(q, "@a:[") != n {
		t.Fatalf("large fact demand not pushed: %v %v (%d terms)", pushed, err, strings.Count(q, "@a:["))
	}
	if _, pushed, _ := correlated.unionTerm(ctx, demand, fact, correlated.newEnv(ctx, fact.types(), nil)); pushed {
		t.Fatal("a correlated subquery's executor pushed a demand over maxUnionTerms")
	}
	if _, pushed, _ := ram.unionTerm(ctx, demand, fact, ram.newEnv(ctx, fact.types(), nil)); pushed {
		t.Fatal("RAM pushed a demand over maxUnionTerms")
	}
}
