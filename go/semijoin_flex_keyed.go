// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"cmp"
	"context"
	"errors"
	"io"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Flex keyed semi-join builds.
//
// With Flex a semi-join is built whole before its outer rows are read
// (semiJoinState), and sibling bodies over one table share that read
// (semijoin_shared.go). For TPC-H Q21 that is all 6,001,215 lineitem rows,
// read serially at 21,000 to 80,000 rows/s on the EC2 Flex fleet: more than
// the statement deadline. Q21's outer side, a join's 75,871 rows, has 72,110
// distinct order keys, whose lineitem rows are 356,794.
//
// When a join's rows are filtered by decorrelated subqueries (scanMem), every
// outer key is known before the first subquery is evaluated. A keyed build
// reads only the inner rows with those first keys: their complete Flex
// candidates in batches of flexUnionBatchTerms point terms, each batch one
// Search evaluation (fetchCompleteFlexCandidates), on parallel workers. Every
// sibling body over the same table and key is built from the same read, and
// each body still evaluates its whole WHERE clause and select list on every
// row. The groups of exactly those keys are complete, so they are recorded as
// probed (see evalSemiJoin); any other key still runs per row.

// Costs on the TPC-H SF1 Flex shard (Redis Software 8.8.0, bigstore v2 with
// Search on disk, verified 4x QPF: 6 Search workers), measured from a Linux
// client in the server's network namespace (see
// docs/sdlc/changes/tpch-q21-flex-keyed-semijoin/validation.md):
//   - A union of `@l_orderkey:[k k]` point terms took 1.9–2.4 ms per term,
//     at 256 to 4,096 terms, with no warm-cache gain on a repeat. Six
//     concurrent 1,024-term unions took 0.39 ms per term in all, and twelve
//     0.35 ms: Search's workers are the limit.
//   - Q21's whole build read lineitem serially at 12 to 47 µs per row on
//     that host (faster once its rows were in the RAM tier), and at about
//     19 µs per row in the fleet's earlier SF1 run. The model takes 16 µs;
//     Q21's keys favour the keyed build at either end of that range.
//
// The model compares keys × flexKeyedTermCost / min(workers,
// flexKeyedSearchWorkers) with inner rows × flexWholeBuildRowCost. It leaves
// out the keyed rows' own reads, a few rows per key against a term's
// milliseconds.
const (
	flexKeyedTermCost      = 2100 * time.Microsecond
	flexKeyedSearchWorkers = 6
	flexWholeBuildRowCost  = 16 * time.Microsecond
	// flexKeyedWorkers bounds the batches read at once: enough to keep
	// Search's workers busy while others fetch their rows.
	flexKeyedWorkers   = 8
	flexKeyedChunkKeys = flexUnionBatchTerms
	// flexKeyedMinInnerRows keeps small inner sides on their whole build.
	flexKeyedMinInnerRows = 2 * wideFetchChunk
	flexKeyedPhase        = "flex_keyed_semi_join_build"
	// flexKeyedFallbackPhase marks a keyed build that failed other than by
	// cancellation, before the whole build replaced it.
	flexKeyedFallbackPhase = "flex_keyed_semi_join_fallback"
)

// errFlexKeyedRefused stops a keyed build whose batch of candidates Search
// or the candidate budget refused; the whole build runs instead.
var errFlexKeyedRefused = errors.New("flex keyed semi-join candidates refused")

// flexKeyedSemiJoins builds, for a join's rows, the decorrelated subqueries
// of its residual (probes) whose keyed build costs less than their whole
// build, together with their siblings. Any other leaves its state as it was.
func (e *executor) flexKeyedSemiJoins(ctx context.Context, probes []*Subquery, rows []map[string]Value, types map[string]ColType) {
	if e.store == nil || !e.store.flexEnabled() || len(rows) == 0 || len(probes) == 0 {
		return
	}
	done := map[*Subquery]bool{}
	for _, sq := range probes {
		if done[sq] {
			continue
		}
		done[sq] = true
		col, ok := e.flexKeyedColumn(ctx, sq)
		if !ok {
			continue
		}
		group := []*Subquery{sq}
		for _, sb := range probes {
			if done[sb] {
				continue
			}
			if c, ok := e.flexKeyedColumn(ctx, sb); ok && c.Name == col.Name && sb.semi.outer[0] == sq.semi.outer[0] &&
				sameSemiTable(sq.semi.plan.meta, sb.semi.plan.meta) {
				done[sb] = true
				group = append(group, sb)
			}
		}
		e.flexKeyedBuild(ctx, group, col, rows, types)
	}
}

