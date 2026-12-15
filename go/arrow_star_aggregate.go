// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"
)

const arrowSegmentJoinFanout = 64
const arrowStarMaxKeyColumns = 2

type arrowStarLookup struct {
	Key       int                 `json:"key"`
	Outputs   []int               `json:"outputs"`
	Rows      map[int64][]*string `json:"rows,omitempty"`
	Matches   *[]arrowStarMatches `json:"matches,omitempty"`
	SecondKey *int                `json:"second_key,omitempty"`
	Left      bool                `json:"left,omitempty"`
}

type arrowStarMatches struct {
	Key  [2]int64    `json:"key"`
	Rows [][]*string `json:"rows"`
}

func bindArrowStarLookup(binding *arrowFixedBinding, names *tableMeta, jp *joinPlan, dim starDimension, expanded bool) (arrowStarLookup, int, bool) {
	var lookup arrowStarLookup
	nkeys := len(dim.factCols)
	if dim.rows == nil || !dim.outer && dim.rows.keys() == 0 || dim.rows.live > arrowFilterKeys ||
		nkeys == 0 || nkeys > arrowStarMaxKeyColumns || !expanded && (dim.outer || nkeys != 1) ||
		nkeys == 1 && dim.rows.keys() != len(dim.rows.ints) ||
		nkeys == 2 && dim.rows.keys() != len(dim.rows.pairs) {
		return lookup, 0, false
	}
	c, ok := arrowIntegerField(names, dim.factCols[0])
	if !ok {
		return lookup, 0, false
	}
	lookup = arrowStarLookup{Key: binding.slot(c), Outputs: []int{}, Left: dim.outer}
	if nkeys == 2 {
		c, ok := arrowIntegerField(names, dim.factCols[1])
		if !ok || c.Name == dim.factCols[0] {
			return lookup, 0, false
		}
		second := binding.slot(c)
		lookup.SecondKey = &second
	}
	items := dim.branchItems
	if len(items) == 0 {
		items = []int{dim.item}
	}
	for slot, field := range binding.fields {
		for _, item := range items {
			if strings.HasPrefix(field, jp.items[item].prefix) {
				lookup.Outputs = append(lookup.Outputs, slot)
				break
			}
		}
	}
	rowAt := func(row int32) ([]*string, bool) {
		values := make([]*string, len(lookup.Outputs))
		for j, i := range lookup.Outputs {
			col := dim.rows.column(binding.fields[i])
			if col == nil {
				// A NULL-only column can be absent from the prepared store.
				// Once any live rows are present their output schema still
				// defines this slot.
				continue
			}
			if v, ok := col.value(int(row)); ok && !v.Null {
				s := encodeStored(v)
				if !utf8.ValidString(s) {
					return nil, false
				}
				values[j] = &s
			}
		}
		return values, true
	}
	// The legacy shape remains compact when every key has exactly one match.
	multiple := dim.rows.live != dim.rows.keys()
	if !dim.outer && nkeys == 1 && !multiple {
		lookup.Rows = make(map[int64][]*string, dim.rows.keys())
		for k, chain := range dim.rows.ints {
			row, ok := rowAt(chain.head)
			if !ok {
				return lookup, 0, false
			}
			lookup.Rows[k] = row
		}
		return lookup, 1, true
	}
	if !expanded {
		return lookup, 0, false
	}
	matches := make([]arrowStarMatches, 0, dim.rows.keys())
	fanout := 1
	add := func(key [2]int64, head int32) bool {
		entry := arrowStarMatches{Key: key}
		for row := head; row >= 0; row = dim.rows.next[row] {
			values, ok := rowAt(row)
			if !ok || len(entry.Rows) == arrowSegmentJoinFanout {
				return false
			}
			entry.Rows = append(entry.Rows, values)
		}
		fanout = max(fanout, len(entry.Rows))
		matches = append(matches, entry)
		return true
	}
	for k, chain := range dim.rows.ints {
		if !add([2]int64{k, 0}, chain.head) {
			return lookup, 0, false
		}
	}
	for k, chain := range dim.rows.pairs {
		if !add(k, chain.head) {
			return lookup, 0, false
		}
	}
	lookup.Matches = &matches
	return lookup, fanout, true
}

