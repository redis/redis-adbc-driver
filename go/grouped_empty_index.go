// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strconv"

	goredis "github.com/redis/go-redis/v9"
)

const groupedEmptyIndexOption = "REDIS_ARROW_EMPTY_INDEXED_GROUPED_SOURCE"

type groupedEmptyIndexKey struct {
	pin                  *snapshotPin
	client               goredis.UniversalClient
	index, prefix, query string
}

// Run after normal binding, including HAVING and its subqueries. An exact
// empty input has no ordinary groups, so none of their expressions run.
func (e *executor) groupedEmptyIndex(ctx context.Context, plan *selectPlan, wp wherePlan) (bool, error) {
	if os.Getenv(groupedEmptyIndexOption) != "1" || e.outer != nil ||
		e.store == nil || e.store.restrictedReader || e.store.flexEnabled() ||
		!managedSegmentReadsAllowed(ctx) || ctx.Value(arrowComputeKey{}) != nil ||
		!groupedEmptyIndexPredicate(plan, wp) {
		return false, nil
	}
	m := plan.meta
	if m.SnapshotOverlay || len(m.SnapshotSegments) != 0 || m.SnapshotArrow == nil ||
		m.SnapshotArrow.Data != snapshotDataID(m.prefix()) || !e.scalarCohortSource(ctx, m) {
		return false, nil
	}
	scope := snapshotOf(ctx)
	if scope.pin.reader || scope.pin.root != scope.id {
		return false, nil
	}
	client := e.store.redis(ctx)
	switch client.(type) {
	case *directRedisClient, *goredis.Client:
	default:
		return false, nil
	}
	if err := cancelled(ctx); err != nil {
		return false, err
	}
	// Normal binding checks that the committed physical index and directory
	// cover the pinned descriptor. Reuse that proof if already present.
	if err := e.store.validateSnapshotTable(ctx, m); err != nil {
		return false, err
	}
	e.ensureCache()
	key := groupedEmptyIndexKey{pin: scope.pin, client: client, index: m.index(), prefix: m.prefix(), query: wp.query}
	_, reused := e.cache.groupedEmptyIndexes[key]
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if !reused {
		if metrics != nil {
			metrics.groupedEmptyIndexProbes.Add(1)
		}
		rows, err := e.store.countMatches(ctx, key.index, key.query)
		if err != nil || rows != 0 {
			// An optional Search request can fail on a source that the
			// ordinary grouped reader can still read with its own grants.
			return false, cancelled(ctx)
		}
	}
	if err := scope.pin.valid(ctx); err != nil {
		return false, err
	}
	if !reused && len(e.cache.groupedEmptyIndexes) < 4 {
		if e.cache.groupedEmptyIndexes == nil {
			e.cache.groupedEmptyIndexes = make(map[groupedEmptyIndexKey]struct{})
		}
		e.cache.groupedEmptyIndexes[key] = struct{}{}
	}
	if metrics != nil {
		metrics.groupedEmptyIndexProofs.Add(1)
		if reused {
			metrics.groupedEmptyIndexHits.Add(1)
		}
	}
	return true, nil
}

func groupedEmptyIndexPredicate(plan *selectPlan, wp wherePlan) bool {
	sel, m := plan.sel, plan.meta
	if m == nil || sel.From == nil || len(sel.Joins) != 0 || len(sel.GroupBy) == 0 ||
		sel.GroupingSets != nil || plan.grouping != nil || plan.windowed() || plan.hasSetReturning() ||
		len(plan.outerAggs) != 0 || len(plan.extraNeed) != 0 || wp.none || wp.keys != nil || wp.residual != nil {
		return false
	}
	for _, expr := range sel.GroupBy {
		if _, ok := arrowFixedColumn(m, expr); !ok {
			return false
		}
	}
	equality, ok := sel.Where.(*Binary)
	if !ok || equality.Op != "=" {
		return false
	}
	column, value := equality.L, equality.R
	if _, literal := column.(*Literal); literal {
		column, value = value, column
	}
	field, ok := arrowFixedColumn(m, column)
	literal, direct := value.(*Literal)
	if !ok || !field.Indexed || !field.Type.Kind.isInteger() || field.Encoding != "" ||
		!simpleName(field.field()) || !direct || literal.Unknown || literal.V.Null || !literal.V.T.Kind.isInteger() ||
		literal.V.I <= -exactDoubleLimit || literal.V.I >= exactDoubleLimit {
		return false
	}
	key := strconv.FormatInt(literal.V.I, 10)
	return wp.query == "@"+field.field()+":["+key+" "+key+"]"
}
