// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"fmt"
	goredis "github.com/redis/go-redis/v9"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

type overBudgetParallelReplies struct {
	*parallelNativeReplies
	count    int64
	searches atomic.Int64
	failure  error
	// keys, when set, answer a complete candidate fetch (LIMIT 0 n);
	// otherwise the fetch returns the first count row keys.
	keys []string
	// limit, when nonzero, is Search's maximum LIMIT: a larger fetch gets
	// its native result-limit refusal.
	limit int
	// fetches counts FT.SEARCH calls with a nonzero LIMIT.
	fetches atomic.Int64
	// answer, when set, evaluates each FT.SEARCH query itself: its count
	// and every matching key, in order.
	answer func(query string) (int64, []string)
	// queries records each FT.SEARCH query, in order.
	queries []string
	// fetched counts HASH reads, by key.
	fetched map[string]int
}

func (h *overBudgetParallelReplies) replyProof(c goredis.Cmder) error {
	switch c.Name() {
	case "ft.info":
		seg, ok := h.segments[fmt.Sprint(c.Args()[1])]
		if !ok {
			return errors.New("unknown proof source")
		}
		c.(onceCmd).SetVal(pageReadyInfo(seg))
		return nil
	case "ft.search":
		h.searches.Add(1)
		if strings.Contains(fmt.Sprint(c.Args()[2]), rowIDField) {
			return errors.New("parallel fallback introduced numeric row-ID filter")
		}
		if h.failure != nil {
			return h.failure
		}
		n := c.Args()[6].(int)
		h.mu.Lock()
		h.queries = append(h.queries, fmt.Sprint(c.Args()[2]))
		h.mu.Unlock()
		if h.limit > 0 && n > h.limit {
			return completeLimitError(fmt.Sprintf("LIMIT exceeds maximum of %d", h.limit))
		}
		count, keys := h.count, h.keys
		if h.answer != nil {
			count, keys = h.answer(fmt.Sprint(c.Args()[2]))
		}
		reply := []any{count}
		if n > 0 {
			h.fetches.Add(1)
			if keys == nil {
				seg := h.segments[fmt.Sprint(c.Args()[1])]
				for i := int64(1); i <= min(int64(n), h.count); i++ {
					keys = append(keys, seg.Prefix+fmt.Sprint(i))
				}
			}
			for _, k := range keys[:min(n, len(keys))] {
				reply = append(reply, k)
			}
		}
		c.(onceCmd).SetVal(reply)
		return nil
	case "zmscore":
		scores := make([]any, len(c.Args())-2)
		for i := range scores {
			scores[i] = "0"
		}
		c.(*goredis.Cmd).SetVal(scores)
		return nil
	case "hmget":
		h.mu.Lock()
		if h.fetched != nil {
			h.fetched[fmt.Sprint(c.Args()[1])]++
		}
		h.mu.Unlock()
	}
	return h.replyParallel(c)
}
func (h *overBudgetParallelReplies) ProcessHook(_ goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, c goredis.Cmder) error {
		err := h.replyProof(c)
		if err != nil {
			c.SetErr(err)
		}
		return err
	}
}
func (h *overBudgetParallelReplies) ProcessPipelineHook(_ goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(_ context.Context, cs []goredis.Cmder) error {
		var es []error
		for _, c := range cs {
			if err := h.replyProof(c); err != nil {
				c.SetErr(err)
				es = append(es, err)
			}
		}
		if len(es) == 1 {
			return es[0]
		}
		return errors.Join(es...)
	}
}

func overBudgetParallelFixture(t *testing.T, n int64) (*executor, context.Context, scanRequest, *overBudgetParallelReplies) {
	t.Helper()
	e, ctx, req, base := parallelNativeStarFixture(t)
	fact := req.meta.join.items[1].base
	fact.SnapshotRows = &n
	fact.PlainIndex = true
	fact.SnapshotOverlay = false
	fact.Columns[0].Indexed = true
	base.n = n
	seg := fact.snapshotSegments()[0]
	base.segments[seg.Index] = seg
	for i := int64(4098); i <= n; i++ {
		base.rows[seg.Prefix+fmt.Sprint(i)] = aggRow{rowIDField: fmt.Sprint(i), "id": "1", "v": fmt.Sprint(i)}
	}
	e.store.flex = true
	hook := &overBudgetParallelReplies{parallelNativeReplies: base, count: n}
	c := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1"})
	t.Cleanup(func() { _ = c.Close() })
	c.AddHook(hook)
	e.store.client = c
	pred := &Binary{Op: "=", L: &ColumnRef{Name: "f.id"}, R: &Literal{V: intValue(typeInt64, 1)}}
	req.meta.join.items[1].pushed = []Expr{pred}
	req.where.residual = &Binary{Op: "AND", L: req.where.residual, R: pred}
	return e, ctx, req, hook
}

