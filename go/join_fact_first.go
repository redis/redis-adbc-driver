// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"maps"
	"slices"
)

// Small keyed facts.
//
// A streamed star or snowflake shape prepares every dimension before it reads
// its fact, and its fact is the table with the most stored rows. A dimension
// without a filter of its own is read whole: its keys are too many to demand
// of the fact (starFactDimensionDemand). When the fact's own filters select a
// few rows by a key set (`o.id IN (…)`), that read is nearly all the work: on
// RAM, a 100-row orders fact read all 250,000 customers in 0.9 s, while the
// fact's own lookup took 8 ms. The eager join would read the fact first and
// look up each dimension by its keys (nativeJoinLookups), but the streamed
// shape is planned before it, from stored row counts alone.
//
// So a fact whose filters hold a key set, and whose index counts few enough
// candidates for them (factFirstLimit), is read first (readFactFirst) and its
// rows are kept. Each dimension, or a snowflake branch's root, is then
// filtered by the fact rows' join keys (factKeyDemand), one Search union on
// the column's TAG key mirror where it has one, and the kept rows are probed
// as the fact. On a mirrored column the union may hold as many keys as a
// literal IN list's (keyUnionLimit, #677): up to 16,384 for a dimension of
// 131,072 or more rows, so the fact may then hold more rows too. The shape, its join types, residual and output are otherwise
// unchanged. A branch whose root is filtered so plans its own join from that
// root (its own streamed fact-first read, or the eager join's order).
//
// RAM only. Flex reads managed tables from exact directories rather than
// counted Search candidates (snapshotIndexable), and its analytical shapes
// keep the plans they were measured with.

// factFirstRows is the most index candidates a streamed shape's keyed fact
// may have to be read before its dimensions (readFactFirst) when its
// dimensions' columns admit at most maxUnionTerms keys each. A fact of four
// times as many rows still has that many distinct keys when its keys repeat
// (four orders per customer). A mirrored column that admits more keys
// (keyUnionLimit) admits a proportionally larger fact (factFirstLimit). A
// larger fact keeps the streamed plan and its parallel fact reader. Tests
// set it to -1 to keep every fact streamed.
var factFirstRows int64 = 4096

// factFirstLimit is the most index candidates a keyed fact may have to be
// read first when its dimensions' join columns admit at most keys distinct
// keys (factKeyLimit): factFirstRows per maxUnionTerms keys, 65,536 for the
// 16,384 keys of a long mirrored union (keyTagUnionTermsMax).
func factFirstLimit(keys int) int64 {
	return factFirstRows * int64(keys) / maxUnionTerms
}

// readFactFirst reads the streamed fact's rows, through its filters, when it
// is a small keyed fact: a stored managed table, on RAM, whose filters bound
// one of its indexed columns to a key set (factKeySet), joined to at least
// one dimension whose rows its keys can restrict (factKeyLimit), and whose
// index counts at most factFirstLimit candidates for the filters. The
// count is the upper bound joinOrder uses: every visible row matches in some
// segment's index. ok false keeps the streamed plan, as does a count that
// fails for any reason but cancellation: the count only selects a plan, as
// broadSnowflakeFact's does. scanItem is the shape's item reader; the rows it
// passes are copied, since a page's row maps need not outlive consume.
func (e *executor) readFactFirst(ctx context.Context, shape *starShape, jp *joinPlan, params []Value, scanItem func(int, func([]map[string]Value) error) error) (rows []map[string]Value, ok bool, err error) {
	if factFirstRows < 0 || e.store == nil || e.store.flexEnabled() {
		return nil, false, nil
	}
	it := jp.items[shape.fact]
	base, view := it.base, it.view()
	filters := shape.filters[shape.fact]
	if base.isMem || base.view != nil || !factKeySet(filters, view) {
		return nil, false, nil
	}
	keys, err := e.factKeyLimit(ctx, shape, jp)
	if err != nil {
		// A mirror that can't be read only selects a plan, as a count does.
		return nil, false, cancelled(ctx)
	}
	if keys == 0 {
		return nil, false, nil
	}
	wp, err := e.planWhere(ctx, andAll(filters), view, params)
	if err != nil {
		// The streamed plan reports it when it reads the fact.
		return nil, false, cancelled(ctx)
	}
	var n int64
	switch {
	case wp.none:
	case wp.keys != nil:
		n = int64(len(wp.keys))
	case wp.query == "" || wp.query == "*":
		return nil, false, nil
	case base.SnapshotOverlay:
		if !e.snapshotIndexable(ctx, base) {
			return nil, false, nil
		}
		n, err = e.store.countSnapshotCandidates(ctx, base, wp.query)
	default:
		n, err = e.store.countMatches(ctx, base.index(), wp.query)
	}
	if err != nil {
		return nil, false, cancelled(ctx)
	}
	if n > factFirstLimit(keys) {
		return nil, false, nil
	}
	err = scanItem(shape.fact, func(page []map[string]Value) error {
		for _, r := range page {
			rows = append(rows, maps.Clone(r))
		}
		return nil
	})
	if err != nil {
		return nil, true, err
	}
	return rows, true, nil
}