// flexKeyedColumn returns the inner first key column of a semi-join that may
// have a keyed build: an unbuilt, unprobed body that Flex alone made eager,
// a plain read of one stored managed table with a plain index, whose first
// key is an indexed integer column.
func (e *executor) flexKeyedColumn(ctx context.Context, sq *Subquery) (columnMeta, bool) {
	sj := sq.semi
	if sj == nil || sj.joined || len(sj.outer) == 0 || len(sj.plan.items) == 0 {
		return columnMeta{}, false
	}
	if _, row := sq.X.(*RowExpr); row {
		return columnMeta{}, false // probed groups don't answer a row IN
	}
	r := e.semiJoinState(ctx, sq)
	if !r.eager || r.built || r.failed || r.probed != nil || r.probeFailed {
		return columnMeta{}, false
	}
	m := sj.plan.meta
	if !e.sharedSemiBody(ctx, sj.plan) || !managedRowIDTable(m) || !e.store.flexSnapshotTable(m) || !m.PlainIndex || m.SnapshotRows == nil {
		return columnMeta{}, false
	}
	cm, ok := lookupColumn(m, sj.plan.items[0].expr)
	if !ok || !cm.Indexed || !simpleName(cm.field()) || !cm.Type.Kind.isInteger() {
		return columnMeta{}, false
	}
	return cm, true
}

// flexKeyedChunk is one batch of a keyed build: a union of point terms and
// the keys it holds.
type flexKeyedChunk struct {
	query string
	keys  map[string]bool
}

