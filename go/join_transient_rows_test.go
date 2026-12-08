// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// transientDims are two dimensions whose rows differ in their columns: the
// second row of key 1 lacks a.x, and b's second row lacks b.z. With
// overlap, b's rows also carry the fact's __rowid, which then wins.
func transientDims(overlap bool) []starDimension {
	a := starDimRowsFromBuckets(map[string][]map[string]Value{
		"1:1": {{"a.id": intValue(typeInt64, 1), "a.x": stringValue("p")}, {"a.id": intValue(typeInt64, 1)}},
		"1:2": {{"a.id": intValue(typeInt64, 2), "a.x": stringValue("q\x00r"), "a.d": decimalValue(big.NewInt(-1234), 12, 2)}},
	})
	brow := func(id int64, z bool) map[string]Value {
		r := map[string]Value{"b.id": intValue(typeInt64, id)}
		if z {
			r["b.z"] = nullValue(typeString)
		}
		if overlap {
			r[rowIDField] = intValue(typeInt64, 100+id)
		}
		return r
	}
	b := starDimRowsFromBuckets(map[string][]map[string]Value{"1:1": {brow(1, true)}, "1:2": {brow(2, false)}})
	return []starDimension{{factCols: []string{"f.id"}, rows: a}, {factCols: []string{"f.v"}, rows: b, outer: true}}
}

// transientFacts vary in their entries: one without __rowid, one with an
// extra column, and f.m, a decimal in one fact and a string in another (a
// batch column that holds plain Values then).
func transientFacts() []map[string]Value {
	return []map[string]Value{
		{"f.id": intValue(typeInt64, 1), "f.v": intValue(typeInt64, 1), rowIDField: intValue(typeInt64, 1)},
		{"f.id": intValue(typeInt64, 2), "f.v": intValue(typeInt64, 9), "f.m": decimalValue(big.NewInt(-5), 10, 1)},
		{"f.id": intValue(typeInt64, 1), "f.v": intValue(typeInt64, 2), rowIDField: intValue(typeInt64, 3), "f.extra": stringValue("e")},
		{"f.id": intValue(typeInt64, 2), "f.v": nullValue(typeInt64), rowIDField: intValue(typeInt64, 4), "f.m": stringValue("m")},
	}
}

// mergedRow is the materialized join's row: the fact, then each selected
// dimension row in order (mergeDimRow), the last writer winning.
func mergedRow(fact map[string]Value, dims []starDimension, sel []int32) map[string]Value {
	m := maps.Clone(fact)
	for d, r := range sel {
		if r >= 0 {
			m = mergeDimRow(m, dims[d].rows, int(r))
		}
	}
	return m
}

// transientCases are every fact with every selection of the dimensions'
// rows, including an outer miss of the second.
func transientCases(dims []starDimension) (facts []map[string]Value, sels [][]int32) {
	for _, f := range transientFacts() {
		for a := range dims[0].rows.n {
			for _, b := range []int32{0, outerMiss, 1} {
				facts = append(facts, f)
				sels = append(sels, []int32{int32(a), b})
			}
		}
	}
	return facts, sels
}

// One scratch map, rewritten row after row, holds exactly each row's
// entries: a previous row's column that the next lacks is gone, whether it
// came from the fact (__rowid, f.extra), a dimension row without the column,
// or an outer miss. With overlapping names the dimension wins, as in
// mergeRows. Batches carry the same rows to the consumer.
func TestStarScratchMatchesMergedRows(t *testing.T) {
	for _, overlap := range []bool{false, true} {
		t.Run(fmt.Sprint("overlap=", overlap), func(t *testing.T) {
			dims := transientDims(overlap)
			facts, sels := transientCases(dims)
			var want []map[string]Value
			var scratch starScratch
			for i := range facts {
				want = append(want, mergedRow(facts[i], dims, sels[i]))
				if got := scratch.fillMap(facts[i], dims, sels[i]); !reflect.DeepEqual(got, want[i]) {
					t.Fatalf("row %d: got %v, want %v", i, got, want[i])
				}
			}
			if scratch.overlap != overlap {
				t.Fatalf("overlap detected %v", scratch.overlap)
			}
			// Batches: each fact's values once, small batches to cross their
			// boundaries mid-fact, and a fact with a new entry mid-batch.
			// The second pass refills the first pass's batches in another
			// order, so recycled columns meet facts that lack them.
			var batches []*starBatch
			w := &starBatcher{free: make(chan *starBatch, 64), send: func(b *starBatch) error { batches = append(batches, b); return nil }}
			for pass, every := range []int{5, 3} {
				for _, b := range batches {
					w.free <- b
				}
				batches = nil
				for i := range facts {
					if i == 0 || !reflect.DeepEqual(facts[i], facts[i-1]) {
						w.newFact()
					}
					if err := w.add(facts[i], sels[i]); err != nil {
						t.Fatal(err)
					}
					if i%every == every-1 {
						if err := w.flush(); err != nil {
							t.Fatal(err)
						}
					}
				}
				if err := w.flush(); err != nil {
					t.Fatal(err)
				}
				if pass == 1 && len(w.free) != 0 {
					t.Fatalf("%d recycled batches left unused", len(w.free))
				}
				var got []map[string]Value
				var consumer starScratch
				for _, b := range batches {
					if b.facts.n > b.rows() {
						t.Fatalf("batch holds %d facts for %d rows", b.facts.n, b.rows())
					}
					if err := consumeBatch(b, dims, &consumer, func(row map[string]Value) error {
						got = append(got, maps.Clone(row))
						return nil
					}); err != nil {
						t.Fatal(err)
					}
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("pass %d: batched rows differ:\ngot  %v\nwant %v", pass, got, want)
				}
			}
		})
	}
}

