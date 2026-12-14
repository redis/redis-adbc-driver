// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"slices"
)

// A streamed snowflake fact's complete Flex candidate read (flexReaderPlan)
// is Search work, while preparing a large dimension reads its rows from
// exact directories. TPC-H SF1 Q9 prepared every orders and partsupp row
// (2.3M) and only then read lineitem's candidates through the 10,664-term
// green-part key union, in parallel Search batches (#782). Only the part
// dimension constrains that demand: partsupp's, orders' and supplier's keys
// are far more than a demand accepts.
//
// factPrefetch starts the fact's read once no dimension still to be prepared
// can be expected to change its demand (factPrefetchReady), so it runs while
// they are read. It is the same read, under the same statement pin and
// context. scanParallelStarFacts uses it only for an identical final Search
// query, whose demand then comes from every prepared dimension, as before;
// for any other query the result is unused and the fact reads as before. A
// demand is only a necessary condition, and every fact row still probes every
// dimension, so a mismatch costs Search work, never rows. The read is never
// cancelled, which would interrupt the execution's other commands (#654):
// every exit from the streamed join waits for it.
type factPrefetch struct {
	query string
	// after is the number of dimensions prepared before the read started.
	after int
	done  chan struct{}
	plan  flexReaderResult
	// panicValue is the read's panic, raised again by the goroutine that
	// waits for it, as the parallel readers' worker panics are.
	panicked   bool
	panicValue any
}

// flexReaderResult is flexReaderPlan's result.
type flexReaderResult struct {
	cands  *snapshotCandidateScan
	bounds [][2]string
	over   bool
	err    error
}

// wait returns once the read has finished. A nil prefetch is finished.
func (p *factPrefetch) wait() {
	if p != nil {
		<-p.done
		if p.panicked {
			panic(p.panicValue)
		}
	}
}

// result waits for and returns the read when it was made for query.
func (p *factPrefetch) result(query string) (flexReaderResult, bool) {
	if p == nil || p.query != query {
		return flexReaderResult{}, false
	}
	p.wait()
	return p.plan, true
}

// factPrefetchReady reports whether the fact's key demand is expected to be
// final once the dimensions before position next of order are prepared: no
// dimension of order[next:] can be expected to add a demand. An outer one
// adds none (starFactDimensionDemand). A proven unfiltered one keeps at most
// maxUnionTerms keys, so one with more stored rows is expected to have more
// keys than that and add none; if it does add one, the final query differs
// and the prefetch goes unused. A filtered dimension, or a cross key, which
// can still reduce prepared rows (reduceSnowflakeCrossKeys), means not ready.
func factPrefetchReady(shape *starShape, jp *joinPlan, order []int, next int) bool {
	if len(shape.crossKeys) > 0 || next < 1 || next >= len(order) {
		return false
	}
	for _, d := range order[next:] {
		dim := &shape.dims[d]
		if dim.outer {
			continue
		}
		n, ok := starRows(jp.items[dim.item].base)
		if !dim.unfiltered || !ok || n <= maxUnionTerms {
			return false
		}
	}
	return true
}

// startFactPrefetch starts the fact's complete Flex candidate read for the
// demand of the dimensions prepared so far, when scanParallelStarFacts would
// read the fact through that query: a parallel managed fact under a Flex
// store, whose filters with the demand form a parallel predicate with a
// Search query. Otherwise, or on any planning error, it starts nothing, and
// the fact is planned as before.
func (e *executor) startFactPrefetch(ctx context.Context, shape *starShape, jp *joinPlan, params []Value) *factPrefetch {
	it := jp.items[shape.fact]
	if !shape.snowflake || !e.largeFactDemand() || !e.parallelTableEligible(ctx, it.base) {
		return nil
	}
	view := it.view()
	demand, err := starFactDimensionDemand(ctx, view, shape.dims, e.demandTermLimit())
	if err != nil {
		return nil
	}
	filters := slices.Clone(shape.filters[shape.fact])
	if demand != nil {
		filters = append(filters, demand)
	}
	predicate := andAll(filters)
	if predicate == nil || !snowflakeParallelPredicate(predicate) {
		return nil
	}
	wp, err := e.planWhere(ctx, predicate, view, params)
	if err != nil || wp.none || wp.keys != nil || wp.query == "" || wp.query == "*" {
		return nil
	}
	p := &factPrefetch{query: wp.query, done: make(chan struct{})}
	s, diag := e.store, e.diagnostics
	go func() {
		defer close(p.done)
		defer func() {
			if r := recover(); r != nil {
				p.panicked, p.panicValue = true, r
			}
		}()
		// largeFactDemand: never a correlated run, so windows apply.
		p.plan.cands, p.plan.bounds, p.plan.over, p.plan.err = flexReaderPlanOn(ctx, s, diag, view, wp.query, true)
	}()
	return p
}
