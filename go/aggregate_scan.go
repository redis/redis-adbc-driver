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
	"io"
	"maps"
	"time"
)

// scanPages visits indexed rows a cursor page at a time and closes the cursor
// on success, cancellation or an accumulator error. In-memory relations keep
// their existing materialization; direct key lookups are visited in batches.
func (e *executor) scanPages(ctx context.Context, req scanRequest, params []Value, visit func([]map[string]Value) error) (resultErr error) {
	if observer := q2YearDateObserver(ctx, req); observer != nil {
		start := time.Now()
		var rows int
		var callback time.Duration
		original := visit
		visit = func(page []map[string]Value) error {
			visitStart := time.Now()
			rows += len(page)
			err := original(page)
			callback += time.Since(visitStart)
			return err
		}
		defer func() {
			if resultErr == nil {
				emitQ2Phase(observer, "q2_paged_date_scan", map[string]any{
					"elapsed_ns": (time.Since(start) - callback).Nanoseconds(), "rows": rows,
				})
			}
		}()
	}
	if req.where.none {
		return nil
	}
	// Only the cursor loop below hands out transient rows.
	pool := req.rowPool
	req.rowPool = nil
	if req.hashScan || (req.meta.Live || len(req.meta.PendingCleanup) > 0) && req.where.keys == nil && !req.meta.isMem {
		return e.scanBeyondCapPages(ctx, req, params, func(_ []string, rows []map[string]Value) error { return visit(rows) })
	}
	if req.streamJoin && req.meta.join != nil {
		if handled, err := e.scanStarJoinPages(ctx, req, params, ownedScanVisitor(req.ownedRows, visit)); handled {
			return err
		}
	}
	if handled, err := e.scanStreamedUnionPages(ctx, req, params, visit); handled {
		return err
	}
	if handled, err := e.scanDeferredUnionPages(ctx, req, params, visit); handled {
		return err
	}
	if req.meta.isMem {
		_, rows, err := e.scanMem(ctx, req, params)
		if err != nil {
			return err
		}
		return visit(rows)
	}
	if req.where.keys != nil {
		keys := req.where.keys
		for start := 0; start < len(keys); start += pipelineChunk {
			if err := cancelled(ctx); err != nil {
				return err
			}
			req.where.keys = keys[start:min(start+pipelineChunk, len(keys))]
			_, rows, err := e.scan(ctx, req, params)
			if err != nil {
				return err
			}
			if err := visit(rows); err != nil {
				return err
			}
		}
		return nil
	}
	var started time.Time
	if e.telemetry != nil {
		started = time.Now()
	}
	var fetched func()
	if e.aggregateMetrics != nil {
		fetched = e.aggregateMetrics.fetch.start()
	}
	it, err := e.openScan(ctx, req, params)
	if fetched != nil {
		fetched()
	}
	if e.telemetry != nil {
		e.telemetry.fetch.Add(int64(time.Since(started)))
	}
	if err != nil {
		return err
	}
	defer it.close(ctx)
	it.usePool(pool)
	for {
		if e.telemetry != nil {
			started = time.Now()
		}
		if e.aggregateMetrics != nil {
			fetched = e.aggregateMetrics.fetch.start()
		}
		_, rows, err := it.next(ctx)
		if fetched != nil {
			fetched()
		}
		if e.telemetry != nil {
			e.telemetry.fetch.Add(int64(time.Since(started)))
			e.telemetry.rows.Add(int64(len(rows)))
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := visit(rows); err != nil {
			return err
		}
	}
}

// aggregateRepresentativeNeed excludes per-row aggregate inputs and filters.
// Retain correlated-subquery dependencies and ordered-set direct arguments,
// which are evaluated at the group's representative row when reducing it.
func aggregateRepresentativeNeed(plan *selectPlan, aggs []*Func) map[string]bool {
	need := maps.Clone(plan.extraNeed)
	if need == nil {
		need = map[string]bool{}
	}
	refs := func(x Expr) {
		walkExprPruned(x, func(n Expr) bool {
			if f, ok := n.(*Func); ok && aggregateFuncs[f.Name] {
				return false
			}
			if r, ok := n.(*RowExpr); ok && r.up == 0 && r.presence != "" {
				need[r.presence] = true
			}
			if c, ok := n.(*ColumnRef); ok && c.Outer == 0 {
				need[c.Name] = true
			}
			return true
		})
	}
	for _, it := range plan.items {
		refs(it.expr)
	}
	for _, o := range plan.order {
		refs(o.expr)
	}
	refs(plan.having)
	refs(plan.qualify)
	for _, w := range plan.windows {
		for _, x := range w.fn.children() {
			refs(x)
		}
	}
	for _, f := range aggs {
		if orderedSetFuncs[f.Name] {
			for _, x := range f.Args {
				columnRefs(x, need)
			}
		}
	}
	return need
}

// aggregateOutput retains only the projected values and ordering keys.
type aggregateOutput struct {
	vals, keys []Value
	ordinal    int // preserve the previous stable order for equal keys
}

// aggregateTopK is a worst-first heap, bounded by OFFSET + LIMIT.
type aggregateTopK struct {
	rows  []aggregateOutput
	order []planOrder
}

func (h *aggregateTopK) better(a, b aggregateOutput) bool {
	if lessKeys(a.keys, b.keys, h.order) {
		return true
	}
	if lessKeys(b.keys, a.keys, h.order) {
		return false
	}
	return a.ordinal < b.ordinal
}
func (h aggregateTopK) Len() int           { return len(h.rows) }
func (h aggregateTopK) Less(i, j int) bool { return h.better(h.rows[j], h.rows[i]) }
func (h aggregateTopK) Swap(i, j int)      { h.rows[i], h.rows[j] = h.rows[j], h.rows[i] }
func (h *aggregateTopK) Push(x any)        { h.rows = append(h.rows, x.(aggregateOutput)) }
func (h *aggregateTopK) Pop() any {
	n := len(h.rows) - 1
	row := h.rows[n]
	h.rows[n] = aggregateOutput{}
	h.rows = h.rows[:n]
	return row
}

func aggregateTopLimit(plan *selectPlan, n int) int {
	if plan.windowed() || plan.distinct || len(plan.order) == 0 || plan.sel.Limit == nil || *plan.sel.Limit <= 0 {
		return 0
	}
	off := int64(0)
	if plan.sel.Offset != nil {
		off = *plan.sel.Offset
	}
	// Bounds avoid overflow and skip a heap that would retain every row.
	if off < 0 || off >= int64(n) || *plan.sel.Limit >= int64(n)-off {
		return 0
	}
	return int(off + *plan.sel.Limit)
}

// Only proven star-stream leaves call this visitor. Workers and nested source
// requests never touch the coordinator's ownership marker. Restore the marker
// on success, error, cancellation and panic before any fallback can continue.
func ownedScanVisitor(owned *bool, visit func([]map[string]Value) error) func([]map[string]Value) error {
	if owned == nil {
		return visit
	}
	return func(rows []map[string]Value) error {
		previous := *owned
		*owned = true
		defer func() { *owned = previous }()
		return visit(rows)
	}
}

// Called only after every aggregate input has consumed the row. Shared memory
// rows retain the old clone-before-prune behavior; owned leaf maps can become
// the representative directly without aliasing a CTE, dimension or fact map.
func aggregateRepresentativeRow(row map[string]Value, need map[string]bool, shared bool) map[string]Value {
	if shared {
		row = maps.Clone(row)
	}
	for name := range row {
		if !need[name] {
			delete(row, name)
		}
	}
	return row
}