func (e *executor) arrowStarAggregate(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value, windowRows *[][]Value) ([]aggGroup, bool, error) {
	if groups, used, err := e.arrowJoinedUnionAggregate(ctx, plan, wp, aggs, params); used || err != nil {
		return groups, used, err
	}
	if groups, used, err := e.arrowJoinedUnionFourSums(ctx, plan, wp, aggs, params); used || err != nil {
		return groups, used, err
	}
	if groups, used, err := e.arrowCheckedThirdJoinAggregate(ctx, plan, wp, aggs, params); used || err != nil {
		return groups, used, err
	}
	if groups, used, err := e.arrowIntegerRangeGroupedJoin(ctx, plan, wp, aggs, params); used || err != nil {
		return groups, used, err
	}
	// Keep one DATE subquery evaluation for either experimental route.
	lowered := wp
	if !wp.none && wp.keys == nil && e.managedSegmentStarAvailable(ctx) &&
		arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_STAR_JOIN") {
		where := arrowWherePredicate(wp)
		if predicate := e.lowerArrowDateMembership(ctx, plan.meta, where, params); predicate != where {
			lowered.original, lowered.residual = nil, predicate
		}
	}
	nativeWhere := wp
	if arrowNativeDateMembershipEnabled(ctx) {
		nativeWhere = lowered
	}
	if groups, used, err := e.arrowSegmentTableJoinGroups(ctx, plan, nativeWhere, aggs, params, nil, windowRows, nil, nil); used || err != nil {
		return groups, used, err
	}
	if groups, used, err := e.arrowOuterFactFixedSums(ctx, plan, wp, aggs, params); used || err != nil {
		return groups, used, err
	}
	if groups, used, err := e.arrowDisjointGroupBranches(ctx, plan, wp, aggs, params); used || err != nil {
		return groups, used, err
	}
	if groups, used, err := e.arrowGroupedSumPivot(ctx, plan, wp, aggs, params); used || err != nil {
		return groups, used, err
	}
	if groups, used, err := e.arrowSingletonCrossGroupedJoin(ctx, plan, wp, aggs, params); used || err != nil {
		return groups, used, err
	}
	return e.arrowPreparedStarAggregate(ctx, plan, lowered, aggs, params, false)
}

// Bind before streamJoinPrepared performs any dimension reads.
func bindPreparedStarAggregate(plan *selectPlan, residual Expr, aggs []*Func, env *evalEnv, advanced bool) (arrowFixedBinding, bool) {
	// New DISTINCT admission must not load dimensions only to discover that
	// the fact callback cannot encode an unlowered membership/subquery.
	// Existing compact anti consumers handle these shapes later.
	if slices.ContainsFunc(aggs, func(f *Func) bool { return f.Distinct }) && containsSubquery(residual) {
		return arrowFixedBinding{}, false
	}
	return bindArrowFixedPlan(plan, wherePlan{}, aggs, env, advanced, false)
}

