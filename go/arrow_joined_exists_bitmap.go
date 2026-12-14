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
	joinedExistsBuildBitmapOption    = "REDIS_ARROW_JOINED_EXISTS_BUILD_BITMAP"
	joinedExistsBitmapCountsOption   = "REDIS_ARROW_JOINED_EXISTS_BUILD_BITMAP_COUNTS"
	joinedExistsNativeFirstOption    = "REDIS_ARROW_JOINED_EXISTS_NATIVE_BEFORE_SIZING"
	arrowTableJoinBuildBitmapCommand = "ARROW.SEGMENT.TABLEJOIN.PLAN.V16"
	arrowTableJoinBuildBitmapBytes   = 2048
)

type arrowBuildBitmap struct {
	Field int    `json:"field"`
	Base  int64  `json:"base"`
	Bits  []byte `json:"bits"` // encoding/json uses standard padded Base64
}

type joinedExistsBuildBitmapKey struct{}

type joinedExistsBuildBitmap struct {
	native              *selectPlan
	order               [3]int
	key                 columnMeta
	field               string
	bitmap              arrowBuildBitmap
	keys                int
	excludeAlternatives bool
}

func joinedExistsBuildBitmapFor(ctx context.Context, plan *selectPlan) *joinedExistsBuildBitmap {
	candidate, _ := ctx.Value(joinedExistsBuildBitmapKey{}).(*joinedExistsBuildBitmap)
	if candidate != nil && candidate.native == plan {
		return candidate
	}
	return nil
}

func buildArrowBitmap(keys map[int64]struct{}) (arrowBuildBitmap, bool) {
	if len(keys) == 0 || len(keys) > arrowTableJoinBuildBitmapBytes*8 {
		return arrowBuildBitmap{}, false
	}
	var base, last int64
	first := true
	for key := range keys {
		if first {
			base, last, first = key, key, false
		} else {
			base, last = min(base, key), max(last, key)
		}
	}
	span := uint64(last) - uint64(base)
	if span >= arrowTableJoinBuildBitmapBytes*8 {
		return arrowBuildBitmap{}, false
	}
	mask := arrowBuildBitmap{Base: base, Bits: make([]byte, span/8+1)}
	for key := range keys {
		offset := uint64(key) - uint64(base)
		mask.Bits[offset/8] |= 1 << (offset % 8)
	}
	return mask, true
}

func projectedBitmapExists(expr Expr) (*Subquery, bool) {
	sq, ok := expr.(*Subquery)
	if !ok || sq.Kind != SubqueryExists || sq.Not || !sq.correlated || sq.semi == nil {
		return nil, false
	}
	semi := sq.semi
	if !semi.joined || len(semi.outer) != 1 || len(semi.types) != 1 || len(semi.resid) != 0 ||
		semi.outer[0].up != 0 || !semi.types[0].Kind.isInteger() {
		return nil, false
	}
	return sq, true
}

// Only this complete Boolean formula is replaced. A necessary demand from
// the generic projected-EXISTS scan cannot replace an original residual.
func joinedExistsBitmapTerms(where Expr) ([3]*Subquery, []Expr, bool) {
	var leaves [3]*Subquery
	var edges []Expr
	for _, term := range conjuncts(where, nil) {
		if sq, ok := projectedBitmapExists(term); ok {
			if leaves[0] != nil {
				return leaves, nil, false
			}
			leaves[0] = sq
			continue
		}
		if disjunction, ok := term.(*Binary); ok && disjunction.Op == "OR" && !disjunction.nested {
			if leaves[1] != nil {
				return leaves, nil, false
			}
			left, leftOK := projectedBitmapExists(disjunction.L)
			right, rightOK := projectedBitmapExists(disjunction.R)
			if !leftOK || !rightOK {
				return leaves, nil, false
			}
			leaves[1], leaves[2] = left, right
			continue
		}
		edges = append(edges, term)
	}
	return leaves, edges, len(edges) == 2 && leaves[0] != nil && leaves[1] != nil &&
		leaves[0] != leaves[1] && leaves[0] != leaves[2] && leaves[1] != leaves[2]
}

