// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"testing"
)

func TestSegmentStarLookupMembership(t *testing.T) {
	ctx := context.Background()
	typ := ColType{Kind: KindInt32}
	types := map[string]ColType{"f.item": typ, "i.id": typ}
	plan := &selectPlan{items: []planItem{{typ: typ}}}
	fact := &Subquery{Kind: SubqueryIn, X: &ColumnRef{Name: "f.item"}, plan: plan}
	dimension := &Subquery{Kind: SubqueryIn, X: &ColumnRef{Name: "i.id"}, plan: plan}
	unrelated := &Subquery{Kind: SubqueryIn, X: &ColumnRef{Name: "f.other"}, plan: plan}
	for _, sq := range []*Subquery{fact, dimension} {
		if !segmentStarMembership(sq, types) {
			t.Fatal("expected a positive integer membership predicate")
		}
	}
	if segmentStarMembership(unrelated, types) {
		t.Fatal("accepted an untyped join key")
	}

	e := &executor{}
	e.ensureCache()
	e.cache.sub[fact] = [][]Value{{intValue(typ, 1)}, {intValue(typ, 2)}, {intValue(typ, 2)}, {nullValue(typ)}}
	e.cache.sub[dimension] = [][]Value{{intValue(typ, 2)}, {intValue(typ, 3)}}
	keys := map[int64][]*string{1: nil, 2: nil, 3: nil, 4: nil}
	used := make([]bool, 3)
	err := e.filterSegmentStarLookup(ctx, []*Subquery{fact, dimension, unrelated}, used, e.newEnv(ctx, types, nil), "f.item", "i.id", keys)
	if err != nil {
		t.Fatal(err)
	}
	_, kept := keys[2]
	if !used[0] || !used[1] || used[2] || len(keys) != 1 || !kept {
		t.Fatalf("unexpected lookup keys %v or applied predicates %v", keys, used)
	}
}