// A dimension store that changes (a spilled join's next partition) or a
// consumer error is handled: the new store's rows are exact, and
// consumeBatch stops at the sink's first error.
func TestStarScratchStoreChangeAndSinkError(t *testing.T) {
	dims := transientDims(false)
	fact := transientFacts()[0]
	var scratch starScratch
	scratch.fillMap(fact, dims, []int32{0, 0})
	dims[0].rows = starDimRowsFromBuckets(map[string][]map[string]Value{"1:1": {{"a.id": intValue(typeInt64, 1), "a.w": boolValue(true)}}})
	if got, want := scratch.fillMap(fact, dims, []int32{0, outerMiss}), mergedRow(fact, dims, []int32{0, outerMiss}); !reflect.DeepEqual(got, want) {
		t.Fatalf("after store change: got %v, want %v", got, want)
	}
	stop := errors.New("consumer")
	b := &starBatch{}
	w := &starBatcher{free: make(chan *starBatch, 1), send: func(sent *starBatch) error { b = sent; return nil }}
	for range 3 {
		if err := w.add(fact, []int32{0, outerMiss}); err != nil {
			t.Fatal(err)
		}
	}
	_ = w.flush()
	calls := 0
	if err := consumeBatch(b, dims, &scratch, func(map[string]Value) error { calls++; return stop }); err != stop || calls != 1 {
		t.Fatalf("consumeBatch: %v after %d calls", err, calls)
	}
}

// A transient row costs no allocation once the scratch map holds the
// layout's entries, nor does a batch's consumption.
func TestStarScratchAllocations(t *testing.T) {
	dims := transientDims(false)
	fact := transientFacts()[0]
	sel := []int32{0, 0}
	var scratch starScratch
	scratch.fillMap(fact, dims, sel)
	if n := testing.AllocsPerRun(100, func() { scratch.fillMap(fact, dims, sel) }); n != 0 {
		t.Fatalf("fillMap allocated %.1f times per row", n)
	}
	var b *starBatch
	w := &starBatcher{free: make(chan *starBatch, 1), send: func(sent *starBatch) error { b = sent; return nil }}
	for range starOutputPage {
		_ = w.add(fact, sel)
	}
	sink := func(map[string]Value) error { return nil }
	_ = consumeBatch(b, dims, &scratch, sink)
	if n := testing.AllocsPerRun(20, func() { _ = consumeBatch(b, dims, &scratch, sink) }); n != 0 {
		t.Fatalf("consumeBatch allocated %.1f times per batch", n)
	}
	// A recycled batch is refilled without allocating, a fact per row.
	if n := testing.AllocsPerRun(5, func() {
		w.cur = nil
		w.free <- b
		for range starOutputPage - 1 {
			w.newFact()
			_ = w.add(fact, sel)
		}
	}); n != 0 {
		t.Fatalf("refilling a recycled batch allocated %.1f times", n)
	}
}

