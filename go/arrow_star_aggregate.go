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

type arrowStarLookup struct {
	Key     int                 `json:"key"`
	Outputs []int               `json:"outputs"`
	Rows    map[int64][]*string `json:"rows"`
}

func (e *executor) arrowStarAggregate(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	return e.arrowPreparedStarAggregate(ctx, plan, wp, aggs, params, false)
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
	if !allowHash && !allowSegment {
		return nil, false, nil
	}
	jp := plan.meta.join
	if !allowHash && !slices.ContainsFunc(jp.items, func(item *joinItem) bool {
		return item.base.SnapshotArrow != nil
	}) {
		return nil, false, nil
	}
	// Only pure star predicates enter the prepared path. Complex residuals,
	// nullable joins, and duplicate build keys use the normal evaluator.
	residual := arrowWherePredicate(wp)
	types := plan.meta.types()
	env := e.newEnv(ctx, types, params)
	binding, ok := bindArrowFixed(plan, wherePlan{}, aggs, env)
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
			if shape.hasOuter() || !managedRowIDTable(fact) || snapshotOwns(ctx, fact.prefix()) ||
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
			lookups := make([]arrowStarLookup, 0, len(shape.dims))
			membershipUsed := make([]bool, len(shape.segmentMembership))
			for _, dim := range shape.dims {
				if len(dim.factCols) != 1 || dim.rows == nil || dim.rows.keys() == 0 ||
					dim.rows.keys() != len(dim.rows.ints) || dim.rows.keys() > arrowFilterKeys {
					return false, nil
				}
				c, ok := arrowIntegerField(&names, dim.factCols[0])
				if !ok {
					return false, nil
				}
				lookup := arrowStarLookup{Key: binding.slot(c), Outputs: []int{}, Rows: make(map[int64][]*string, dim.rows.keys())}
				prefix := jp.items[dim.item].prefix
				for i, f := range binding.fields {
					if strings.HasPrefix(f, prefix) {
						lookup.Outputs = append(lookup.Outputs, i)
					}
				}
				for k, chain := range dim.rows.ints {
					if dim.rows.next[chain.head] != -1 {
						return false, nil
					}
					row := make([]*string, len(lookup.Outputs))
					for j, i := range lookup.Outputs {
						col := dim.rows.column(binding.fields[i])
						if col == nil {
							return false, nil
						}
						if v, ok := col.value(int(chain.head)); ok && !v.Null {
							s := encodeStored(v)
							if !utf8.ValidString(s) {
								return false, nil
							}
							row[j] = &s
						}
					}
					lookup.Rows[k] = row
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
				if result, used, err := e.managedSegmentStar(ctx, fact, binding, lookups, aggs, types, env); used || err != nil {
					groups = result
					return used, err
				}
			}
			if !allowHash || len(shape.segmentMembership) != 0 {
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
