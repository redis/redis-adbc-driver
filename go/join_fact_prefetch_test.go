// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"errors"
	"testing"
	"time"
)

// prefetchShape is TPC-H Q9's snowflake: the filtered part dimension, then the
// unfiltered supplier (⋈ nation), partsupp and orders dimensions, with the
// stored row counts of each dimension's root table.
func prefetchShape(rows []int64, unfiltered []bool) (*starShape, *joinPlan) {
	jp := &joinPlan{}
	shape := &starShape{snowflake: true}
	for i, n := range rows {
		n := n
		jp.items = append(jp.items, &joinItem{base: &tableMeta{SnapshotRows: &n}})
		shape.dims = append(shape.dims, starDimension{item: i, unfiltered: unfiltered[i]})
	}
	return shape, jp
}

func TestFactPrefetchReady(t *testing.T) {
	q9Rows := []int64{200_000, 10_000, 800_000, 1_500_000}
	q9Unfiltered := []bool{false, true, true, true}
	order := []int{0, 1, 2, 3}
	shape, jp := prefetchShape(q9Rows, q9Unfiltered)
	for next, want := range []bool{false, true, true, true, false} {
		if got := factPrefetchReady(shape, jp, order, next); got != want {
			t.Errorf("Q9 after %d dimensions: ready %v, want %v", next, got, want)
		}
	}

	// A filtered dimension still to come can narrow the demand.
	shape, jp = prefetchShape(q9Rows, []bool{false, true, false, true})
	if factPrefetchReady(shape, jp, order, 1) || factPrefetchReady(shape, jp, order, 2) {
		t.Error("ready before a filtered dimension")
	}
	if !factPrefetchReady(shape, jp, order, 3) {
		t.Error("not ready after the last filtered dimension")
	}

	// An unfiltered dimension of at most maxUnionTerms rows may add a demand.
	shape, jp = prefetchShape([]int64{200_000, maxUnionTerms, 800_000, 1_500_000}, q9Unfiltered)
	if factPrefetchReady(shape, jp, order, 1) {
		t.Error("ready before a small unfiltered dimension")
	}
	if !factPrefetchReady(shape, jp, order, 2) {
		t.Error("not ready after the small unfiltered dimension")
	}

	// An outer dimension never adds a demand, filtered or not.
	shape, jp = prefetchShape([]int64{200_000, 5, 800_000, 1_500_000}, []bool{false, false, true, true})
	shape.dims[1].outer = true
	if !factPrefetchReady(shape, jp, order, 1) {
		t.Error("an outer dimension delayed the prefetch")
	}

	// A dimension without a stored row count is not proven large.
	shape, jp = prefetchShape(q9Rows, q9Unfiltered)
	jp.items[3].base = &tableMeta{}
	if factPrefetchReady(shape, jp, order, 1) {
		t.Error("ready before a dimension without a row count")
	}

	// Cross keys can still drop prepared rows, which changes their demand.
	shape, jp = prefetchShape(q9Rows, q9Unfiltered)
	shape.crossKeys = []snowflakeCrossKey{{a: 0, b: 1}}
	if factPrefetchReady(shape, jp, order, 1) {
		t.Error("ready with cross keys")
	}
}

func TestFactPrefetchResultMatchesItsQuery(t *testing.T) {
	var none *factPrefetch
	if _, ok := none.result("q"); ok {
		t.Fatal("a nil prefetch returned a result")
	}
	none.wait()

	failed := errors.New("prefetched read failed")
	p := &factPrefetch{query: "@k:[1 1]", done: make(chan struct{})}
	// Another query neither waits for nor uses the read.
	if _, ok := p.result("@k:[2 2]"); ok {
		t.Fatal("a prefetch for another query was used")
	}
	go func() {
		time.Sleep(10 * time.Millisecond)
		p.plan = flexReaderResult{over: true, err: failed}
		close(p.done)
	}()
	got, ok := p.result("@k:[1 1]")
	if !ok || !got.over || got.err != failed {
		t.Fatalf("prefetched result %+v, %v; want the read's own result and error", got, ok)
	}
	p.wait()

	// A panic in the read is raised again by the waiting goroutine.
	q := &factPrefetch{query: "x", done: make(chan struct{}), panicked: true, panicValue: "boom"}
	close(q.done)
	defer func() {
		if r := recover(); r != "boom" {
			t.Fatalf("recovered %v, want the read's panic", r)
		}
	}()
	q.wait()
	t.Fatal("wait did not raise the read's panic")
}