// factKeySet reports whether a conjunct of filters bounds an indexed column
// of view to a key set of at most keyTagUnionTermsMax constants, the longest
// union a literal IN list may push (longKeyUnionQuery): an equality, or an
// OR whose every operand has an equality on that column, as IN lists, row IN
// lists and key demands are written (literalInList, keyDemandExpr). Only a
// key set admits the candidate count: its candidates are its keys' rows,
// while a range or a residual may select most of a large fact. A list that
// planWhere doesn't push leaves the count nothing to bound (readFactFirst).
func factKeySet(filters []Expr, view *tableMeta) bool {
	for _, f := range filters {
		for _, c := range conjuncts(f, nil) {
			if keySetColumn(c, view) {
				return true
			}
		}
	}
	return false
}

// keySetColumn is factKeySet for one conjunct.
func keySetColumn(c Expr, view *tableMeta) bool {
	var leaves []Expr
	for stack := []Expr{c}; len(stack) > 0; {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if b, ok := n.(*Binary); ok && b.Op == "OR" {
			stack = append(stack, b.R, b.L)
			continue
		}
		if leaves = append(leaves, n); len(leaves) > keyTagUnionTermsMax {
			return false
		}
	}
	var cols []string
	for j, leaf := range leaves {
		eq := map[string]bool{}
		for _, x := range conjuncts(leaf, nil) {
			if ref, op, _, ok := comparison(x); ok && op == "=" {
				eq[ref.Name] = true
			}
		}
		if j == 0 {
			for name := range eq {
				cols = append(cols, name)
			}
		} else {
			cols = slices.DeleteFunc(cols, func(name string) bool { return !eq[name] })
		}
		if len(cols) == 0 {
			return false
		}
	}
	return slices.ContainsFunc(cols, func(name string) bool {
		cm, ok := view.column(name)
		return ok && cm.Indexed
	})
}

// factKeyLimit is the most distinct keys any dimension join column of shape
// admits from the fact (factKeyColumnLimit), or 0 when factKeyDemand can
// restrict none (factKeyColumn).
func (e *executor) factKeyLimit(ctx context.Context, shape *starShape, jp *joinPlan) (int, error) {
	most := 0
	for _, dim := range shape.dims {
		for _, col := range dim.dimCols {
			cm, ok := factKeyColumn(jp, dim.item, col)
			if !ok {
				continue
			}
			limit, err := e.factKeyColumnLimit(ctx, jp, dim.item, cm)
			if err != nil {
				return 0, err
			}
			most = max(most, limit)
		}
	}
	return most, nil
}

// factKeyColumnLimit is the most distinct fact keys item's join column cm
// may be filtered by: demandTermLimit, or on RAM, for a column with a TAG key
// mirror, as many as a literal IN list's union on it (keyUnionLimit, by the
// table's row images). Errors reading the mirror are returned.
func (e *executor) factKeyColumnLimit(ctx context.Context, jp *joinPlan, item int, cm columnMeta) (int, error) {
	limit, err := e.keyUnionLimit(ctx, jp.items[item].view(), cm)
	if err != nil {
		return 0, err
	}
	return max(e.demandTermLimit(), limit), nil
}