func TestParallelStarProvenOverBudgetFlexUsesOnlyCountThenRanges(t *testing.T) {
	// Over the shared budget too, so no shared materialization applies.
	shared, top := flexSharedCandidates, flexSharedCandidatesMax
	flexSharedCandidates, flexSharedCandidatesMax = flexScanCandidates, flexScanCandidates
	t.Cleanup(func() { flexSharedCandidates, flexSharedCandidatesMax = shared, top })
	n := int64(snapshotFlexCandidateCap + 1)
	e, ctx, req, h := overBudgetParallelFixture(t, n)
	count := 0
	handled, err := e.scanStarJoinPages(ctx, req, nil, func(rows []map[string]Value) error {
		for _, row := range rows {
			if row["f.id"].I != 1 {
				t.Error("complete predicate lost")
			}
		}
		count += len(rows)
		return nil
	})
	if !handled || err != nil || count != int(n)*2 || e.workerGrant.Load() != 2 || h.searches.Load() != 1 || e.workerBudget.option(OptionIntQueryWorkersActive) != "0" {
		t.Fatalf("proof/ranges: handled%v err%v count%d grant%d searches%d", handled, err, count, e.workerGrant.Load(), h.searches.Load())
	}
}

// A complete set smaller than two chunks keeps the serial candidate path.
func TestParallelStarAdmittedFlexStillKeepsSelectivePath(t *testing.T) {
	e, ctx, req, h := overBudgetParallelFixture(t, 4097)
	h.count = 2*starChunkRows - 1
	shape, ok := e.planStarShape(ctx, req.meta.join, req.need, req.where.residual)
	if !ok {
		t.Fatal("fixture shape refused")
	}
	handled, err := e.scanParallelStarFacts(ctx, shape, req.meta.join, nil, func([]map[string]Value) error { t.Error("admitted selective source consumed"); return nil })
	if handled || err != nil || e.workerGrant.Load() != 0 || h.searches.Load() != 1 || h.rangeReads != 0 {
		t.Fatalf("admitted query changed execution: %v %v grant%d searches%d", handled, err, e.workerGrant.Load(), h.searches.Load())
	}
}

func TestParallelStarAmbiguousFlexCountNeverFallsBack(t *testing.T) {
	e, ctx, req, h := overBudgetParallelFixture(t, 4097)
	h.failure = errors.Join(goredis.Nil, errors.New("candidate count reply lost"))
	count := 0
	handled, err := e.scanStarJoinPages(ctx, req, nil, func([]map[string]Value) error { count++; return nil })
	if !handled || err == nil || !strings.Contains(err.Error(), "reply lost") || count != 0 || e.workerGrant.Load() != 0 || h.rangeReads != 0 {
		t.Fatalf("ambiguous proof retried source: %v %v count%d grant%d", handled, err, count, e.workerGrant.Load())
	}
}

// A selective Flex fact within the shared budget discovers its complete
// candidates once and splits them across the workers. Only candidate rows
// are read, and each one is checked against the complete predicate: the
// candidate whose row no longer matches is dropped, and no directory range
// is read. Before shared candidates, this set kept the serial scan. Search
// runs once: the fetch's total is the count (fetchCompleteFlexCandidates).
// Counting first, then again before the fetch, evaluated it three times.
func TestParallelStarSharesFlexCandidatesAcrossWorkers(t *testing.T) {
	e, ctx, req, h := overBudgetParallelFixture(t, 4097)
	fact := req.meta.join.items[1].base
	seg := fact.snapshotSegments()[0]
	const k = 2000
	h.count, h.fetched = k, map[string]int{}
	for i := 1; i <= k; i++ {
		h.keys = append(h.keys, seg.Prefix+fmt.Sprint(i))
	}
	h.rows[seg.Prefix+"1500"]["id"] = "2"
	got := map[int64]int{}
	handled, err := e.scanStarJoinPages(ctx, req, nil, func(rows []map[string]Value) error {
		for _, row := range rows {
			if row["f.id"].I != 1 {
				t.Error("complete predicate lost")
			}
			got[row["f.v"].I]++
		}
		return nil
	})
	if !handled || err != nil || e.workerGrant.Load() != 2 || h.searches.Load() != 1 || h.rangeReads != 0 || e.workerBudget.option(OptionIntQueryWorkersActive) != "0" {
		t.Fatalf("shared candidates: handled%v err%v grant%d searches%d ranges%d", handled, err, e.workerGrant.Load(), h.searches.Load(), h.rangeReads)
	}
	for i := int64(1); i <= k; i++ {
		want := 2
		if i == 1500 {
			want = 0
		}
		if got[i] != want {
			t.Fatalf("row %d produced %d outputs, want %d", i, got[i], want)
		}
	}
	for key, n := range h.fetched {
		id, _ := strconv.ParseInt(strings.TrimPrefix(key, seg.Prefix), 10, 64)
		if !strings.HasPrefix(key, seg.Prefix) || id < 1 || id > k || n != 1 {
			t.Fatalf("read %s %d times; only candidates, once each", key, n)
		}
	}
	if len(h.fetched) != k {
		t.Fatalf("read %d candidate rows, want %d", len(h.fetched), k)
	}
}

