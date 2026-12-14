// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"testing"
)

func TestOuterLeafDemandKeepsExactCompositeProbe(t *testing.T) {
	fact := &tableMeta{Columns: []columnMeta{{Name: "f.a", Type: typeInt64}, {Name: "f.b", Type: typeInt64}}}
	leaf := &tableMeta{Columns: []columnMeta{{Name: "r.a", Type: typeInt64, Indexed: true}, {Name: "r.b", Type: typeInt64, Indexed: true}}}
	dim := &starDimension{factCols: []string{"f.a", "f.b"}, dimCols: []string{"r.a", "r.b"}}
	f := func(a, b int64) map[string]Value {
		return map[string]Value{"f.a": intValue(typeInt64, a), "f.b": intValue(typeInt64, b)}
	}
	null := map[string]Value{"f.a": intValue(typeInt64, 3), "f.b": {T: typeInt64, Null: true}}
	facts := []map[string]Value{f(1, 10), f(2, 20), f(1, 10), null}
	demand := andAll(outerLeafDemandTerms(fact, leaf, dim, facts))
	if demand == nil {
		t.Fatal("no candidate predicate")
	}
	e := &executor{}
	env := e.newEnv(context.Background(), leaf.types(), nil)
	hits := newStarDimRows()
	for _, tt := range []struct {
		a, b int64
		want bool
	}{
		{1, 10, true}, {1, 10, true}, {1, 20, true},
		{3, 20, false}, {9, 10, false}, {2, 90, false},
	} {
		row := map[string]Value{"r.a": intValue(typeInt64, tt.a), "r.b": intValue(typeInt64, tt.b)}
		env.row = row
		v, err := env.eval(demand)
		yes, ok := truthy(v)
		if err != nil || (yes && ok) != tt.want {
			t.Fatalf("key (%d,%d) admitted %v, err %v, want %v", tt.a, tt.b, yes && ok, err, tt.want)
		}
		if yes && ok {
			hits.add(row, dim.dimCols, nil)
		}
	}
	want := []int{2, 0, 2, 0}
	for i, row := range facts {
		count := 0
		for r := hits.lookup(row, dim.factCols); r >= 0; r = hits.next[r] {
			count++
		}
		if count != want[i] {
			t.Fatalf("probe %d matched %d, want %d", i, count, want[i])
		}
	}
	if terms := outerLeafDemandTerms(fact, leaf, dim, []map[string]Value{null}); terms != nil {
		t.Fatal("all NULL facts should decline")
	}
	if terms := outerLeafDemandTerms(fact, leaf, dim, []map[string]Value{f(exactDoubleLimit, 10)}); terms != nil {
		t.Fatal("unsafe numeric Search key admitted")
	}
}
