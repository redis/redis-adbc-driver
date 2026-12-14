// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"sync/atomic"
)

// streamedUnion: an aggregate over a derived UNION ALL used to materialize
// the union's every row before reducing them. TPC-DS Q14's avg_sales averages
// three years of three sales channels' quantity * list price: about 3M rows,
// held at SF1 until the client ran out of memory. When a SELECT aggregates
// over a derived UNION ALL as its only FROM item, the derived table stays a
// lazy view (lazyView.streamOnly), and the aggregate's scan streams each
// branch as written, a join a page at a time, converting each row to the
// union's types as the materialization does. No predicate is pushed into a
// branch: the consumer's WHERE is checked on the union's rows, so every
// branch row is computed exactly as before, in the same order. A branch or
// operator the stream cannot run (aggregates, windows, DISTINCT, ORDER BY,
// LIMIT, set operations other than UNION ALL, correlated or set-returning
// items) keeps the materialization.

// streamedUnionEnabled lets tests compare results with and without it.
var streamedUnionEnabled = true

// streamedUnionStats counts the derived unions streamed into an aggregate;
// tests read it to tell which path a query took.
var streamedUnionStats struct{ runs atomic.Int64 }

// unionAggregateConsumer reports whether sel aggregates over a derived set
// operation as its only FROM item, without windows, DISTINCT or grouping
// sets: the one reader of that derived table, which reduces its rows as they
// come.
func unionAggregateConsumer(sel *SelectStmt) bool {
	if !streamedUnionEnabled {
		return false
	}
	sub := sel.FromSelect
	if sub == nil || sub.SetOp == nil || sel.From != nil || len(sel.Joins) > 0 || sel.FromFunc != nil || sel.FromLateral ||
		sel.FromGroup != nil || len(sel.GroupingSets) > 0 || sel.Distinct || len(sel.DistinctOn) > 0 || len(sel.Windows) > 0 ||
		sel.Qualify != nil || sel.SetOp != nil {
		return false
	}
	aggregate, ok := len(sel.GroupBy) > 0 || sel.Having != nil, true
	check := func(x Expr) {
		walkExpr(x, func(n Expr) {
			switch f := n.(type) {
			case *Func:
				aggregate = aggregate || aggregateFuncs[f.Name]
			case *WindowFunc:
				ok = false
			}
		})
	}
	for _, it := range sel.Items {
		check(it.Expr)
	}
	check(sel.Having)
	return ok && aggregate
}

// streamedUnionSafe reports whether every operator of a UNION ALL tree is
// UNION ALL, and every branch a plain SELECT that streams row by row.
func streamedUnionSafe(p *selectPlan) bool {
	if p == nil || p.sel == nil || p.noRows || p.sel.Limit != nil || p.sel.Offset != nil || p.sel.LimitExpr != nil ||
		p.sel.OffsetExpr != nil || len(p.order) > 0 || len(p.sel.OrderBy) > 0 {
		return false
	}
	if sp := p.setop; sp != nil {
		return sp.op == "UNION" && sp.all && len(sp.order) == 0 && streamedUnionSafe(sp.left) && streamedUnionSafe(sp.right)
	}
	return !p.aggregate && !p.windowed() && !p.distinct && len(p.distinctOn) == 0 && p.grouping == nil &&
		p.qualify == nil && p.having == nil && len(p.outerAggs) == 0 && len(p.extraNeed) == 0 && !p.hasCorrelated() &&
		!p.hasSetReturning() && p.recursive == nil && p.meta != nil && p.meta.view == nil && p.meta.lazy == nil
}

// streamUnionRows visits a stream-only view's rows, a page at a time, keyed
// by its column names: each branch in order, its rows converted to each
// UNION ALL's column types.
func (e *executor) streamUnionRows(ctx context.Context, lv *lazyView, params []Value, visit func([]map[string]Value) error) error {
	p := lv.plan
	if sp := p.setop; sp != nil {
		for _, branch := range []*selectPlan{sp.left, sp.right} {
			err := e.streamUnionRows(ctx, &lazyView{plan: branch, names: lv.names, streamOnly: true}, params, func(rows []map[string]Value) error {
				for _, row := range rows {
					for i, name := range lv.names {
						v, ok := row[name]
						if !ok {
							continue
						}
						value, err := coerceIn(v, p.items[i].typ, e.zone())
						if err != nil {
							return invalidArg(err)
						}
						row[name] = value
					}
				}
				return visit(rows)
			})
			if err != nil {
				return err
			}
		}
		return nil
	}
	sc, err := e.prepareScan(ctx, p, params)
	if err != nil {
		return err
	}
	req := sc.req
	// No ORDER BY or LIMIT: every column the select list reads is fetched.
	req.late, req.limit, req.sortBy, req.ties = nil, nil, nil, nil
	req.streamJoin = req.meta.join != nil
	env := e.newEnv(ctx, p.meta.types(), params)
	return e.scanPages(ctx, req, params, func(rows []map[string]Value) error {
		out := make([]map[string]Value, 0, len(rows))
		for _, row := range rows {
			if err := cancelled(ctx); err != nil {
				return err
			}
			env.row = row
			m := make(map[string]Value, len(lv.names))
			for i, it := range p.items {
				v, err := env.eval(it.expr)
				if err != nil {
					return invalidArg(err)
				}
				m[lv.names[i]] = v
			}
			out = append(out, m)
		}
		return visit(out)
	})
}

// scanStreamedUnionPages is scanPages over a stream-only view: its rows that
// satisfy the request's residual. false means nothing was consumed, and the
// view is materialized (runView), as when the request needs more than a
// plain scan.
func (e *executor) scanStreamedUnionPages(ctx context.Context, req scanRequest, params []Value, visit func([]map[string]Value) error) (bool, error) {
	if req.meta == nil || req.meta.view == nil || !req.meta.view.streamOnly {
		return false, nil
	}
	if ctx != nil && ctx.Value(retainedAllocationKey{}) != nil {
		// Retained execution keeps its own allocation accounting.
		return false, nil
	}
	if req.livePartition != nil || req.unmanagedPartition != nil || req.authoritative || len(req.dependencies) != 0 ||
		len(req.visibility) != 0 || req.where.keys != nil || req.hashScan || req.ties != nil || req.late != nil ||
		req.ranges != nil || req.limit != nil || len(req.sortBy) != 0 {
		return false, nil
	}
	if req.where.none {
		return true, nil
	}
	streamedUnionStats.runs.Add(1)
	residual := req.where.residual
	env := e.newEnv(ctx, req.meta.types(), params)
	return true, e.streamUnionRows(ctx, req.meta.view, params, func(rows []map[string]Value) error {
		if residual != nil {
			kept := rows[:0]
			for _, row := range rows {
				env.row = row
				v, err := env.eval(residual)
				if err != nil {
					return invalidArg(err)
				}
				if b, ok := truthy(v); ok && b {
					kept = append(kept, row)
				}
			}
			rows = kept
		}
		if len(rows) == 0 {
			return nil
		}
		return visit(rows)
	})
}