// The fetch's total is its source's complete count, so a reply with fewer
// keys than its total fails the query. It never falls back to ranges,
// retries, or emits a row.
func TestParallelStarSharedFlexFetchRejectsShortReply(t *testing.T) {
	e, ctx, req, h := overBudgetParallelFixture(t, 4097)
	seg := req.meta.join.items[1].base.snapshotSegments()[0]
	const k = 2000
	h.count, h.fetched = k, map[string]int{}
	for i := 1; i < k; i++ {
		h.keys = append(h.keys, seg.Prefix+fmt.Sprint(i))
	}
	count := 0
	handled, err := e.scanStarJoinPages(ctx, req, nil, func(rows []map[string]Value) error { count += len(rows); return nil })
	if !handled || err == nil || !strings.Contains(err.Error(), "incomplete snapshot candidate materialization") || count != 0 ||
		h.searches.Load() != 1 || h.rangeReads != 0 || len(h.fetched) != 0 || e.workerBudget.option(OptionIntQueryWorkersActive) != "0" {
		t.Fatalf("short reply: handled%v err%v rows%d searches%d ranges%d fetched%d", handled, err, count, h.searches.Load(), h.rangeReads, len(h.fetched))
	}
}

// When Search's own result limit refuses the shared budget's fetch size, the
// reader counts first and fetches exactly that count, reusing it rather than
// counting again (openFlexSnapshotCandidatesCounted): three Search calls,
// with the same rows as the single fetch.
func TestParallelStarSharedFlexLimitRefusalCountsThenFetches(t *testing.T) {
	e, ctx, req, h := overBudgetParallelFixture(t, 4097)
	const k = 2000
	h.count, h.limit = k, 100000
	rows := 0
	handled, err := e.scanStarJoinPages(ctx, req, nil, func(r []map[string]Value) error { rows += len(r); return nil })
	if !handled || err != nil || rows != 2*k || e.workerGrant.Load() != 2 || h.searches.Load() != 3 || h.fetches.Load() != 1 || h.rangeReads != 0 {
		t.Fatalf("limit refusal: handled%v err%v rows%d grant%d searches%d fetches%d ranges%d", handled, err, rows, e.workerGrant.Load(), h.searches.Load(), h.fetches.Load(), h.rangeReads)
	}
}