// For the COUNT-only shapes, keep the exact address IN predicate in the
// native plan. The five-group shape has two explicit NOT EXISTS conjuncts.
func joinedExistsBitmapCountTerms(plan *selectPlan, excludeAlternatives bool) ([3]*Subquery, []Expr, Expr, columnMeta, bool) {
	var leaves [3]*Subquery
	var remaining []Expr
	var addressFilter Expr
	var addressColumn columnMeta
	alternatives := 0
	for _, term := range conjuncts(plan.sel.Where, nil) {
		if col, filter, ok := bindArrowMultiJoinText(plan.meta, term, true); ok && filter.Op == "in" {
			wantLiterals := 5
			if excludeAlternatives {
				wantLiterals = 3
			}
			if addressFilter != nil || len(filter.Values) != wantLiterals {
				return leaves, nil, nil, columnMeta{}, false
			}
			addressFilter, addressColumn = term, col
			continue
		}
		if excludeAlternatives {
			if sq, ok := projectedBitmapExists(term); ok {
				if leaves[0] != nil {
					return leaves, nil, nil, columnMeta{}, false
				}
				leaves[0] = sq
				continue
			}
			if negated, ok := term.(*Unary); ok && negated.Op == "NOT" {
				sq, exact := projectedBitmapExists(negated.X)
				if !exact || alternatives == 2 {
					return leaves, nil, nil, columnMeta{}, false
				}
				alternatives++
				leaves[alternatives] = sq
				continue
			}
		}
		remaining = append(remaining, term)
	}
	if addressFilter == nil {
		return leaves, nil, nil, columnMeta{}, false
	}
	if !excludeAlternatives {
		leaves, edges, ok := joinedExistsBitmapTerms(andAll(remaining))
		return leaves, edges, addressFilter, addressColumn, ok
	}
	return leaves, remaining, addressFilter, addressColumn, alternatives == 2 && len(remaining) == 2 &&
		leaves[0] != nil && leaves[0] != leaves[1] && leaves[0] != leaves[2] && leaves[1] != leaves[2]
}

func joinedExistsBitmapOwner(views [3]*tableMeta, name string) (int, columnMeta, bool) {
	index := -1
	var result columnMeta
	for i, view := range views {
		if col, found := view.column(name); found {
			if index >= 0 {
				return -1, columnMeta{}, false
			}
			index, result = i, col
		}
	}
	return index, result, index >= 0
}

func joinedExistsBitmapProjection(view *tableMeta, col columnMeta) bool {
	if col.MissingThrough != 0 || col.Encoding != "" || col.Type.Alias != "" || view.SnapshotArrow == nil {
		return false
	}
	if col.Type.Kind.isInteger() {
		scale, projected := view.SnapshotArrow.columnScale(col.field())
		return projected && scale == 0
	}
	return plainScanText(col.Type) && view.SnapshotArrow.Strings[col.field()]
}

