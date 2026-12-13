// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"os"
)

const arrowDateMembershipRows = 32

var errArrowDateMembershipLimit = errors.New("bounded date membership prefix exceeded")

// Replace a small, pinned, positive DATE membership by exact typed equality
// terms in the speculative join plan. The ordinary statement still owns any
// unsupported condition and the evaluation of its original predicate.
func (e *executor) lowerArrowDateMembership(ctx context.Context, meta *tableMeta, where Expr, params []Value) Expr {
	if os.Getenv("REDIS_ARROW_BOUNDED_DATE_MEMBERSHIP") != "1" || !containsSubquery(where) {
		return where
	}
	terms := conjuncts(where, nil)
	changed := false
	for i, term := range terms {
		sq, ok := term.(*Subquery)
		if !ok || !e.pureDateMembershipSubquery(ctx, sq, 3) || sq.plan.items[0].typ != typeDate {
			continue
		}
		column, ok := arrowFixedColumn(meta, sq.X)
		if !ok || column.Type != typeDate {
			continue
		}
		e.ensureCache()
		rows, found := e.cache.sub[sq]
		if !found {
			err := e.isolatedChild().visitSelectRows(ctx, sq.plan, params, func(row []Value) error {
				if len(rows) == arrowDateMembershipRows {
					return errArrowDateMembershipLimit
				}
				rows = append(rows, row)
				return nil
			})
			if err != nil {
				continue
			}
			e.cache.sub[sq] = rows
		}
		if len(rows) == 0 || len(rows) > arrowDateMembershipRows {
			continue
		}
		var filter Expr
		for _, row := range rows {
			if len(row) != 1 || row[0].Null || row[0].T != typeDate {
				filter = nil
				break
			}
			eq := &Binary{Op: "=", L: sq.X, R: &Literal{V: row[0]}}
			if filter == nil {
				filter = eq
			} else {
				filter = &Binary{Op: "OR", L: filter, R: eq}
			}
		}
		if filter != nil {
			terms[i], changed = filter, true
			if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
				m.loweredDateMemberships.Add(1)
			}
		}
	}
	if !changed {
		return where
	}
	return andAll(terms)
}

func (e *executor) pureDateMembershipSubquery(ctx context.Context, sq *Subquery, depth int) bool {
	if depth <= 0 || sq.Kind != SubqueryIn || sq.Not || sq.correlated || sq.rowCompare ||
		sq.plan == nil || !groupedHavingColumn(sq.X) || !isSimpleView(sq.plan) ||
		!e.scalarCohortSource(ctx, sq.plan.meta) {
		return false
	}
	p := sq.plan
	if len(p.items) != 1 || !groupedHavingColumn(p.items[0].expr) || len(p.sel.With) != 0 ||
		p.sel.SetOp != nil || p.sel.Where == nil || p.sel.LimitExpr != nil || p.sel.OffsetExpr != nil ||
		len(p.order) != 0 || !p.streamable() || *p.meta.SnapshotRows > 128*1024 {
		return false
	}
	types := p.meta.types()
	env := e.newEnv(ctx, types, nil)
	for _, term := range conjuncts(p.sel.Where, nil) {
		if nested, ok := term.(*Subquery); ok {
			if !e.pureDateMembershipSubquery(ctx, nested, depth-1) {
				return false
			}
			continue
		}
		copy, ok := pushableCopy(term, func(col *ColumnRef) (Expr, bool) {
			c := *col
			return &c, col.Outer == 0
		})
		if !ok {
			return false
		}
		folded, ok := earlyEmptyFoldPredicate(env, copy)
		if !ok || !snowflakePurePredicate(folded, types) {
			return false
		}
	}
	return true
}