func (e *executor) arrowPreparedStarAggregate(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value, segmentOnly bool) ([]aggGroup, bool, error) {
	if wp.none || len(plan.outerAggs) != 0 || len(aggs) == 0 || plan.meta.join == nil {
		return nil, false, nil
	}
	allowHash := !segmentOnly && e.arrowFilterAvailable(ctx) && e.store.client.(*directRedisClient).hashAggregateBulk
	allowSegment := e.managedSegmentStarAvailable(ctx) && arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_STAR_JOIN")
	if segmentOnly {
		allowSegment = e.segmentCTEEnabled(ctx)
	}
	jp := plan.meta.join
	allowSegment = allowSegment && slices.ContainsFunc(jp.items, func(item *joinItem) bool {
		return item.base.SnapshotArrow != nil
	})
	if !allowHash && !allowSegment {
		return nil, false, nil
	}
	// The prepared shape proves each dimension can be probed independently.
	// Compound keys and duplicate matches need the segment join protocol.
	residual := arrowWherePredicate(wp)
	types := plan.meta.types()
	env := e.newEnv(ctx, types, params)
	allowAdvanced := !segmentOnly && allowSegment && e.advancedSegmentStarAvailable()
	binding, ok := bindPreparedStarAggregate(plan, residual, aggs, env, allowAdvanced)
	if !ok {
		return nil, false, nil
	}
	for _, c := range binding.groups {
		if c.Type.Fixed {
			return nil, false, nil
		}
	}
	need := make(map[string]bool, len(binding.fields))
	for _, field := range binding.fields {
		need[field] = true
	}
	var groups []aggGroup
	var segmentEnv *evalEnv
	if allowSegment {
		segmentEnv = env
	}
	handled, err := e.streamJoinPrepared(ctx, jp, need, residual, params, true, nil, nil, segmentEnv, !allowHash,
		func(shape *starShape, factPredicate Expr) (bool, error) {
			fact := jp.items[shape.fact].view()
			expanded := allowAdvanced && fact.SnapshotArrow != nil && len(shape.segmentMembership) == 0
			if !expanded && (shape.hasOuter() || shape.residual != nil) ||
				!managedRowIDTable(fact) || snapshotOwns(ctx, fact.prefix()) ||
				len(fact.PendingCleanup) != 0 || len(shape.dims) > 8 {
				return false, nil
			}
			for _, seg := range fact.snapshotSegments() {
				if snapshotOwns(ctx, seg.Prefix) {
					return false, nil
				}
			}
			// Bind fact predicates by their qualified names; translate to
			// stored field names only after the complete plan is assembled.
			names := *fact
			names.Columns = slices.Clone(names.Columns)
			for i := range names.Columns {
				names.Columns[i].Field = names.Columns[i].Name
			}
			if !binding.filter(factPredicate, &names, env) {
				return false, nil
			}
			comparisons, ok := bindSegmentStarComparisons(shape.residual, &binding, plan.meta, types)
			if !ok {
				return false, nil
			}
			lookups := make([]arrowStarLookup, 0, len(shape.dims))
			membershipUsed := make([]bool, len(shape.segmentMembership))
			fanout := 1
			segmentRequired := binding.usesCase || shape.snowflake || len(comparisons) != 0
			for _, dim := range shape.dims {
				lookup, maxMatches, ok := bindArrowStarLookup(&binding, &names, jp, dim, expanded)
				if !ok || fanout*maxMatches > arrowSegmentJoinFanout {
					return false, nil
				}
				fanout *= maxMatches
				if lookup.Matches != nil {
					segmentRequired = true
				}
				if err := e.filterSegmentStarLookup(ctx, shape.segmentMembership, membershipUsed, env,
					dim.factCols[0], dim.dimCols[0], lookup.Rows); err != nil {
					return false, err
				}
				lookups = append(lookups, lookup)
			}
			for _, used := range membershipUsed {
				if !used {
					return false, nil
				}
			}
			encoded, err := json.Marshal(lookups)
			if err != nil || len(encoded) > arrowHashScanRequestBytes/5 || len(binding.fields) > 32 {
				return false, nil
			}
			for i, name := range binding.fields {
				if c, ok := fact.column(name); ok && c.MissingThrough == 0 {
					binding.fields[i] = c.field()
				} else if strings.HasPrefix(name, jp.items[shape.fact].prefix) {
					return false, nil
				} else {
					// The module fills these positions from dimension values.
					binding.fields[i] = rowIDField
				}
			}
			localWhere, err := e.planWhere(ctx, andAll(shape.filters[shape.fact]), fact, params)
			if err != nil || localWhere.keys != nil || localWhere.none {
				return false, err
			}
			if allowSegment {
				if result, used, err := e.managedSegmentStar(ctx, fact, binding, lookups, comparisons, aggs, types, env, fanout); used || err != nil {
					groups = result
					return used, err
				}
			}
			if !allowHash || segmentRequired || len(shape.segmentMembership) != 0 {
				return false, nil
			}
			fact.SnapshotOverlay = true
			localWhere.original, localWhere.residual = nil, nil
			iter, err := e.openScan(ctx, scanRequest{meta: fact, where: localWhere}, params)
			if err != nil {
				return true, err
			}
			defer iter.close(ctx)
			spec := arrowComputePlan{Aggregate: &binding.spec, Lookups: lookups, bulk: true}
			var used bool
			groups, used, err = e.computeArrowFixedGroups(ctx, iter, binding, aggs, types, env, spec)
			return used, err
		})
	return groups, handled, err
}