// The parallel workers' transient batches give the sink the rows, in order,
// that the map pages give visit: over fanout, outer misses, a residual and
// batches crossing starOutputPage, while each worker's fact maps are rewritten
// after every page, as a row pool does.
func TestTransientParallelChunksMatchMapPages(t *testing.T) {
	const workers, chunks, perChunk = 3, 9, 300
	types := map[string]ColType{"f.id": typeInt64, "f.v": typeInt64, "f.__key": typeString, "d.id": typeInt64, "d.v": typeString}
	for _, residual := range []Expr{nil, &Binary{Op: "<>", L: &ColumnRef{Name: "f.v"}, R: &Literal{V: intValue(typeInt64, 7)}}} {
		t.Run(fmt.Sprint("residual=", residual != nil), func(t *testing.T) {
			ctx := context.Background()
			shape := func() *starShape {
				s := parallelStarShape()
				outer := starDimension{factCols: []string{"f.v"}, outer: true, rows: starDimRowsFromBuckets(map[string][]map[string]Value{
					"1:2": {{"o.id": intValue(typeInt64, 2), "o.s": stringValue("two")}},
				})}
				s.dims = append(s.dims, outer)
				if residual != nil {
					s.snowflake, s.residual = true, residual
					s.newEnv = (&executor{cache: newExecCache()}).residualEnvs(ctx, types, nil)
				}
				return s
			}
			fact := func(chunk, i int) map[string]Value {
				f := parallelFact(int64(chunk*perChunk + i))
				if i%7 == 3 {
					f["f.id"] = intValue(typeInt64, 9) // no match: dropped
				}
				if i%5 == 0 {
					f["f.v"] = intValue(typeInt64, 2) // matches the outer dimension
				}
				return f
			}
			var want []map[string]Value
			src, consumer := parallelStarJoinChunksMode(ctx, shape(), workers, chunks, false, func(ctx context.Context, chunk int, consume func([]map[string]Value) error) error {
				page := make([]map[string]Value, perChunk)
				for i := range page {
					page[i] = fact(chunk, i)
				}
				return consume(page)
			}, func(rows []map[string]Value) error {
				want = append(want, rows...)
				return nil
			})
			if src != nil || consumer != nil || len(want) == 0 {
				t.Fatalf("map pages: %v %v, %d rows", src, consumer, len(want))
			}
			var got []map[string]Value
			s := shape()
			s.sink = func(row map[string]Value) error {
				got = append(got, maps.Clone(row))
				return nil
			}
			pooled := make([][]map[string]Value, workers)
			src, consumer = parallelStarJoinChunksMode(ctx, s, workers, chunks, false, func(ctx context.Context, chunk int, consume func([]map[string]Value) error) error {
				w := chunk % workers
				for start := 0; start < perChunk; start += 64 {
					page := pooled[w]
					if page == nil {
						page = make([]map[string]Value, 64)
						for i := range page {
							page[i] = map[string]Value{}
						}
						pooled[w] = page
					}
					n := min(64, perChunk-start)
					for i := range n {
						clear(page[i])
						maps.Copy(page[i], fact(chunk, start+i))
					}
					if err := consume(page[:n]); err != nil {
						return err
					}
					for i := range n {
						page[i]["f.v"] = intValue(typeInt64, -1) // the next page's decode
					}
				}
				return nil
			}, nil)
			if src != nil || consumer != nil {
				t.Fatalf("transient: %v %v", src, consumer)
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("transient rows differ: %d rows, want %d", len(got), len(want))
			}
		})
	}
}

// The plain select lists of joins the snowflake fixture streams return the
// same rows, in the same order, through selectStreamedJoin as through the
// materialized join, including outer dimensions, a WHERE residual and a
// select-list expression.
func TestSelectStreamedJoinMatchesMaterialized(t *testing.T) {
	queries := map[string]string{
		"q9 inner": `SELECT n_name AS nation, l_price - ps_cost * l_qty AS amount FROM part, supplier, lineitem, partsupp, orders, nation
			WHERE s_suppkey = l_suppkey AND ps_suppkey = l_suppkey AND ps_partkey = l_partkey AND p_partkey = l_partkey
			AND o_orderkey = l_orderkey AND s_nationkey = n_nationkey AND p_name LIKE '%green%'`,
		"q7 inner": `SELECT n1.n_name AS supp, n2.n_name AS cust, l_price AS v
			FROM supplier, lineitem, orders, customer, nation n1, nation n2
			WHERE s_suppkey = l_suppkey AND o_orderkey = l_orderkey AND c_custkey = o_custkey
			AND s_nationkey = n1.n_nationkey AND c_nationkey = n2.n_nationkey
			AND ((n1.n_name = 'N1' AND n2.n_name = 'N2') OR (n1.n_name = 'N2' AND n2.n_name = 'N1'))`,
		"rows":     snowflakeQueries["rows"],
		"computed": `SELECT l_orderkey * 2, o_orderdate, c_custkey + l_qty FROM lineitem, orders, customer WHERE l_orderkey = o_orderkey AND o_custkey = c_custkey`,
	}
	for name, q := range outerStreamQueries {
		if !strings.Contains(q, "GROUP BY") {
			queries["outer "+name] = q
		}
	}
	withSnowflake(t, 1)
	for name, q := range queries {
		t.Run(name, func(t *testing.T) {
			testNoStreamedJoinSelect = true
			want := snowflakeSelect(t, q, false)
			testNoStreamedJoinSelect = false
			got := snowflakeSelect(t, q, true)
			if len(want) == 0 {
				t.Fatal("fixture query returned no rows")
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("got %v\nwant %v", got, want)
			}
		})
	}
	testNoStreamedJoinSelect = false
}