func bindJoinedExistsBuildBitmap(plan *selectPlan, aggs []*Func, countShapes bool) (*joinedExistsBuildBitmap, [3]*Subquery, bool) {
	joins := plan.meta.join
	groupCount := len(plan.sel.GroupBy)
	countOnly := countShapes && (groupCount == 5 || groupCount == 8)
	excludeAlternatives := countOnly && groupCount == 5
	var leaves [3]*Subquery
	var terms []Expr
	var addressFilter Expr
	var addressColumn columnMeta
	var ok bool
	if countOnly {
		leaves, terms, addressFilter, addressColumn, ok = joinedExistsBitmapCountTerms(plan, excludeAlternatives)
	} else {
		leaves, terms, ok = joinedExistsBitmapTerms(plan.sel.Where)
	}
	if !ok || len(joins.items) != 3 || len(joins.merged) != 0 || len(joins.unseen) != 0 ||
		(groupCount != 6 && !countOnly) || plan.grouping != nil || plan.having != nil || plan.windowed() ||
		len(plan.outerAggs) != 0 || plan.distinct || len(aggs) == 0 {
		return nil, leaves, false
	}
	var views [3]*tableMeta
	for i, item := range joins.items {
		if (item.kind != "" && item.kind != "INNER" && item.kind != "CROSS") || item.on != nil ||
			item.nullable || item.isolated || item.natural || len(item.using) != 0 || len(item.scopeRels) != 0 || item.lateral != nil {
			return nil, leaves, false
		}
		for _, prior := range joins.items[:i] {
			if sameSemiTable(item.base, prior.base) {
				return nil, leaves, false
			}
		}
		views[i] = item.view()
	}

	ref := leaves[0].semi.outer[0]
	key, ok := arrowFixedColumn(plan.meta, &ColumnRef{Name: ref.name})
	customer, physical, owned := joinedExistsBitmapOwner(views, ref.name)
	if !ok || !owned || !key.Type.Kind.isInteger() || key.Type != physical.Type ||
		!joinedExistsBitmapProjection(views[customer], physical) {
		return nil, leaves, false
	}
	for _, leaf := range leaves {
		if leaf.semi.outer[0] != ref || leaf.semi.types[0] != key.Type {
			return nil, leaves, false
		}
	}
	var connected [3]bool
	for _, term := range terms {
		edge, ok := snowflakeEdgeOf(joins, term)
		if !ok {
			return nil, leaves, false
		}
		left, leftOK := views[edge.a].column(edge.aCol)
		right, rightOK := views[edge.b].column(edge.bCol)
		if !leftOK || !rightOK || !left.Type.Kind.isInteger() || left.Type != right.Type ||
			!joinedExistsBitmapProjection(views[edge.a], left) || !joinedExistsBitmapProjection(views[edge.b], right) {
			return nil, leaves, false
		}
		other := edge.a
		if edge.a == customer {
			other = edge.b
		} else if edge.b != customer {
			return nil, leaves, false
		}
		if other == customer || connected[other] {
			return nil, leaves, false
		}
		connected[other] = true
	}
	probe := -1
	var textGroups [3]int
	measure := make(map[string]bool, 3)
	groups := make(map[string]bool, groupCount)
	for _, expr := range plan.sel.GroupBy {
		col, ok := arrowFixedColumn(plan.meta, expr)
		if !ok || groups[col.Name] {
			return nil, leaves, false
		}
		groups[col.Name] = true
		owner, physical, found := joinedExistsBitmapOwner(views, col.Name)
		if !found || owner == customer || col.Type != physical.Type || !joinedExistsBitmapProjection(views[owner], physical) {
			return nil, leaves, false
		}
		if col.Type.Kind == KindString {
			textGroups[owner]++
		} else if probe < 0 || owner == probe {
			probe = owner
			measure[col.Name] = true
		} else {
			return nil, leaves, false
		}
	}
	if probe < 0 {
		return nil, leaves, false
	}
	address := 3 - customer - probe
	if countOnly {
		owner, physical, found := joinedExistsBitmapOwner(views, addressColumn.Name)
		if !found || owner != address || addressColumn.Type != physical.Type ||
			!joinedExistsBitmapProjection(views[address], physical) || textGroups[probe] != 4 ||
			textGroups[address] != 0 || len(measure) != groupCount-4 {
			return nil, leaves, false
		}
		terms = append(terms, addressFilter)
	} else if len(measure) != 3 || textGroups[probe] != 2 || textGroups[address] != 1 {
		return nil, leaves, false
	}
	for _, fn := range aggs {
		if fn.Filter != nil || fn.Distinct || len(fn.OrderBy) != 0 || fn.WithinGroup {
			return nil, leaves, false
		}
		switch fn.Name {
		case "COUNT":
			if !fn.Star || len(fn.Args) != 0 {
				return nil, leaves, false
			}
		case "MIN", "MAX", "AVG":
			if countOnly || fn.Star || len(fn.Args) != 1 {
				return nil, leaves, false
			}
			col, ok := arrowFixedColumn(plan.meta, fn.Args[0])
			if !ok || !measure[col.Name] {
				return nil, leaves, false
			}
		default:
			return nil, leaves, false
		}
	}

	native := joinedExistsBitmapNativePlan(plan, ref.name, terms, groups, aggs)
	if native == nil {
		return nil, leaves, false
	}
	return &joinedExistsBuildBitmap{native: native, order: [3]int{probe, customer, address},
		key: key, field: physical.field(), excludeAlternatives: excludeAlternatives}, leaves, true
}