// flexKeyedBuild builds group's bodies (one table and first key column) from
// the inner rows with the first keys of rows, when that costs less than their
// whole build. Errors leave every state as it was, for the whole build.
func (e *executor) flexKeyedBuild(ctx context.Context, group []*Subquery, col columnMeta, rows []map[string]Value, types map[string]ColType) {
	trigger := group[0].semi
	ref := trigger.outer[0]
	z := e.zone()
	meta := trigger.plan.meta
	// With a TAG key mirror each batch is a union of TAG terms
	// (keyTagUnionQuery), exact for every integer key. The cost model below
	// keeps NUMERIC terms, so the mirror makes a chosen keyed build cheaper
	// without changing which builds are keyed.
	attr, mirrored, err := e.keyTagMirror(ctx, meta, col)
	if err != nil {
		return
	}
	// The distinct non-NULL first keys, as values of the inner column.
	byKey := map[string]Value{}
	for i, row := range rows {
		if i%semiProbePage == 0 && cancelled(ctx) != nil {
			return
		}
		v, ok := row[ref.name]
		if !ok {
			if _, known := types[ref.name]; !known {
				return
			}
			continue // NULL
		}
		if v.Null {
			continue
		}
		k, ok := semiKey(v, trigger.types[0])
		if !ok {
			return
		}
		if _, seen := byKey[k]; seen {
			continue
		}
		// Integer Search equality is exact only within double precision
		// (as for page probes), or on a TAG key mirror.
		cv, err := coerceIn(v, col.Type, z)
		if err != nil || cv.Null || (cv.I > exactDoubleLimit || cv.I < -exactDoubleLimit) && (!mirrored || !v.T.Kind.isInteger()) {
			return
		}
		if k2, ok := semiKey(cv, trigger.types[0]); !ok || k2 != k {
			return
		}
		byKey[k] = cv
	}
	var inner int64
	for _, seg := range meta.snapshotSegments() {
		inner += seg.Rows
	}
	if inner < flexKeyedMinInnerRows {
		return
	}
	workers := 1
	if e.parallelProbes(ctx, meta) {
		workers = e.workerBudget.capacity()
		if e.queryWorkers > 0 {
			workers = min(workers, e.queryWorkers)
		}
		workers = max(1, min(workers, flexKeyedWorkers))
	}
	keyed := time.Duration(len(byKey)) * flexKeyedTermCost / time.Duration(min(workers, flexKeyedSearchWorkers))
	if keyed >= time.Duration(inner)*flexWholeBuildRowCost {
		return
	}

	// The members' scans, as their shared whole build would prepare them
	// (which records each one's plan and phase).
	previous := e.diagnostics.currentPhase()
	child := e.isolatedChild()
	var req scanRequest
	need := map[string]bool{col.Name: true}
	plans := make([]*selectPlan, len(group))
	for i, sq := range group {
		plan := sq.semi.plan
		sc, err := child.prepareScan(ctx, plan, e.params)
		if err != nil || !plainSemiScan(sc.req) {
			return
		}
		if i == 0 {
			req = sc.req
		}
		for k := range sc.req.need {
			need[k] = true
		}
		columnRefs(plan.sel.Where, need)
		plans[i] = plan
	}
	req.need = need

	// Batches of sorted keys, each one union of point terms, or of TAG terms
	// on a mirror.
	type keyValue struct {
		key string
		v   Value
	}
	sorted := make([]keyValue, 0, len(byKey))
	for k, v := range byKey {
		sorted = append(sorted, keyValue{k, v})
	}
	slices.SortFunc(sorted, func(a, b keyValue) int { return cmp.Compare(a.v.I, b.v.I) })
	var chunks []flexKeyedChunk
	for start := 0; start < len(sorted); start += flexKeyedChunkKeys {
		part := sorted[start:min(start+flexKeyedChunkKeys, len(sorted))]
		vals := make([]Value, len(part))
		keys := make(map[string]bool, len(part))
		for i, k := range part {
			vals[i] = k.v
			keys[k.key] = true
		}
		var q string
		var ok bool
		if mirrored {
			q, ok = keyTagUnionQuery(col, attr, vals, z)
		} else {
			q, ok = integerRunUnionQuery(col, vals, z)
		}
		if !ok || q == "" || q == noMatchQuery {
			return
		}
		chunks = append(chunks, flexKeyedChunk{query: q, keys: keys})
	}

	grant := 1
	if workers > 1 && len(chunks) > 1 {
		g, err := e.workerBudget.acquireBounded(ctx, e.queryWorkers, min(len(chunks), workers))
		if err != nil {
			return // cancelled: the evaluation reports it
		}
		defer e.workerBudget.release(g)
		grant = g
	}
	e.diagnostics.setPhase(flexKeyedPhase)
	builders, failed, err := e.runFlexKeyedChunks(ctx, group, plans, req, col, chunks, grant)
	if err != nil {
		if cancelled(ctx) == nil {
			e.diagnostics.setPhase(flexKeyedFallbackPhase)
		}
		return
	}
	e.diagnostics.restorePhase(previous)
	if scope := snapshotOf(ctx); scope != nil && scope.pin != nil {
		if err := scope.pin.valid(ctx); err != nil {
			return
		}
	}
	for i, sq := range group {
		if failed[i].Load() {
			// Its whole build reads these rows too and would fail the
			// same way: its per-row runs report the error the original
			// query has.
			subqueryStats.semiJoins.Add(1)
			e.semiJoinState(ctx, sq).failed = true
			continue
		}
		merged := builders[0][i]
		ok := true
		for w := 1; w < len(builders) && ok; w++ {
			ok = merged.merge(builders[w][i]) == nil
		}
		if !ok {
			continue // its whole build decides
		}
		sj := sq.semi
		probed := map[string]bool{}
		for _, row := range rows {
			key, null, ok, err := sj.semiRowKey(func(ref outerRef) (Value, error) {
				if v, ok := row[ref.name]; ok {
					return v, nil
				}
				if t, ok := types[ref.name]; ok {
					return nullValue(t), nil
				}
				return Value{}, errors.New("unknown outer column")
			})
			if err != nil || !ok || null {
				continue // evaluated per row, or never equal
			}
			probed[key] = true
		}
		r := e.semiJoinState(ctx, sq)
		r.groups, r.distinct, r.rows, r.probed = merged.groups, merged.distinct, merged.rows, probed
		subqueryStats.semiJoins.Add(1)
		subqueryStats.keyedSemiJoins.Add(1)
	}
}

