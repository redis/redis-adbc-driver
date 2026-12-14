// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"
)

const nativePositiveBoundedSizingOption = "REDIS_ARROW_NATIVE_POSITIVE_BOUNDED_SIZING"

func (e *executor) canTryBoundedPositiveSizing(ctx context.Context, plan *selectPlan, params []Value) bool {
	return len(params) == 0 && plan.meta.join == nil && len(plan.sel.GroupBy) == 1 && e.outer == nil &&
		plan.having == nil && !plan.windowed() &&
		os.Getenv(nativePositiveBoundedSizingOption) == "1" && os.Getenv("REDIS_ARROW_NATIVE_POSITIVE_EXISTS") == "1" &&
		e.store != nil && !e.store.restrictedReader && managedSegmentReadsAllowed(ctx)
}

func (e *executor) tryBoundedPositiveSizing(ctx context.Context, plan *selectPlan, aggs []*Func) ([]aggGroup, bool, bool, error) {
	bound := e.bindGroupedProjectedExists(ctx, plan, aggs)
	if bound == nil || bound.witness.filter == nil || !e.store.client.(*directRedisClient).segmentPositiveJoin {
		return nil, false, false, nil
	}
	where := plan.sel.Where
	terms := conjuncts(where, nil)
	if len(terms) != 3 || terms[2] != bound.witness.sq ||
		!e.totalPositiveDateBounds(ctx, plan.meta, bound.bounds) {
		return nil, false, false, nil
	}

	sq := bound.witness.sq
	inner := sq.semi.plan
	meta := inner.meta
	if *meta.SnapshotRows <= semiJoinEagerRows || e.cache != nil && e.cache.semi[sq] != nil {
		return nil, false, false, nil
	}
	// The exact column-to-column witness is the only inner predicate.
	// Reuse the original Search planner to confirm it leaves the index
	// query unrestricted before replacing the advisory count with a floor.
	child := e.isolatedChild()
	wp, err := child.planWhere(ctx, inner.sel.Where, meta, nil)
	if err != nil || wp.query != "*" || wp.keys != nil || wp.none || wp.residual != inner.sel.Where {
		return nil, false, false, cancelled(ctx)
	}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if metrics != nil {
		metrics.segmentNativePositiveSizingSamples.Add(1)
	}
	started := queryStartupClock(metrics != nil && metrics.startup != nil)
	proved := e.store.provePositiveSizingFloor(ctx, meta)
	if metrics != nil && !started.IsZero() {
		metrics.segmentNativePositiveSizingSampleNanos.Add(time.Since(started).Nanoseconds())
	}
	if !proved {
		return nil, false, false, cancelled(ctx)
	}
	if metrics != nil {
		metrics.segmentNativePositiveSizingRows.Add(semiJoinEagerRows + 1)
	}

	groups, used, err := e.arrowNativePositiveExists(ctx, plan, bound.witness, andAll(bound.bounds), bound.key, aggs, nil)
	if used && err == nil && metrics != nil {
		metrics.segmentNativePositiveSizingPlans.Add(1)
	}
	// A declined attempt leaves the original WHERE planner and all ordinary
	// fallbacks in charge. The same native attempt need not be repeated.
	return groups, used, true, err
}

func (e *executor) totalPositiveDateBounds(ctx context.Context, meta *tableMeta, terms []Expr) bool {
	env := e.newEnv(ctx, nil, nil)
	var values [2]int64
	for i, term := range terms {
		_, op, other, ok := comparison(term)
		if !ok || op != [2]string{">=", "<"}[i] {
			return false
		}
		switch x := other.(type) {
		case *Literal:
			if x.V.T != typeDate || x.V.Null || x.Unknown {
				return false
			}
		case *Cast:
			literal, ok := x.X.(*Literal)
			if !ok || x.T != typeDate || x.OnError != nil || literal.V.Null || literal.V.T.Kind != KindString {
				return false
			}
		default:
			return false
		}
		v, err := env.eval(other)
		if err != nil || v.T != typeDate || v.Null {
			return false
		}
		searchTerm, recheck, planned, err := e.comparisonTerm(term, meta, env)
		if err != nil || !planned || recheck || searchTerm == noMatchQuery {
			return false
		}
		values[i] = v.I
	}
	return values[0] < values[1]
}

// A full page of distinct generation-local IDs proves the original wildcard
// Search count exceeds the eager threshold. The same authenticated Search
// path is used, and an unproved reply leaves the original count untouched.
func (s *store) provePositiveSizingFloor(ctx context.Context, meta *tableMeta) bool {
	index := meta.index()
	reply, err := s.searchDo(ctx, index, "FT.SEARCH", index, "*", "NOCONTENT", "LIMIT", 0,
		semiJoinEagerRows+1, "TIMEOUT", 0, "DIALECT", 2, "WITHOUTCOUNT").Result()
	return err == nil && ctx.Err() == nil && positiveSizingFloor(reply, meta.prefix())
}

func positiveSizingFloor(reply any, prefix string) bool {
	if snapshotReplyWarning(reply) {
		return false
	}
	total, err := parseSearchCount(reply)
	if err != nil || total <= semiJoinEagerRows {
		return false
	}
	keys, err := parseSearchKeys(reply)
	if err != nil || len(keys) != semiJoinEagerRows+1 {
		return false
	}
	seen := make(map[int64]struct{}, len(keys))
	for _, key := range keys {
		suffix, ok := strings.CutPrefix(key, prefix)
		id, err := strconv.ParseInt(suffix, 10, 64)
		if !ok || err != nil || id < 1 || strconv.FormatInt(id, 10) != suffix {
			return false
		}
		if _, exists := seen[id]; exists {
			return false
		}
		seen[id] = struct{}{}
	}
	return true
}
