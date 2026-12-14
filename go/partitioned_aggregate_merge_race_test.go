// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"fmt"
	"reflect"
	"sort"
	"testing"
)

// The exact aggregate's merge shards filter their groups by HAVING on
// goroutines of their own (mergeAggregateShards). Every OR evaluation goes
// through evalInList, which records the chain in the statement cache's
// inLists on first use, and builds a long list's hash set and type checks
// lazily. An untyped literal operand of arithmetic records its type in
// literalTypes. When the shards shared one statement cache, every shard's
// first group wrote those maps at once: "concurrent map writes", or a data
// race under -race. Run it with -race. Each case is a HAVING that
// tupleHavingExpr admits, over 256 groups g, each with one row v = g in each
// of two partition workers' spills:
//
//	COUNT(*) IN (1, 3, 5) OR SUM(v) IN (0, 4, …, 124)
//	SUM(v) + '1' > 101
//
// The first has a short list, evaluated as written, and a long one, answered
// by its hash set.
func TestAggregateMergeShardsHavingCachePerShard(t *testing.T) {
	count := &Func{Name: "COUNT", Star: true}
	sum := &Func{Name: "SUM", Args: []Expr{&ColumnRef{Name: "v"}}}
	ints := func(values ...int64) []Value {
		var out []Value
		for _, v := range values {
			out = append(out, intValue(typeInt64, v))
		}
		return out
	}
	var sums []int64
	for v := int64(0); v < 2*inListMin; v++ {
		sums = append(sums, 4*v)
	}
	var evens, above []int64
	for v := int64(0); v < 4*inListMin; v += 2 {
		evens = append(evens, v) // SUM(v) = 2g is in the long list
	}
	for v := int64(51); v < 256; v++ {
		above = append(above, v) // 2g + 1 > 101
	}
	for _, c := range []struct {
		name   string
		having Expr
		want   []int64
		set    bool
	}{
		{"IN lists", &Binary{Op: "OR", L: inListChain(count, ints(1, 3, 5)...), R: inListChain(sum, ints(sums...)...)}, evens, true},
		{"untyped literal", &Binary{Op: ">", L: &Binary{Op: "+", L: sum, R: &Literal{V: stringValue("1"), Unknown: true}}, R: &Literal{V: intValue(typeInt64, 101)}}, above, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			testMergeShardsHaving(t, count, c.having, c.want, c.set)
		})
	}
}

func testMergeShardsHaving(t *testing.T, count *Func, having Expr, want []int64, set bool) {
	const workers, groups = 2, 256
	ctx := context.Background()
	meta := &tableMeta{Schema: "public", Name: "it_merge_having", Columns: []columnMeta{
		{Name: "g", Type: typeInt64, Indexed: true},
		{Name: "v", Type: typeInt64, Indexed: true},
	}}
	g := &ColumnRef{Name: "g"}
	plan := &selectPlan{
		sel:    &SelectStmt{GroupBy: []Expr{g}},
		meta:   meta,
		items:  []planItem{{expr: g, name: "g", typ: typeInt64}, {expr: count, name: "count", typ: typeInt64}},
		having: having,
	}
	aggs := plan.aggregateCalls()
	p, ok := tupleAggregateShape(plan, aggs)
	if !ok {
		t.Fatal("fixture is not a partitioned aggregate")
	}
	dir := t.TempDir()
	spills := make([][]tupleSpill, workers)
	tuples := (&executor{cache: newExecCache()}).newEnv(ctx, meta.types(), nil)
	for w := range spills {
		spills[w] = make([]tupleSpill, aggregateMergeShards)
		for shard := range spills[w] {
			spills[w][shard] = tupleSpill{dir: dir, prefix: fmt.Sprintf("%d-%d", w, shard), combine: p.combine}
		}
		for v := int64(0); v < groups; v++ {
			row := map[string]Value{"g": intValue(typeInt64, v), "v": intValue(typeInt64, v)}
			vals := make([]Value, len(p.cols))
			for i, c := range p.cols {
				vals[i] = row[c.Name]
			}
			tuple, err := p.tuple(tuples, vals, 1)
			if err != nil {
				t.Fatal(err)
			}
			if err := spills[w][aggregateSpillShard(tuple.groupKey)].add(ctx, tuple); err != nil {
				t.Fatal(err)
			}
		}
		for shard := range spills[w] {
			if err := spills[w][shard].flush(ctx); err != nil {
				t.Fatal(err)
			}
		}
	}
	busy := 0
	for shard := range aggregateMergeShards {
		if len(spills[0][shard].runs) > 0 {
			busy++
		}
	}
	if busy < 2 {
		t.Fatalf("only %d merge shards have runs", busy)
	}
	e := &executor{cache: newExecCache()}
	sets := subqueryStats.inLists.Load()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	shardGroups, shardErrs := e.mergeAggregateShards(ctx, cancel, plan, p, aggs, nil, dir, spills)
	var got []int64
	for shard := range aggregateMergeShards {
		if shardErrs[shard] != nil {
			t.Fatalf("shard %d: %v", shard, shardErrs[shard])
		}
		for _, group := range shardGroups[shard] {
			if c := group.results[count]; c.Null || c.I != workers {
				t.Errorf("group %v: COUNT(*) = %v, want %d", group.rep["g"], c, workers)
			}
			got = append(got, group.rep["g"].I)
		}
	}
	sort.Slice(got, func(i, j int) bool { return got[i] < got[j] })
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("groups %v, want %v", got, want)
	}
	if set && subqueryStats.inLists.Load() == sets {
		t.Error("the long IN list was not answered by its hash set")
	}
	// The shards' IN lists and literal types are their own: the statement's
	// cache is left as the merge found it.
	if len(e.cache.inLists) != 0 || len(e.cache.literalTypes) != 0 {
		t.Errorf("merge shards wrote the statement cache: %d IN lists, %d literal types", len(e.cache.inLists), len(e.cache.literalTypes))
	}
}