// The original binder retains the customer key for the three correlated
// EXISTS expressions. The private plan can drop that need only when the
// replaced formula is its sole consumer. Keep the original plan available
// for the ordinary residual on a refusal.
func joinedExistsBitmapNativePlan(plan *selectPlan, key string, terms []Expr, groups map[string]bool, aggs []*Func) *selectPlan {
	for name := range plan.extraNeed {
		if name != key {
			return nil
		}
	}
	for _, item := range plan.items {
		if containsSubquery(item.expr) {
			return nil
		}
	}
	for _, order := range plan.order {
		if containsSubquery(order.expr) {
			return nil
		}
	}
	if containsSubquery(plan.sel.LimitExpr) || containsSubquery(plan.sel.OffsetExpr) {
		return nil
	}
	native, selectCopy := *plan, *plan.sel
	selectCopy.Where = andAll(terms)
	native.sel = &selectCopy
	native.extraNeed = nil // The guard proves that the consumed key is the only possible entry.
	for name := range aggregateRepresentativeNeed(&native, aggs) {
		if !groups[name] {
			return nil
		}
	}
	return &native
}

func (e *executor) arrowJoinedExistsBuildBitmap(ctx context.Context, plan *selectPlan, wp wherePlan,
	aggs []*Func, params []Value,
) ([]aggGroup, bool, error) {
	if os.Getenv(joinedExistsBuildBitmapOption) != "1" || os.Getenv(projectedExistsDemandOption) != "1" ||
		len(params) != 0 || wp.none || wp.keys != nil || plan.meta.join == nil ||
		!e.managedSegmentStarAvailable(ctx) || e.store.restrictedReader || e.outer != nil {
		return nil, false, nil
	}
	direct := e.store.client.(*directRedisClient)
	scope := snapshotOf(ctx)
	if !direct.segmentJoinBuildBitmap || scope == nil || scope.store != e.store || scope.pin == nil ||
		scope.pin.reader || scope.pin.shared != nil || scope.pin.root != scope.id {
		return nil, false, nil
	}
	for _, item := range plan.meta.join.items {
		m := item.base
		if !e.scalarCohortSource(ctx, m) || m.SnapshotOverlay || len(m.SnapshotSegments) != 0 ||
			m.SnapshotArrow == nil || m.SnapshotArrow.Data != snapshotDataID(m.prefix()) {
			return nil, false, nil
		}
	}
	candidate, leaves, ok := bindJoinedExistsBuildBitmap(plan, aggs, os.Getenv(joinedExistsBitmapCountsOption) == "1")
	if !ok {
		return nil, false, nil
	}
	pin := scope.pin
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	phases := observeJoinedExistsWitnesses(metrics)
	var sets [3]map[int64]struct{}
	for i, leaf := range leaves {
		leafCtx := ctx
		if phases != nil {
			leafCtx = context.WithValue(ctx, joinedExistsWitnessTraceKey{}, &joinedExistsWitnessTrace{phase: &phases[i]})
		}
		state := e.joinedExistsBitmapWitness(leafCtx, leaf, scope, pin)
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		sets[i] = exactJoinedExistsBitmapSet(state, scope, pin)
		if sets[i] == nil {
			return nil, false, nil
		}
	}
	keys := selectJoinedExistsBitmapKeys(sets, candidate.excludeAlternatives)
	if err := cancelled(ctx); err != nil {
		return nil, true, err
	}
	if scope.pin != pin {
		return nil, false, nil
	}
	candidate.bitmap, ok = buildArrowBitmap(keys)
	if !ok {
		return nil, false, nil
	}
	candidate.keys = len(keys)
	groups, used, err := e.arrowSegmentTableJoin(context.WithValue(ctx, joinedExistsBuildBitmapKey{}, candidate),
		candidate.native, wherePlan{residual: candidate.native.sel.Where}, aggs, nil)
	if errors.Is(err, errArrowFixedBudget) {
		return nil, false, nil
	}
	if used && err == nil {
		phases.publish(metrics)
		if metrics != nil {
			metrics.managedTableJoinBuildBitmapPlans.Add(1)
			metrics.managedTableJoinBuildBitmapKeys.Add(int64(candidate.keys))
			metrics.managedTableJoinBuildBitmapBytes.Add(int64(len(candidate.bitmap.Bits)))
		}
	}
	return groups, used, err
}

