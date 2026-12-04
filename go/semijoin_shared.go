// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"io"
	"slices"
)

// Sibling semi-joins are the decorrelated EXISTS / IN conjuncts of one WHERE
// clause whose bodies read the same table, such as TPC-H Q21's
//
//	EXISTS (SELECT * FROM lineitem l2 WHERE l2.l_orderkey = l1.l_orderkey
//		AND l2.l_suppkey <> l1.l_suppkey)
//	AND NOT EXISTS (SELECT * FROM lineitem l3 WHERE l3.l_orderkey = l1.l_orderkey
//		AND l3.l_suppkey <> l1.l_suppkey AND l3.l_receiptdate > l3.l_commitdate)
//
// On Flex each is built whole (semiJoinState), and each build read the whole
// table: Q21 read lineitem's 6M rows twice. The first one built now reads it
// once for each sibling that would be built whole anyway, evaluating each
// body's own WHERE clause and select list on every row.

// linkSemiSiblings records on each decorrelated EXISTS / IN conjunct of a
// WHERE clause, or its negation, the clause's other such conjuncts.
func linkSemiSiblings(where Expr) {
	var group []*Subquery
	for _, c := range conjuncts(where, nil) {
		for {
			u, ok := c.(*Unary)
			if !ok || u.Op != "NOT" {
				break
			}
			c = u.X
		}
		if sq, ok := c.(*Subquery); ok && sq.semi != nil && !sq.semi.joined && !slices.Contains(group, sq) {
			group = append(group, sq)
		}
	}
	if len(group) < 2 {
		return
	}
	for _, sq := range group {
		sq.semi.siblings = group
	}
}

// sharedSemiBody reports whether a semi-join's body is a plain read of one
// stored table, which visitSelectRows would stream through a cursor.
func (e *executor) sharedSemiBody(ctx context.Context, plan *selectPlan) bool {
	sel, m := plan.sel, plan.meta
	if m == nil || m.isMem || m.view != nil || m.lazy != nil || m.join != nil || m.Live || m.Unmanaged || len(m.PendingCleanup) > 0 ||
		len(sel.Joins) > 0 || sel.FromSelect != nil || len(sel.FromGroup) > 0 || !plan.streamable() || e.gpuRequested ||
		plan.recursive != nil || len(plan.order) > 0 || sel.Limit != nil || sel.Offset != nil || sel.LimitExpr != nil ||
		sel.OffsetExpr != nil || ctx.Value(retainedAllocationKey{}) != nil || containsSubquery(sel.Where) {
		return false
	}
	return !slices.ContainsFunc(plan.items, func(it planItem) bool { return containsSubquery(it.expr) })
}

// sameSemiTable reports whether two bodies read the same rows: the same
// table under the same pinned segments. Row prefixes are never reused.
func sameSemiTable(a, b *tableMeta) bool {
	return a == b || a.Schema == b.Schema && a.Name == b.Name && a.prefix() == b.prefix() && a.index() == b.index() &&
		a.SnapshotOverlay == b.SnapshotOverlay && slices.Equal(a.snapshotSegments(), b.snapshotSegments())
}

// plainSemiScan reports whether a body's scan reads every row of its table
// through a cursor and filters them by its WHERE clause alone: one that
// pushes nothing down, so reading every row and evaluating that clause on
// each returns its rows. Its only sort may be the implicit insertion order
// (by row ID) that prepareScan gives a plain read without Flex.
func plainSemiScan(req scanRequest) bool {
	w := req.where
	implicitOrder := len(req.sortBy) == 0 || len(req.sortBy) == 1 && req.sortBy[0] == sortKey{field: rowIDField}
	return !w.none && w.keys == nil && w.query == "*" && !req.meta.isMem && !req.meta.Live && len(req.meta.PendingCleanup) == 0 &&
		!req.hashScan && req.late == nil && req.ranges == nil && implicitOrder && req.limit == nil && req.ties == nil &&
		len(req.visibility) == 0 && !req.authoritative && req.livePartition == nil && req.unmanagedPartition == nil && req.flexCandidates == nil
}