// factKeyColumn returns item's join column col when the fact's keys may
// restrict it: an indexed integer or date column of a stored table, the
// exact key types starFactDimensionDemand demands of a fact.
func factKeyColumn(jp *joinPlan, item int, col string) (columnMeta, bool) {
	it := jp.items[item]
	if it.base.isMem || it.base.view != nil {
		return columnMeta{}, false
	}
	cm, ok := it.view().column(col)
	if !ok || !cm.Indexed || !(cm.Type.Kind.isInteger() || cm.Type.Kind == KindDate) {
		return columnMeta{}, false
	}
	return cm, true
}

// factKeyDemand filters each dimension by the join keys of the fact rows
// read first (readFactFirst), as starFactDimensionDemand filters a fact by
// its dimensions' keys: for each of its join columns that factKeyColumn
// admits, the fact rows' distinct non-NULL keys in the paired fact column
// (factKeysExpr). A dimension row outside it equals no fact row's key, so no
// dimension, inner or outer, loses a match, and the probes still compare
// every key. No key at all is FALSE. More keys than the column admits
// (factKeyColumnLimit), a value of another type or one joinKey cannot key
// leave that column unfiltered. The filter goes to a single-table
// dimension's filters, or to a snowflake branch's root, whose own join then
// starts from it. A dimension whose every filter is a short demand is marked
// factKeyed (scanParallelDimension). It returns how many dimensions it
// filtered.
func (e *executor) factKeyDemand(ctx context.Context, shape *starShape, jp *joinPlan, facts []map[string]Value) (int, error) {
	short := e.demandTermLimit()
	filtered := 0
	for d := range shape.dims {
		dim := &shape.dims[d]
		var demands []Expr
		long := false
		for pair, dimCol := range dim.dimCols {
			cm, ok := factKeyColumn(jp, dim.item, dimCol)
			if !ok || pair >= len(dim.factCols) {
				continue
			}
			limit, err := e.factKeyColumnLimit(ctx, jp, dim.item, cm)
			if err != nil {
				return 0, err
			}
			values := map[string]Value{}
			safe := true
			for _, row := range facts {
				if err := cancelled(ctx); err != nil {
					return 0, err
				}
				v, present := row[dim.factCols[pair]]
				if !present || v.T != cm.Type {
					safe = false
					break
				}
				if v.Null {
					continue
				}
				key, ok := joinKey(v)
				if !ok {
					safe = false
					break
				}
				if values[key] = v; len(values) > limit {
					safe = false
					break
				}
			}
			if safe {
				demands = append(demands, factKeysExpr(dimCol, values, short))
				long = long || len(values) > short
			}
		}
		if len(demands) == 0 {
			continue
		}
		demand := andAll(demands)
		if dim.branch == nil {
			shape.filters[dim.item] = append(slices.Clone(shape.filters[dim.item]), demand)
		} else {
			// snowflakeBranchPlan puts the root first.
			root := dim.branch.items[0]
			root.pushed = append(slices.Clone(root.pushed), demand)
		}
		dim.unfiltered = false
		dim.factKeyed = !long
		filtered++
	}
	return filtered, nil
}

// factKeysExpr is col's membership in values, the fact's keys: a key demand
// (keyDemandExpr) of at most short values, else the same OR as a literal IN
// list. unionTerm pushes a longer key demand nowhere, but a literal list on
// a TAG key mirror up to its keyUnionLimit (longKeyUnionQuery), and a list it
// doesn't push is a residual probing the list's hash set (literalInList).
func factKeysExpr(col string, values map[string]Value, short int) Expr {
	x := keyDemandExpr(col, values)
	if or, ok := x.(*Binary); ok && len(values) > short {
		or.keyDemand = false
	}
	return x
}
