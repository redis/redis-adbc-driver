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
	"container/heap"
	"context"
	"math"
	"slices"
)

// Ordered narrow projections whose index ordering is lossy retain only the
// final OFFSET+LIMIT rows. Every residual is checked before heap admission.
func (e *executor) selectTopK(ctx context.Context, plan *selectPlan, sc selectScan, params []Value) ([][]Value, bool, error) {
	k := aggregateTopLimit(plan, math.MaxInt)
	if !selectTopKShape(plan, sc, k) {
		return nil, false, nil
	}
	if rows, handled, err := e.selectPositional(ctx, plan, sc, params); handled {
		return rows, true, err
	}
	rows, err := e.selectTopKRows(ctx, plan, params, k, func(visit func(map[string]Value) error) error {
		return e.scanPages(ctx, sc.req, params, func(rows []map[string]Value) error {
			for _, row := range rows {
				if err := visit(row); err != nil {
					return err
				}
			}
			return nil
		})
	})
	return rows, true, err
}

// selectTopKRows consumes a row at a time and retains only owned keys and
// values. visit's producer may reuse its row map.
func (e *executor) selectTopKRows(ctx context.Context, plan *selectPlan, params []Value, k int,
	read func(visit func(map[string]Value) error) error) ([][]Value, error) {
	env := e.newEnv(ctx, plan.meta.types(), params)
	e.diagnostics.setPhase("select_topk")
	top := aggregateTopK{order: plan.order}
	ordinal := 0
	keys := make([]Value, len(plan.order))
	err := read(func(vals map[string]Value) error {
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
		if len(top.rows) == k && !top.better(row, top.rows[0]) {
			return nil
		}
		var err error
		row.vals, err = evalItems(env, plan.items)
		if err != nil {
			return err
		}
		retainTopKKeys(&top, row, k)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := sortSliceUnstable(ctx, top.rows, func(i, j int) bool { return top.better(top.rows[i], top.rows[j]) }); err != nil {
		return nil, err
	}
	kept := applyLimit(top.rows, plan.sel.Offset, plan.sel.Limit)
	out := make([][]Value, len(kept))
	for i, r := range kept {
		out[i] = r.vals
	}
	return out, nil
}

// selectTopKShape admits projections whose rows can be evaluated independently.
// Volatile and correlated expressions retain their established serial path.
func selectTopKShape(plan *selectPlan, sc selectScan, k int) bool {
	if k == 0 || sc.indexSort || plan.hasCorrelated() || len(plan.extraNeed) != 0 || plan.qualify != nil {
		return false
	}
	for _, it := range plan.items {
		switch it.expr.(type) {
		case *ColumnRef, *Literal:
		default:
			return false
		}
	}
	for _, o := range plan.order {
		if _, ok := o.expr.(*ColumnRef); !ok {
			return false
		}
	}
	return true
}

func retainTopK(top *aggregateTopK, row aggregateOutput, k int) {
	if len(top.rows) == k && !top.better(row, top.rows[0]) {
		return
	}
	if len(top.rows) < k {
		heap.Push(top, row)
	} else {
		top.rows[0] = row
		heap.Fix(top, 0)
	}
}

// The caller has already checked admission. Preserve its scratch keys only
// while entering the heap, then reuse the root's storage on replacement.
func retainTopKKeys(top *aggregateTopK, row aggregateOutput, k int) {
	if len(top.rows) < k {
		row.keys = slices.Clone(row.keys)
		heap.Push(top, row)
	} else {
		row.keys = append(top.rows[0].keys[:0], row.keys...)
		top.rows[0] = row
		heap.Fix(top, 0)
	}
}
