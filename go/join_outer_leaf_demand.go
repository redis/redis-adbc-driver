// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
)

const (
	outerLeafFactRows      = 512
	outerLeafCandidateRows = 1024
)

var errOuterLeafFactCap = errors.New("outer leaf fact demand row cap")

// These bits record admission checkpoints without publishing expressions,
// physical names, key values, or transport error text.
const (
	outerLeafStreamEntered = 1 << iota
	outerLeafPreparedCall
	outerLeafShapeBound
	outerLeafRetainedContext
	outerLeafLegacyFactFirst
	outerLeafEarlyPair
	outerLeafShapeChecked
	outerLeafSnowflakeShape
	outerLeafNativeFilter
	outerLeafSingleNullable
	outerLeafNoSideways
	outerLeafNoResidual
	outerLeafFactSource
	outerLeafFactTypes
	outerLeafDimensionSourceRefused
	outerLeafDimensionPredicateRefused
	outerLeafCompositeBuildRefused
	outerLeafDeferred
	outerLeafKeyDemand
	outerLeafFactSearch
	outerLeafFactCounted
	outerLeafFactCountBound
	outerLeafFactBuffered
	outerLeafBuildTerms
	outerLeafBuildSearch
	outerLeafBuildQuery
	outerLeafBuildCounted
	outerLeafBuildCountBound
	outerLeafBuildRead
	outerLeafBufferedFactCapHit
	outerLeafDimensionDateCast
	outerLeafDimensionDateCastProved
)

func recordOuterLeafAdmission(ctx context.Context, step int64) {
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.outerLeafAdmission.Or(step)
	}
}

// Only postpone a single stored nullable leaf. The normal probe still
// evaluates the complete join key, so independently necessary column
// predicates can safely be broader than the set of composite keys.
func (e *executor) outerLeafDemandIndex(ctx context.Context, shape *starShape, jp *joinPlan, ways []snowflakeSideways) int {
	if os.Getenv("REDIS_ARROW_OUTER_LEAF_DEMAND") != "1" {
		return -1
	}
	recordOuterLeafAdmission(ctx, outerLeafShapeChecked)
	if !shape.snowflake {
		return -1
	}
	recordOuterLeafAdmission(ctx, outerLeafSnowflakeShape)
	if !e.arrowFilterAvailable(ctx) {
		return -1
	}
	recordOuterLeafAdmission(ctx, outerLeafNativeFilter)
	if shape.outerCount() != 1 {
		return -1
	}
	recordOuterLeafAdmission(ctx, outerLeafSingleNullable)
	if len(shape.crossKeys) != 0 || len(ways) != 0 {
		return -1
	}
	recordOuterLeafAdmission(ctx, outerLeafNoSideways)
	if shape.residual != nil {
		return -1
	}
	recordOuterLeafAdmission(ctx, outerLeafNoResidual)
	fact := jp.items[shape.fact]
	if !e.publishedJoinSource(ctx, fact.base) || !e.ramFactDemand(fact.view()) || len(fact.base.snapshotSegments()) != 1 ||
		!snowflakePurePredicate(andAll(shape.filters[shape.fact]), fact.view().types()) {
		return -1
	}
	recordOuterLeafAdmission(ctx, outerLeafFactSource)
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
	recordOuterLeafAdmission(ctx, outerLeafFactTypes)
	outer := -1
	for i, dim := range shape.dims {
		it := jp.items[dim.item]
		if dim.branch != nil || !e.publishedJoinSource(ctx, it.base) {
			recordOuterLeafAdmission(ctx, outerLeafDimensionSourceRefused)
			return -1
		}
		types := it.view().types()
		if slices.ContainsFunc(shape.filters[dim.item], func(expr Expr) bool {
			if snowflakePurePredicate(expr, types) {
				return false
			}
			if slices.Contains(it.pushed, expr) && e.outerLeafProveDatePredicate(ctx, expr, types) {
				recordOuterLeafAdmission(ctx, outerLeafDimensionDateCastProved)
				return false
			}
			recordOuterLeafAdmission(ctx, outerLeafDimensionPredicateRefused)
			walkExpr(expr, func(x Expr) {
				if c, ok := x.(*Cast); ok && c.T.Kind == KindDate {
					recordOuterLeafAdmission(ctx, outerLeafDimensionDateCast)
				}
			})
			return true
		}) {
			return -1
		}
		if !dim.outer {
			continue
		}
		if it.base.SnapshotRows == nil || *it.base.SnapshotRows < 2048 || len(it.base.snapshotSegments()) != 1 ||
			len(dim.dimCols) != 2 || len(dim.factCols) != 2 || len(shape.filters[dim.item]) != 0 {
			recordOuterLeafAdmission(ctx, outerLeafCompositeBuildRefused)
			return -1
		}
		outer = i
	}
	return outer
}

