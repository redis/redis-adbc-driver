// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

import (
	"context"
	"errors"
	"maps"
	"math"
	"strconv"
	"sync"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// parallelSelectTopK scans disjoint managed row-ID ranges and retains only the
// best OFFSET+LIMIT rows in each worker. It is the exact bounded alternative
// when Redis cannot sort exactly (for example, because one value contains a
// NUL byte), and when an exact index sort cannot push LIMIT because a residual
// predicate must be checked first. The final range is open-ended so concurrent
// inserts follow the same inclusion rule as partitioned aggregates.
func (e *executor) parallelSelectTopK(ctx context.Context, plan *selectPlan, sc selectScan, params []Value) (out [][]Value, handled bool, resultErr error) {
	if e.store.flexEnabled() {
		return nil, false, nil
	}
	k := aggregateTopLimit(plan, math.MaxInt)
	meta := plan.meta
	// selectTopKShape rejects an index-ordered scan because the serial path can
	// normally stream it. A residual prevents the index LIMIT, though, and makes
	// Redis sort the complete match set before that stream can return its first
	// page. Partition by managed row ID in that case and sort only each bounded
	// worker heap. Keep a genuinely pushed LIMIT on the established index path.
	shapeScan := sc
	shapeScan.indexSort = false
	if sc.pushLimit || !selectTopKShape(plan, shapeScan, k) || meta.SnapshotOverlay && !e.snapshotIndexable(ctx, meta) || meta.isMem || meta.Adopted || meta.KeyRows || meta.AppIndex ||
		sc.req.where.none || sc.req.where.keys != nil || !parallelPredicate(sc.req.where.residual) {
		return nil, false, nil
	}
	last, err := e.store.rowSequence(ctx, meta)
	if errors.Is(err, goredis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, wrapRedis(err, "reading row sequence failed")
	}
	if last < aggregatePartitionRows*2 || last >= exactDoubleLimit {
		return nil, false, nil
	}
	workers := min(effectiveQueryWorkers(e.queryWorkers), int((last+aggregatePartitionRows-1)/aggregatePartitionRows))
	if e.workerBudget != nil {
		grant, err := e.workerBudget.acquireBounded(ctx, e.queryWorkers, workers)
		if err != nil {
			return nil, true, cancelled(ctx)
		}
		workers = grant
		defer e.workerBudget.release(grant)
	}
	if workers < 2 {
		return nil, false, nil
	}
	if e.workerGrant != nil {
		e.workerGrant.Store(int64(workers))
	}
	late := sc.req.late
	// The pinned published row set cannot change between ranking and fetch.
	// Mutable inputs still check existence before consuming any heap slot.
	deferProjection := late != nil && e.publishedJoinSource(ctx, meta)
	e.diagnostics.setPhase("parallel_select_topk")
	e.diagnostics.setPlan(map[string]any{"kind": "parallel_select_topk", "workers": workers,
		"partition_rows": aggregatePartitionRows, "residual": sc.req.where.residual, "sql_limit": plan.sel.Limit,
		"sql_offset": plan.sel.Offset, "batched_projection": deferProjection})
	// prepareScan may have reduced req.need to residual inputs for late
	// projection. Workers need the sort inputs while scanning, but fetch late
	// output fields only when a row can enter the heap. A wide SELECT * must
	// not turn into a full-width transfer of the entire source table.
	need := maps.Clone(sc.req.need)
	if need == nil {
		need = map[string]bool{}
	}
	for _, o := range plan.order {
		columnRefs(o.expr, need)
	}

	statement := ctx
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	jobs := make(chan int64)
	tops := make([]aggregateTopK, workers)
	var wg sync.WaitGroup
	for w := range workers {
		tops[w].order = plan.order
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			local := *e
			local.cache = newExecCache()
			env := local.newEnv(ctx, meta.types(), params)
			ordinal := 0
			keys := make([]Value, len(plan.order))
			for lo := range jobs {
				hi := min(last, lo+aggregatePartitionRows-1)
				where := partitionWhere(sc.req.where, lo, hi, hi == last)
				req := scanRequest{meta: meta, where: where, need: need}
				if meta.SnapshotOverlay {
					req.ranges = &rowIDRangeScan{lo: lo, hi: hi}
				}
				err := local.scanPages(ctx, req, params, func(rows []map[string]Value) error {
					for _, vals := range rows {
						if err := cancelled(ctx); err != nil {
							return err
						}
						env.row = vals
						row := aggregateOutput{ordinal: ordinal, keys: keys}
						ordinal++
						for i, o := range plan.order {
							v, err := env.eval(o.expr)
							if err != nil {
								return invalidArg(err)
							}
							keys[i] = v
						}
						if len(tops[w].rows) == k && !tops[w].better(row, tops[w].rows[0]) {
							continue
						}
						if deferProjection {
							row.vals = []Value{vals[rowIDField]}
							retainTopKKeys(&tops[w], row, k)
							continue
						}
						if late != nil {
							key := meta.prefix() + strconv.FormatInt(vals[rowIDField].I, 10)
							fetch := local.store.fetchRows
							if meta.SnapshotOverlay {
								fetch = func(ctx context.Context, keys, fields []string) ([]aggRow, error) {
									return local.store.fetchSnapshotVisible(ctx, meta, keys, fields)
								}
							}
							fetched, err := fetch(ctx, []string{key}, late.fields)
							if err != nil {
								return err
							}
							if fetched[0] == nil {
								continue // deletion does not consume a heap/LIMIT slot
							}
							projected, err := decodeRow(meta, fetched[0], late.need)
							if err != nil {
								return err
							}
							env.row = projected
						}
						values, evalErr := evalItems(env, plan.items)
						if evalErr != nil {
							return evalErr
						}
						row.vals = values
						retainTopKKeys(&tops[w], row, k)
					}
					return nil
				})
				if err != nil {
					cancel(err)
					return
				}
			}
		}(w)
	}
dispatch:
	for lo := int64(1); lo <= last; lo += aggregatePartitionRows {
		select {
		case jobs <- lo:
		case <-ctx.Done():
			break dispatch
		}
	}
	close(jobs)
	wg.Wait()
	if err := poolErr(statement, ctx); err != nil {
		return nil, true, err
	}

	merged := aggregateTopK{order: plan.order}
	ordinal := 0
	for w := range tops {
		for _, row := range tops[w].rows {
			row.ordinal = ordinal
			ordinal++
			retainTopK(&merged, row, k)
		}
	}
	if err := sortSliceUnstable(ctx, merged.rows, func(i, j int) bool { return merged.better(merged.rows[i], merged.rows[j]) }); err != nil {
		return nil, true, err
	}
	kept := applyLimit(merged.rows, plan.sel.Offset, plan.sel.Limit)
	if deferProjection && len(kept) != 0 {
		out, err := e.projectTopKWinners(ctx, plan, meta, late, kept, params)
		return out, true, err
	}
	out = make([][]Value, len(kept))
	for i, row := range kept {
		out[i] = row.vals
	}
	return out, true, nil
}

func (e *executor) projectTopKWinners(ctx context.Context, plan *selectPlan, meta *tableMeta, late *lateProjection, rows []aggregateOutput, params []Value) ([][]Value, error) {
	keys := make([]string, len(rows))
	for i, row := range rows {
		keys[i] = meta.prefix() + strconv.FormatInt(row.vals[0].I, 10)
	}
	var fetched []aggRow
	var err error
	if meta.SnapshotOverlay {
		fetched, err = e.store.fetchSnapshotVisible(ctx, meta, keys, late.fields)
	} else {
		fetched, err = e.store.fetchRows(ctx, keys, late.fields)
	}
	if err != nil {
		return nil, err
	}
	env := e.newEnv(ctx, meta.types(), params)
	out := make([][]Value, len(rows))
	for i, raw := range fetched {
		if raw == nil {
			return nil, errorf(adbc.StatusIO, "published result row is missing during top-N projection")
		}
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		env.row, err = decodeRow(meta, raw, late.need)
		if err != nil {
			return nil, err
		}
		out[i], err = evalItems(env, plan.items)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}
