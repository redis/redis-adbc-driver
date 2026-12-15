// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"maps"
)

const projectedExistsDemandOption = "REDIS_ARROW_PROJECTED_EXISTS_INPUT_DEMAND"

type joinedExistsDemandKey struct{}

type joinedExistsDemand struct {
	column string
	keys   map[int64]struct{}
}

type joinedExistsScanFilter struct {
	prefix, column string
	predicate      arrowHashPredicate
}

// Every row that passes the Boolean expression must have a key in the
// resulting set. A negated witness cannot yield a finite demand on its own.
func (e *executor) necessaryJoinedExistsKeys(ctx context.Context, expr Expr, types map[string]ColType) (joinedExistsDemand, bool) {
	if !containsSubquery(expr) {
		return joinedExistsDemand{}, snowflakePurePredicate(expr, types)
	}
	switch x := expr.(type) {
	case *Subquery:
		if x.Kind == SubqueryExists && x.semi != nil {
			state := e.semiJoinState(ctx, x)
			if !state.built && !state.failed {
				e.buildProjectedJoinedSemiKeys(ctx, x, state)
			}
			if state.joinedKeys != nil {
				if x.Not {
					return joinedExistsDemand{}, true
				}
				return joinedExistsDemand{x.semi.outer[0].name, state.joinedKeys}, true
			}
		}
	case *Unary:
		if x.Op == "NOT" {
			_, safe := e.necessaryJoinedExistsKeys(ctx, x.X, types)
			return joinedExistsDemand{}, safe
		}
	case *Binary:
		if x.Op == "AND" || x.Op == "OR" {
			left, leftSafe := e.necessaryJoinedExistsKeys(ctx, x.L, types)
			right, rightSafe := e.necessaryJoinedExistsKeys(ctx, x.R, types)
			return combineJoinedExistsDemands(x.Op, left, right), leftSafe && rightSafe
		}
	}
	return joinedExistsDemand{}, false
}

func combineJoinedExistsDemands(op string, left, right joinedExistsDemand) joinedExistsDemand {
	if op == "AND" && (left.keys == nil || right.keys == nil || left.column != right.column) {
		if left.keys == nil || right.keys != nil && len(right.keys) < len(left.keys) {
			return right
		}
		return left
	}
	if left.keys == nil || right.keys == nil || left.column != right.column {
		return joinedExistsDemand{}
	}
	keys := make(map[int64]struct{}, len(left.keys))
	if op == "OR" {
		maps.Copy(keys, left.keys)
		maps.Copy(keys, right.keys)
	} else {
		for key := range left.keys {
			if _, present := right.keys[key]; present {
				keys[key] = struct{}{}
			}
		}
	}
	return joinedExistsDemand{left.column, keys}
}

func (e *executor) withProjectedJoinedExistsDemand(ctx context.Context, meta *tableMeta, residual Expr) context.Context {
	if !arrowProfileOptimization(ctx, projectedExistsDemandOption) || !e.arrowFilterAvailable(ctx) || !containsSubquery(residual) {
		return ctx
	}
	probes := semiProbeSubqueries(residual)
	if len(probes) == 0 || len(probes) > 8 || len(meta.join.merged) != 0 {
		return ctx
	}
	types := meta.types()
	for _, item := range meta.join.items {
		if item.kind != "" && item.kind != "INNER" && item.kind != "CROSS" || item.nullable || item.isolated ||
			item.lateral != nil || !snowflakePurePredicate(item.on, types) || !e.scalarCohortSource(ctx, item.base) {
			return ctx
		}
	}
	demand, safe := e.necessaryJoinedExistsKeys(ctx, residual, types)
	if !safe || len(demand.keys) == 0 || len(demand.keys) > arrowBitmapMaxKeys {
		return ctx
	}
	keys := make([]int64, 0, len(demand.keys))
	for key := range demand.keys {
		keys = append(keys, key)
	}
	test := arrowRuntimeIntegerMembership(keys, e.store.client.(*directRedisClient).hashFilterBitmap)
	if test.Op == "" {
		return ctx
	}
	for _, item := range meta.join.items {
		if column, ok := arrowIntegerField(item.view(), demand.column); ok {
			return context.WithValue(ctx, joinedExistsDemandKey{}, joinedExistsScanFilter{
				item.base.prefix(), demand.column, arrowHashPredicate{fields: []string{column.field()}, test: test},
			})
		}
	}
	return ctx
}
