// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"os"
	"slices"
)

const (
	outerLeafFactRows      = 512
	outerLeafCandidateRows = 1024
)

var errOuterLeafFactCap = errors.New("outer leaf fact demand row cap")

// Only postpone a single stored nullable leaf. The normal probe still
// evaluates the complete join key, so independently necessary column
// predicates can safely be broader than the set of composite keys.
func (e *executor) outerLeafDemandIndex(ctx context.Context, shape *starShape, jp *joinPlan, ways []snowflakeSideways) int {
	if os.Getenv("REDIS_ARROW_OUTER_LEAF_DEMAND") != "1" ||
		!shape.snowflake || !e.arrowFilterAvailable(ctx) || shape.outerCount() != 1 ||
		len(shape.crossKeys) != 0 || len(ways) != 0 || shape.residual != nil {
		return -1
	}
	fact := jp.items[shape.fact]
	if !e.publishedJoinSource(ctx, fact.base) || !e.ramFactDemand(fact.view()) || len(fact.base.snapshotSegments()) != 1 ||
		!snowflakePurePredicate(andAll(shape.filters[shape.fact]), fact.view().types()) {
		return -1
	}
	factColumns := 0
	for _, c := range fact.view().Columns {
		if !shape.need[c.Name] {
			continue
		}
		factColumns++
		if factColumns > 16 || !c.Type.Kind.isInteger() && c.Type.Kind != KindDate &&
			(c.Type.Kind != KindDecimal || c.Type.Precision < 1 || c.Type.Precision > 38) {
			return -1
		}
	}
	outer := -1
	for i, dim := range shape.dims {
		it := jp.items[dim.item]
		if dim.branch != nil || !e.publishedJoinSource(ctx, it.base) {
			return -1
		}
		if slices.ContainsFunc(shape.filters[dim.item], func(expr Expr) bool {
			return !snowflakePurePredicate(expr, it.view().types())
		}) {
			return -1
		}
		if !dim.outer {
			continue
		}
		if it.base.SnapshotRows == nil || *it.base.SnapshotRows < 2048 || len(it.base.snapshotSegments()) != 1 ||
			len(dim.dimCols) != 2 || len(dim.factCols) != 2 || len(shape.filters[dim.item]) != 0 {
			return -1
		}
		outer = i
	}
	return outer
}

// Retain only a bounded fact read through the existing prepared-inner key
// demand and native filters. A private copy keeps an unadmitted read from
// changing the normal fact filters or the planned build.
func (e *executor) readOuterLeafDemand(ctx context.Context, shape *starShape, jp *joinPlan, dim *starDimension, params []Value) ([]map[string]Value, *scanRequest, error) {
	fact, leaf := jp.items[shape.fact], jp.items[dim.item]
	fv, lv := fact.view(), leaf.view()
	local := *shape
	local.dims = slices.Clone(shape.dims)
	local.filters = map[int][]Expr{shape.fact: slices.Clone(shape.filters[shape.fact])}
	e.enableStarRangeDemand(ctx, fv, local.dims)
	demand, err := starFactDimensionDemand(ctx, fv, local.dims, e.demandTermLimit())
	if err != nil || demand == nil {
		return nil, nil, cancelled(ctx)
	}
	local.filters[shape.fact] = append(local.filters[shape.fact], demand)
	wp, err := e.planWhere(ctx, andAll(local.filters[shape.fact]), fv, params)
	if err != nil || !wp.starRange || wp.none || wp.query == "" || wp.query == "*" {
		return nil, nil, cancelled(ctx)
	}
	// The index count is only an admission check. The callback below is
	// still bounded and the ordinary scan remains the authority.
	rows, err := e.store.countSnapshotCandidates(ctx, fv, wp.query)
	if err != nil || rows > outerLeafFactRows {
		return nil, nil, cancelled(ctx)
	}
	factCtx := e.arrowFactFilters(ctx, &local, fv)
	var facts []map[string]Value
	read, err := e.scanArrowJoinColumns(factCtx, &local, fact, shape.fact, params, true, func(page *colStore) error {
		if page.n > outerLeafFactRows-len(facts) {
			return errOuterLeafFactCap
		}
		for k := range page.n {
			facts = append(facts, page.rowMap(k))
		}
		return nil
	})
	if err != nil || !read || len(facts) == 0 {
		return nil, nil, cancelled(ctx)
	}
	terms := outerLeafDemandTerms(fv, lv, dim, facts)
	if len(terms) != 2 {
		return nil, nil, nil
	}
	// Use the existing pinned Search candidate and authoritative row fetch.
	// A published single generation has the same exact directory as an
	// overlay. Only this private request needs the overlay selection.
	published := *lv
	published.SnapshotOverlay = true
	if !e.snapshotIndexable(ctx, &published) ||
		e.store.paginationCaps(ctx, snapshotSourceIndex(ctx, &published))[0] <= 0 {
		return nil, nil, cancelled(ctx)
	}
	wp, err = e.planWhere(ctx, andAll(terms), &published, params)
	if err != nil || wp.none || wp.keys != nil || wp.query == "" || wp.query == "*" {
		return nil, nil, cancelled(ctx)
	}
	rows, err = e.store.countSnapshotCandidates(ctx, &published, wp.query)
	if err != nil || rows > outerLeafCandidateRows {
		return nil, nil, cancelled(ctx)
	}
	need := map[string]bool{}
	for _, c := range lv.Columns {
		if shape.need[c.Name] {
			need[c.Name] = true
		}
	}
	return facts, &scanRequest{meta: &published, where: wp, need: need, rowPool: &scanRowPool{}}, nil
}

// NULL in either fact component means the entire composite ON cannot match.
// The original probe also handles returns with a NULL key and preserves the
// ordinary chains when several returns match the same complete fact key.
func outerLeafDemandTerms(fact, leaf *tableMeta, dim *starDimension, facts []map[string]Value) []Expr {
	if len(dim.dimCols) != 2 || len(dim.factCols) != 2 {
		return nil
	}
	var types [2]ColType
	for i, name := range dim.dimCols {
		other, ok := fact.column(dim.factCols[i])
		column, exists := leaf.column(name)
		if !ok || !exists || !column.Indexed || !column.Type.Kind.isInteger() || column.Type != other.Type {
			return nil
		}
		types[i] = column.Type
	}
	values := [2]map[string]Value{{}, {}}
	for _, row := range facts {
		var key [2]Value
		nullable := false
		for i, col := range dim.factCols {
			v, present := row[col]
			if !present || v.Null {
				nullable = true
				break
			}
			if v.T != types[i] || v.I <= -exactDoubleLimit || v.I >= exactDoubleLimit {
				return nil
			}
			key[i] = v
		}
		if nullable {
			continue
		}
		for i, v := range key {
			k, _ := joinKey(v)
			values[i][k] = v
		}
	}
	if len(values[0]) == 0 {
		return nil
	}
	return []Expr{keyDemandExpr(dim.dimCols[0], values[0]), keyDemandExpr(dim.dimCols[1], values[1])}
}
