// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"sync/atomic"
)

// setCTEStats counts the WITH queries materialized as sets, and the rows
// they skipped; tests read it to tell which path a query took.
var setCTEStats struct{ runs, duplicates atomic.Int64 }

// distinctSetRows evaluates a query read as a set: a WITH query that every
// reference reads so (execCache.setOnly), or a branch of UNION, INTERSECT or
// EXCEPT without ALL (runSetOp). A WITH query is read so when each [NOT] IN,
// EXISTS, ANY or ALL subquery that reads it directly in its FROM neither
// aggregates, groups nor limits its rows (setSemanticsBody). Such a reader
// computes the same result over its rows without duplicates, so each
// distinct row is kept once while the
// query's rows stream past (a join a page at a time), instead of collecting
// every row first. TPC-DS Q95's ws_wh pairs the lines of each web order with
// those of the order's other warehouses: about 6.9M rows at SF1, of about
// 1.2M distinct ones. handled is false for a query that does not stream
// (aggregates, windows, ordering, limits, DISTINCT, set operations, a late
// projection); it then runs as before.
func (e *executor) distinctSetRows(ctx context.Context, plan *selectPlan, params []Value) (rows [][]Value, handled bool, err error) {
	if !streamableSetRows(plan) {
		return nil, false, nil
	}
	if rows, ok, err := e.segmentPrefixKeyRows(ctx, plan, params); ok || err != nil {
		return rows, ok, err
	}
	if rows, ok, err := e.segmentDistinctSetRows(ctx, plan, params); ok || err != nil {
		return rows, ok, err
	}
	seen := map[string]bool{}
	keyFor := setKeyEncoder()
	handled, err = e.streamSetRows(ctx, plan, params, func(vals []Value) error {
		key := keyFor(vals)
		if seen[key] {
			setCTEStats.duplicates.Add(1)
			return nil
		}
		if err := retainedAllocate(ctx, 1, int64(len(key))+64); err != nil {
			return err
		}
		seen[key] = true
		rows = append(rows, vals)
		return nil
	})
	return rows, handled, err
}

func streamableSetRows(p *selectPlan) bool {
	// A join streams from the shape of its in-memory join relation.
	return !(p.noRows || p.distinct || p.setop != nil || p.grouping != nil || p.meta == nil || p.meta.isMem && p.meta.join == nil ||
		p.aggregate || p.having != nil || len(p.outerAggs) > 0 || p.windowed() || len(p.extraNeed) > 0 || p.hasCorrelated() ||
		p.hasSetReturning() || len(p.order) > 0 || p.sel.Limit != nil || p.sel.Offset != nil || len(p.distinctOn) > 0)
}

// The caller has checked streamableSetRows.
func (e *executor) streamSetRows(ctx context.Context, plan *selectPlan, params []Value, visit func([]Value) error) (bool, error) {
	sc, err := e.prepareScan(ctx, plan, params)
	if err != nil {
		return true, err
	}
	if sc.req.late != nil {
		return false, nil
	}
	setCTEStats.runs.Add(1)
	req := sc.req
	req.streamJoin = req.meta.join != nil
	env := e.newEnv(ctx, plan.meta.types(), params)
	err = e.scanPages(ctx, req, params, func(page []map[string]Value) error {
		for _, row := range page {
			if err := cancelled(ctx); err != nil {
				return err
			}
			env.row = row
			vals, err := evalItems(env, plan.items)
			if err != nil {
				return err
			}
			if err := visit(vals); err != nil {
				return err
			}
		}
		return nil
	})
	return true, err
}