// A complete native witness does not use the advice for choosing an ordinary
// semi-join strategy. Publish only a complete set under the same snapshot.
func (e *executor) joinedExistsBitmapWitness(ctx context.Context, leaf *Subquery, scope *snapshotScope, pin *snapshotPin) *semiResult {
	if os.Getenv(joinedExistsNativeFirstOption) == "1" {
		e.ensureCache()
		if e.cache.semi[leaf] == nil {
			candidate := &semiResult{}
			if trace, _ := ctx.Value(joinedExistsWitnessTraceKey{}).(*joinedExistsWitnessTrace); trace != nil {
				trace.candidate = candidate
			}
			if e.buildProjectedJoinedSemiKeys(ctx, leaf, candidate) && scope.pin == pin &&
				exactJoinedExistsBitmapSet(candidate, scope, pin) != nil {
				e.cache.semi[leaf] = candidate
				if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
					m.joinedExistsNativeBeforeSizing.Add(1)
				}
				return candidate
			}
			if cancelled(ctx) != nil {
				return candidate
			}
			if candidate.projectedAttempted {
				// Keep the ordinary sizing and residual path available without
				// repeating an already declined projected build.
				state := e.semiJoinState(ctx, leaf)
				state.projectedAttempted = true
				return state
			}
		}
	}
	state := e.semiJoinState(ctx, leaf)
	if !state.built && !state.failed {
		e.buildProjectedJoinedSemiKeys(ctx, leaf, state)
	}
	return state
}

func exactJoinedExistsBitmapSet(state *semiResult, scope *snapshotScope, pin *snapshotPin) map[int64]struct{} {
	if !state.built || state.failed || state.projectedErr != nil ||
		state.joinedKeysScope != scope || state.joinedKeysPin != pin {
		return nil
	}
	return state.joinedKeys
}

func selectJoinedExistsBitmapKeys(sets [3]map[int64]struct{}, excludeAlternatives bool) map[int64]struct{} {
	keys := make(map[int64]struct{})
	for key := range sets[0] {
		_, second := sets[1][key]
		_, third := sets[2][key]
		hasAlternative := second || third
		if hasAlternative != excludeAlternatives {
			keys[key] = struct{}{}
		}
	}
	return keys
}

func applyJoinedExistsBuildBitmap(bound *arrowFixedBinding, program *arrowTableJoinProgram,
	candidate *joinedExistsBuildBitmap, choice arrowMultiJoinChoice,
) bool {
	if len(program.Dimensions) != 2 || !slices.Equal(choice.order, candidate.order[:]) ||
		slices.ContainsFunc(program.Dimensions, func(dim arrowMultiJoinDimension) bool { return dim.Left || dim.Anti }) {
		return false
	}
	slot := bound.slot(candidate.key)
	if slot == len(program.Fields) {
		if slot >= 32 {
			return false
		}
		program.Fields = append(program.Fields, arrowTableJoinField{Name: candidate.field, Relation: 1})
		program.Aggregate.Scales = bound.spec.Scales
	}
	if slot >= len(program.Fields) || slot >= len(program.Aggregate.Scales) {
		return false
	}
	field, scale := program.Fields[slot], program.Aggregate.Scales[slot]
	if field.Name != candidate.field || field.Relation != 1 || field.Build || field.TextCase != nil || scale == nil || *scale != 0 {
		return false
	}
	program.IntegerBitmap = &arrowBuildBitmap{Field: slot, Base: candidate.bitmap.Base, Bits: candidate.bitmap.Bits}
	return true
}