// runFlexKeyedChunks reads every chunk's complete candidates on grant
// workers, each body adding the rows of the chunk's keys to its builder.
// builders[w][i] is worker w's builder of group[i]; failed[i] marks a body
// whose clause or key failed on a row. A read error or a refused batch
// returns an error.
func (e *executor) runFlexKeyedChunks(ctx context.Context, group []*Subquery, plans []*selectPlan, req scanRequest, col columnMeta,
	chunks []flexKeyedChunk, grant int) ([][]*semiBuilder, []atomic.Bool, error) {
	failed := make([]atomic.Bool, len(group))
	var live atomic.Int64
	live.Store(int64(len(group)))
	builders := make([][]*semiBuilder, grant)
	errs := make([]error, grant)
	var next atomic.Int64
	var stop atomic.Bool
	keyType := group[0].semi.types[0]
	run := func(w int) {
		local := e.isolatedChild()
		local.cache = newExecCache()
		local.workerBudget = nil
		members := make([]*sharedSemiMember, len(group))
		builders[w] = make([]*semiBuilder, len(group))
		for i, sq := range group {
			b := newSemiBuilder(e, sq, &semiResult{})
			builders[w][i] = b
			members[i] = &sharedSemiMember{plan: plans[i], b: b, env: local.newEnv(ctx, plans[i].meta.types(), e.params)}
		}
		for !stop.Load() && live.Load() > 0 {
			c := int(next.Add(1) - 1)
			if c >= len(chunks) {
				return
			}
			if err := cancelled(ctx); err != nil {
				errs[w] = err
				stop.Store(true)
				return
			}
			if err := local.readFlexKeyedChunk(ctx, req, col, keyType, chunks[c], members, failed, &live); err != nil {
				errs[w] = err
				stop.Store(true)
				return
			}
		}
	}
	if grant < 2 {
		run(0)
	} else {
		var wg sync.WaitGroup
		var panicOnce sync.Once
		var panicValue any
		for w := range grant {
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() {
					if p := recover(); p != nil {
						stop.Store(true)
						panicOnce.Do(func() { panicValue = p })
					}
				}()
				run(w)
			}()
		}
		wg.Wait()
		if panicValue != nil {
			panic(panicValue)
		}
	}
	for _, err := range errs {
		if err != nil {
			return nil, nil, err
		}
	}
	if live.Load() == 0 {
		return nil, nil, errFlexKeyedRefused // every body failed: the whole builds report it
	}
	return builders, failed, nil
}

// readFlexKeyedChunk reads one chunk's complete candidates, in one Search
// evaluation, and adds each row whose first key is one of the chunk's to the
// bodies that have not failed.
func (e *executor) readFlexKeyedChunk(ctx context.Context, req scanRequest, col columnMeta, keyType ColType, chunk flexKeyedChunk,
	members []*sharedSemiMember, failed []atomic.Bool, live *atomic.Int64) error {
	cands, _, err := fetchCompleteFlexCandidates(ctx, e.store, req.meta, chunk.query, flexScanCandidates)
	if err != nil {
		return err
	}
	if cands == nil {
		return errFlexKeyedRefused
	}
	req.where = wherePlan{query: chunk.query}
	req.flexCandidates = cands
	it, err := e.openScan(ctx, req, e.params)
	if err != nil {
		return err
	}
	defer it.close(ctx)
	for {
		_, page, err := it.next(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, row := range page {
			v, ok := row[col.Name]
			if !ok || v.Null {
				continue
			}
			// Only this chunk's keys: a row whose newest version moved to
			// another key belongs to that key's chunk.
			if k, ok := semiKey(v, keyType); !ok || !chunk.keys[k] {
				continue
			}
			for i, m := range members {
				if failed[i].Load() {
					continue
				}
				if m.visit(row) != nil && !failed[i].Swap(true) {
					live.Add(-1)
				}
			}
		}
	}
}