// These dimension predicates were already pushed by the ordinary binder.
// Prove that their DATE comparisons are total using a private copy. The
// original filter and all of its normal scan and error behavior stay in use.
func (e *executor) outerLeafProveDatePredicate(ctx context.Context, expr Expr, types map[string]ColType) bool {
	if snowflakePurePredicate(expr, types) {
		return true
	}
	switch x := expr.(type) {
	case *Unary:
		return x.Op == "NOT" && e.outerLeafProveDatePredicate(ctx, x.X, types)
	case *Binary:
		if x.Op == "AND" || x.Op == "OR" {
			return e.outerLeafProveDatePredicate(ctx, x.L, types) && e.outerLeafProveDatePredicate(ctx, x.R, types)
		}
		ref, _, operand, ok := comparison(x)
		if !ok || types[ref.Name] != typeDate {
			return false
		}
		if _, ok := arrowComputeColumn(ref); !ok {
			return false
		}
		cast, ok := operand.(*Cast)
		if !ok || cast.T != typeDate || cast.OnError != nil {
			return false
		}
		lit, ok := cast.X.(*Literal)
		if !ok || lit.V.Null || lit.V.T != typeString || !outerLeafISODay(lit.V.S) {
			return false
		}
		value, err := e.newEnv(ctx, types, nil).eval(cast)
		if err != nil || value.Null || value.T != typeDate {
			return false
		}
		proof := *x
		if x.L == ref {
			proof.R = &Literal{V: value}
		} else {
			proof.L = &Literal{V: value}
		}
		return snowflakePurePredicate(&proof, types)
	}
	return false
}

// Only the fixed calendar spelling is eligible. Date aliases such as today
// depend on the statement clock and are outside this proof.
func outerLeafISODay(s string) bool {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return false
	}
	for i := range len(s) {
		if i != 4 && i != 7 && (s[i] < '0' || s[i] > '9') {
			return false
		}
	}
	return true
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
	recordOuterLeafAdmission(ctx, outerLeafKeyDemand)
	local.filters[shape.fact] = append(local.filters[shape.fact], demand)
	wp, err := e.planWhere(ctx, andAll(local.filters[shape.fact]), fv, params)
	if err != nil || !wp.starRange || wp.none || wp.keys != nil || wp.query == "" || wp.query == "*" {
		return nil, nil, cancelled(ctx)
	}
	recordOuterLeafAdmission(ctx, outerLeafFactSearch)
	// The index count is only an admission check. The callback below is
	// still bounded and the ordinary scan remains the authority.
	rows, err := e.store.countSnapshotCandidates(ctx, fv, wp.query)
	if err == nil {
		recordOuterLeafAdmission(ctx, outerLeafFactCounted)
		if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
			m.outerLeafObservedFactCandidates.Add(rows)
		}
	}
	if err != nil || rows > outerLeafFactRows {
		return nil, nil, cancelled(ctx)
	}
	recordOuterLeafAdmission(ctx, outerLeafFactCountBound)
	factNeed := map[string]bool{}
	for _, c := range fv.Columns {
		if shape.need[c.Name] {
			factNeed[c.Name] = true
		}
	}
	factCtx := e.arrowFactFilters(ctx, &local, fv)
	facts := make([]map[string]Value, 0, int(rows))
	req := scanRequest{meta: fv, where: wp, need: factNeed, rowPool: &scanRowPool{}}
	// Key unions still require the full residual. The ordinary row reader
	// supports them even when the positional predicate exceeds its AST cap.
	err = e.scanPages(factCtx, req, params, func(page []map[string]Value) error {
		if len(page) > outerLeafFactRows-len(facts) {
			recordOuterLeafAdmission(ctx, outerLeafBufferedFactCapHit)
			return errOuterLeafFactCap
		}
		for _, row := range page {
			facts = append(facts, maps.Clone(row))
		}
		return nil
	})
	if errors.Is(err, errOuterLeafFactCap) {
		return nil, nil, cancelled(ctx)
	}
	if err != nil || len(facts) == 0 {
		return nil, nil, err
	}
	recordOuterLeafAdmission(ctx, outerLeafFactBuffered)
	terms := outerLeafDemandTerms(fv, lv, dim, facts)
	if len(terms) != 2 {
		return nil, nil, nil
	}
	recordOuterLeafAdmission(ctx, outerLeafBuildTerms)
	// Use the existing pinned Search candidate and authoritative row fetch.
	// A published single generation has the same exact directory as an
	// overlay. Only this private request needs the overlay selection.
	published := *lv
	published.SnapshotOverlay = true
	if !e.snapshotIndexable(ctx, &published) ||
		e.store.paginationCaps(ctx, snapshotSourceIndex(ctx, &published))[0] <= 0 {
		return nil, nil, cancelled(ctx)
	}
	recordOuterLeafAdmission(ctx, outerLeafBuildSearch)
	wp, err = e.planWhere(ctx, andAll(terms), &published, params)
	if err != nil || wp.none || wp.keys != nil || wp.query == "" || wp.query == "*" {
		return nil, nil, cancelled(ctx)
	}
	recordOuterLeafAdmission(ctx, outerLeafBuildQuery)
	rows, err = e.store.countSnapshotCandidates(ctx, &published, wp.query)
	if err == nil {
		recordOuterLeafAdmission(ctx, outerLeafBuildCounted)
		if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
			m.outerLeafObservedBuildCandidates.Add(rows)
		}
	}
	if err != nil || rows > outerLeafCandidateRows {
		return nil, nil, cancelled(ctx)
	}
	recordOuterLeafAdmission(ctx, outerLeafBuildCountBound)
	leafNeed := map[string]bool{}
	for _, c := range lv.Columns {
		if shape.need[c.Name] {
			leafNeed[c.Name] = true
		}
	}
	return facts, &scanRequest{meta: &published, where: wp, need: leafNeed, rowPool: &scanRowPool{}}, nil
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