// A fact filter whose complete set exceeds Search's result limit used to
// read every row of the fact's directory: SSB SF1 Q3.1's ASIA suppliers and
// dates keep 1.23M of lineorder's 6.0M rows, over the 1M limit, and its warm-up
// read 5.8M rows before the 60 s deadline (#801). When the filter's key
// union splits, the reader fetches the set again as batches under the limit,
// within flexSharedSplitFor, and reads only candidate rows, each once and
// checked against the complete predicate. A batch still over the limit is
// Search's refusal: the reader keeps its directory ranges, with the same rows.
func TestParallelStarFlexSplitsCandidatesOverResultLimit(t *testing.T) {
	// Scaled down 1,000×, in the production order: scan < shared < split.
	limit, scan, shared, top, split := flexSearchResultLimit, flexScanCandidates, flexSharedCandidates, flexSharedCandidatesMax, flexSharedCandidatesSplitMax
	flexSearchResultLimit = 1000
	flexScanCandidates = flexCandidateBudget{rows: 131, bytes: scan.bytes}
	flexSharedCandidates = flexCandidateBudget{rows: 1000, bytes: shared.bytes}
	flexSharedCandidatesMax = flexSharedCandidates
	flexSharedCandidatesSplitMax = flexCandidateBudget{rows: 2000, bytes: shared.bytes}
	t.Cleanup(func() {
		flexSearchResultLimit, flexScanCandidates, flexSharedCandidates, flexSharedCandidatesMax, flexSharedCandidatesSplitMax = limit, scan, shared, top, split
	})
	run := func(t *testing.T, runs [][2]int64) (rows map[int64]int, h *overBudgetParallelReplies, ranges bool) {
		e, ctx, req, h := overBudgetParallelFixture(t, 4097)
		fact := req.meta.join.items[1].base
		fact.Columns[1].Indexed = true
		seg := fact.snapshotSegments()[0]
		values := map[string]Value{}
		for _, r := range runs {
			for v := r[0]; v <= r[1]; v++ {
				values[fmt.Sprint(v)] = intValue(typeInt64, v)
			}
		}
		demand := keyDemandExpr("f.v", values)
		req.meta.join.items[1].pushed = append(req.meta.join.items[1].pushed, demand)
		req.where.residual = &Binary{Op: "AND", L: req.where.residual, R: demand}
		// The fixture's rows all have id 1, and v is the row ID.
		term := regexp.MustCompile(`@v:\[(\d+) (\d+)\]`)
		h.limit, h.fetched = flexSearchResultLimit, map[string]int{}
		// Each top-level group of @v ranges is a union; the groups intersect.
		group := regexp.MustCompile(`\((@v:[^()]*)\)`)
		h.answer = func(q string) (int64, []string) {
			var keys []string
			for v := int64(1); v <= 4097; v++ {
				in := true
				for _, g := range group.FindAllStringSubmatch(q, -1) {
					hit := false
					for _, m := range term.FindAllStringSubmatch(g[1], -1) {
						lo, _ := strconv.ParseInt(m[1], 10, 64)
						hi, _ := strconv.ParseInt(m[2], 10, 64)
						hit = hit || v >= lo && v <= hi
					}
					in = in && hit
				}
				if in {
					keys = append(keys, seg.Prefix+fmt.Sprint(v))
				}
			}
			return int64(len(keys)), keys
		}
		rows = map[int64]int{}
		handled, err := e.scanStarJoinPages(ctx, req, nil, func(page []map[string]Value) error {
			for _, row := range page {
				if row["f.id"].I != 1 {
					t.Error("complete predicate lost")
				}
				rows[row["f.v"].I]++
			}
			return nil
		})
		if !handled || err != nil || e.workerGrant.Load() != 2 || e.workerBudget.option(OptionIntQueryWorkersActive) != "0" {
			t.Fatalf("handled%v err%v grant%d queries %.300q", handled, err, e.workerGrant.Load(), h.queries)
		}
		for v := int64(1); v <= 4097; v++ {
			want := 0
			if _, ok := values[fmt.Sprint(v)]; ok {
				want = 2
			}
			if rows[v] != want {
				t.Fatalf("row %d produced %d outputs, want %d", v, rows[v], want)
			}
		}
		return rows, h, h.rangeReads != 0
	}

	t.Run("split", func(t *testing.T) {
		_, h, ranges := run(t, [][2]int64{{1, 700}, {1001, 1700}})
		if ranges || len(h.fetched) != 1400 {
			t.Fatalf("read %d rows (ranges %v), want only the 1,400 candidates", len(h.fetched), ranges)
		}
		for key, n := range h.fetched {
			if n != 1 {
				t.Fatalf("read %s %d times", key, n)
			}
		}
		// One batch per range of the demand, without first evaluating the
		// whole demand.
		batches := map[string]bool{}
		for _, q := range h.queries {
			batches[fmt.Sprint(strings.Contains(q, "(@v:[1 700])"), strings.Contains(q, "(@v:[1001 1700])"))] = true
		}
		if len(h.queries) != 2 || !batches["true false"] || !batches["false true"] {
			t.Fatalf("Search queries %q", h.queries)
		}
	})
	t.Run("batch over the limit", func(t *testing.T) {
		_, h, ranges := run(t, [][2]int64{{1, 1200}, {1501, 1700}})
		// The refused batches, then one count of the whole demand, over
		// flexSharedFor: the batches are not read again.
		if !ranges || len(h.queries) != 3 || strings.Count(h.queries[2], "(@v:[1 1200] | @v:[1501 1700])") != 2 {
			t.Fatalf("ranges %v after Search queries %q; want the directory after the refused batches and a count", ranges, h.queries)
		}
	})
}