// sharedSemiMember is one body of a shared build.
type sharedSemiMember struct {
	plan   *selectPlan
	b      *semiBuilder
	env    *evalEnv
	failed bool
}

// visit adds a row of the table to the body's groups if its WHERE clause
// holds, as its own scan's residual and select list would.
func (m *sharedSemiMember) visit(row map[string]Value) error {
	m.env.row = row
	if w := m.plan.sel.Where; w != nil {
		v, err := m.env.eval(w)
		if err != nil {
			return err
		}
		if b, ok := truthy(v); !ok || !b {
			return nil
		}
	}
	vals, err := evalItems(m.env, m.plan.items)
	if err != nil {
		return err
	}
	return m.b.add(vals)
}

// buildSharedSemiJoins builds sq together with its unbuilt eager siblings
// over the same table, from one scan of it. It returns false, leaving sq to
// buildSemiJoin, when no sibling qualifies. A body that fails on a row (an
// error, or a key it can't hash) is marked failed alone, as its own build
// would be; an error reading the table fails sq alone and leaves its
// siblings to their own builds.
func (e *executor) buildSharedSemiJoins(ctx context.Context, sq *Subquery, r *semiResult) bool {
	sj := sq.semi
	if len(sj.siblings) < 2 || sj.joined || !e.sharedSemiBody(ctx, sj.plan) {
		return false
	}
	// The siblings that would be built whole before reading the outer rows
	// (eager) and are not yet.
	var siblings []*Subquery
	var states []*semiResult
	for _, sb := range sj.siblings {
		if sb == sq || sb.semi == nil || sb.semi.joined || !sameSemiTable(sj.plan.meta, sb.semi.plan.meta) || !e.sharedSemiBody(ctx, sb.semi.plan) {
			continue
		}
		if sr := e.semiJoinState(ctx, sb); !sr.built && !sr.failed && sr.eager && sr.probed == nil {
			siblings, states = append(siblings, sb), append(states, sr)
		}
	}
	if len(siblings) == 0 {
		return false
	}
	child := e.isolatedChild()
	var req scanRequest
	need := map[string]bool{}
	var members []*sharedSemiMember
	add := func(sq *Subquery, r *semiResult) bool {
		plan := sq.semi.plan
		sc, err := child.prepareScan(ctx, plan, e.params)
		if err != nil || !plainSemiScan(sc.req) {
			return false
		}
		if members == nil {
			req = sc.req
		}
		for k := range sc.req.need {
			need[k] = true
		}
		columnRefs(plan.sel.Where, need)
		members = append(members, &sharedSemiMember{plan: plan, b: newSemiBuilder(e, sq, r), env: child.newEnv(ctx, plan.meta.types(), e.params)})
		return true
	}
	if !add(sq, r) {
		return false
	}
	for i, sb := range siblings {
		add(sb, states[i])
	}
	if len(members) < 2 {
		return false
	}
	// Every row, filtered by nothing: each body applies its own clause.
	req.need, req.where = need, wherePlan{query: "*"}
	it, err := child.openScan(ctx, req, e.params)
	if err != nil {
		r.failed = true
		return true
	}
	defer it.close(ctx)
	live := len(members)
	for live > 0 {
		_, rows, err := it.next(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			r.failed = true
			return true
		}
		for _, row := range rows {
			for _, m := range members {
				if !m.failed && m.visit(row) != nil {
					m.failed = true
					live--
				}
			}
			if live == 0 {
				break
			}
		}
	}
	for i, m := range members {
		subqueryStats.semiJoins.Add(1)
		if i > 0 {
			subqueryStats.sharedSemiJoins.Add(1)
		}
		if m.failed {
			// The per-row path reports any error the original query has
			// (see buildSemiJoin).
			m.b.r.failed = true
			continue
		}
		m.b.finish()
	}
	return true
}