// snowflakeSelect runs q over the fixture, requiring selectStreamedJoin to
// handle it when streamed is set and not otherwise.
func snowflakeSelect(t *testing.T, q string, streamed bool) []string {
	t.Helper()
	e, p := deferredTestPlan(t, snowflakeFixture()+q)
	sc, err := e.prepareScan(context.Background(), p, nil)
	if err != nil {
		t.Fatal(err)
	}
	if applies := streamedJoinSelect(e, p, sc.req); applies != streamed {
		t.Fatalf("selectStreamedJoin applies: %v, want %v", applies, streamed)
	}
	rows, err := e.selectScanned(context.Background(), p, sc, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rows {
		var fields []string
		for _, v := range r {
			fields = append(fields, partitionValueString(v)+"/"+v.T.Kind.String())
		}
		out = append(out, strings.Join(fields, "|"))
	}
	return out
}

// Errors keep the materialized join's precedence: the WHERE residual's
// first error in row order before any select-list error, then the select
// list's first.
func TestSelectStreamedJoinErrorPrecedence(t *testing.T) {
	join := ` FROM lineitem, orders, customer WHERE l_orderkey = o_orderkey AND o_custkey = c_custkey`
	queries := map[string]string{
		// The select list fails on the first joined row (l_qty = 2), the
		// WHERE with another error on a later row (l_qty = 4). The join
		// checks the WHERE before it emits a row, so its error must win, as
		// when the join is held first.
		"residual after item": `SELECT 10 / (l_qty - 2)` + join + ` AND CAST(CASE WHEN l_qty - c_custkey * 0 = 4 THEN 'x' ELSE '1' END AS INTEGER) > 0`,
		"item only":           `SELECT 10 / (l_qty - 2)` + join,
		"residual only":       `SELECT l_qty` + join + ` AND 10 / (l_qty - c_custkey * 0 - 3) > 0`,
	}
	withSnowflake(t, 1)
	// The cases rely on the join's order: l_qty 2 first, 4 later.
	e, p := deferredTestPlan(t, snowflakeFixture()+`SELECT l_qty`+join)
	sc, err := e.prepareScan(context.Background(), p, nil)
	if err != nil {
		t.Fatal(err)
	}
	order, err := e.selectScanned(context.Background(), p, sc, nil)
	if err != nil || len(order) < 3 || order[0][0].I != 2 || !slices.ContainsFunc(order[1:], func(r []Value) bool { return r[0].I == 4 }) {
		t.Fatalf("join order changed: %v rows, %v", len(order), err)
	}
	for name, q := range queries {
		t.Run(name, func(t *testing.T) {
			run := func(off bool) error {
				testNoStreamedJoinSelect = off
				defer func() { testNoStreamedJoinSelect = false }()
				e, p := deferredTestPlan(t, snowflakeFixture()+q)
				sc, err := e.prepareScan(context.Background(), p, nil)
				if err != nil {
					t.Fatal(err)
				}
				if !off && !streamedJoinSelect(e, p, sc.req) {
					t.Fatal("selectStreamedJoin does not apply")
				}
				_, err = e.selectScanned(context.Background(), p, sc, nil)
				return err
			}
			want, got := run(true), run(false)
			if want == nil || got == nil || got.Error() != want.Error() {
				t.Fatalf("got %v, want %v", got, want)
			}
			if divides := strings.Contains(got.Error(), "division by zero"); divides != (name != "residual after item") {
				t.Fatalf("%s: unexpected error %v", name, got)
			}
		})
	}
}

// Select lists and residuals that read more than their row keep the
// materialized path.
func TestStreamedJoinSelectRefusesNonLocalExpressions(t *testing.T) {
	withSnowflake(t, 1)
	join := ` FROM lineitem, orders WHERE l_orderkey = o_orderkey`
	for name, q := range map[string]string{
		"subquery": `SELECT (SELECT MAX(c_custkey) FROM customer)` + join,
		"volatile": `SELECT random()` + join,
		"window":   `SELECT ROW_NUMBER() OVER ()` + join,
		"order":    `SELECT l_orderkey` + join + ` ORDER BY l_orderkey`,
		"limit":    `SELECT l_orderkey` + join + ` LIMIT 3`,
		"srf":      `SELECT generate_series(1, 2)` + join,
	} {
		t.Run(name, func(t *testing.T) {
			e, p := deferredTestPlan(t, snowflakeFixture()+q)
			if p.meta == nil || p.meta.join == nil {
				t.Skip("not planned over a join")
			}
			sc, err := e.prepareScan(context.Background(), p, nil)
			if err != nil {
				t.Fatal(err)
			}
			if streamedJoinSelect(e, p, sc.req) {
				t.Fatal("admitted")
			}
		})
	}
}
