// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import "context"

// A driver aggregate keeps nothing of a row but its accumulators' values and,
// for a new group, the representative entries it reads after reduction
// (aggregateRepresentativeNeed). So the rows of two relations reach it as
// transient rows, one scratch map that the next row overwrites (#679), instead
// of a new map per row:
//
//   - a streamed star or snowflake join's output rows (streamJoin's sink), as
//     #908 gave a derived table's select list (selectStreamedJoin);
//   - a derived table's or WITH query's rows still held by position
//     (memPositional), such as TPC-H Q7, Q8 and Q9's outer aggregates over
//     their derived tables.
//
// Each keeps the rows, their order, every evaluation and the errors, with
// their precedence, of the map pages that scanPages would hand the aggregate.

// testNoTransientAggregate makes serialDriverAggregate read map pages, as
// before transientAggregate, for tests that compare the two.
var testNoTransientAggregate bool

// transientAggregate hands req's rows one at a time to add, which keeps
// nothing that refers to a row, when they can come as transient rows. When
// they cannot, handled is false and the caller reads scanPages as before; a
// join that declined to stream is then not tried again as a star (see
// transientJoinAggregate). A streamed join's aggregate is admitted already
// (streamingStarAggregate). Over held rows, the expressions evaluated on
// each row, the group keys and the aggregate calls, must hold no subquery:
// only those read nothing of the row once evaluated.
func (e *executor) transientAggregate(ctx context.Context, plan *selectPlan, aggs []*Func, req *scanRequest, params []Value, add func(map[string]Value) error) (bool, error) {
	if testNoTransientAggregate || e.gpu != nil || e.gpuRequested || req.where.none || req.meta == nil || !req.meta.isMem {
		return false, nil
	}
	if req.streamJoin && req.meta.join != nil {
		return e.transientJoinAggregate(ctx, req, params, add)
	}
	for _, g := range plan.sel.GroupBy {
		if containsSubquery(g) {
			return false, nil
		}
	}
	for _, f := range aggs {
		if containsSubquery(f) {
			return false, nil
		}
	}
	return e.transientMemRows(ctx, *req, params, add)
}

// transientJoinAggregate is scanPages's streamed star join (scanStarJoinPages)
// with its output rows going to add. The join checks the scan's residual
// itself, as there. A sink's error takes effect where visit's would (see
// streamJoin), so the join's own errors keep their precedence. A shape that
// declines does so before any row, exactly where scanStarJoinPages would;
// req.streamJoin is then cleared, so scanPages goes on to scanMem (and its
// snowflake attempt) without trying the declined star again.
func (e *executor) transientJoinAggregate(ctx context.Context, req *scanRequest, params []Value, add func(map[string]Value) error) (bool, error) {
	handled, err := e.streamJoin(ctx, req.meta.join, req.need, req.where.residual, params, true, nil, add)
	if !handled {
		req.streamJoin, req.ownedRows = false, nil
	}
	return handled, err
}

// transientMemRows is scanMem over an in-memory relation whose rows are
// still held by position, through one scratch map. It applies when scanMem
// would read nothing but those rows: no group, source keys, lazy query, view
// or join, and a residual that reads only the current row (rowLocalExpr), so
// that no semi-join or scalar probe reads a page of rows at once.
//
// scanMem checks the residual on every row before the aggregate sees any:
// its first error, or a cancellation it sees, comes before an aggregate
// error. So after add fails, the remaining rows are still checked against
// the residual, and add's error is returned only when none fails.
func (e *executor) transientMemRows(ctx context.Context, req scanRequest, params []Value, add func(map[string]Value) error) (bool, error) {
	m := req.meta
	if m.memPos == nil || m.group != nil || m.sourceKeys != nil || m.lazy != nil || m.view != nil || m.join != nil || !rowLocalExpr(req.where.residual) {
		return false, nil
	}
	names, rows, ok := m.memPos.positional()
	if !ok {
		return false, nil
	}
	residual := req.where.residual
	var env *evalEnv
	if residual != nil {
		env = e.newEnv(ctx, m.types(), params)
	}
	row := make(map[string]Value, len(names))
	var addErr error
	for _, r := range rows {
		if residual != nil {
			if err := cancelled(ctx); err != nil {
				return true, err
			}
		}
		scratchMemRow(row, names, r)
		if residual != nil {
			env.row = row
			v, err := env.eval(residual)
			env.row = nil
			if err != nil {
				return true, invalidArg(err)
			}
			if b, valid := truthy(v); !valid || !b {
				continue
			}
		}
		if addErr != nil {
			continue
		}
		if addErr = add(row); addErr != nil && residual == nil {
			return true, addErr
		}
	}
	return true, addErr
}

// aggregateRepresentativeCopy is aggregateRepresentativeRow for a transient
// row: a new map of row's entries that need names.
func aggregateRepresentativeCopy(row map[string]Value, need map[string]bool) map[string]Value {
	rep := make(map[string]Value, min(len(need), len(row)))
	for name := range need {
		if v, ok := row[name]; ok {
			rep[name] = v
		}
	}
	return rep
}
