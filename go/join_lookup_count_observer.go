// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

const joinLookupCountObserverOption = "REDIS_ARROW_JOIN_LOOKUP_COUNT_OBSERVER"
const joinLookupCountSources = 6

type joinLookupCountMetrics struct {
	resolveCalls, resolveNs                     atomic.Int64
	whereCalls, whereNs                         atomic.Int64
	orderBeforeCountsNs, orderAfterCountsNs     atomic.Int64
	firstScanCalls, firstScanNs, firstScanEmpty atomic.Int64
	countCalls, countComplete, countNs          [joinLookupCountSources]atomic.Int64
}

func (e *executor) joinLookupObserver(ctx context.Context) *joinLookupCountMetrics {
	if os.Getenv(joinLookupCountObserverOption) != "1" || e.planOnly || e.store == nil || e.store.restrictedReader {
		return nil
	}
	scope := snapshotOf(ctx)
	if scope == nil || scope.store != e.store || scope.pin == nil || scope.pin.shared != nil ||
		scope.write || scope.operation || scope.maintenance || scope.partition {
		return nil
	}
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		return &m.joinLookupCount
	}
	return nil
}

func (e *executor) joinLookupPlanObserver(ctx context.Context, items []JoinClause) *joinLookupCountMetrics {
	if len(items) != joinLookupCountSources {
		return nil
	}
	for _, item := range items {
		if item.Table == nil || item.Table.Catalog != "" || item.Alias != "" || item.Lateral ||
			item.Select != nil || item.Func != nil || len(item.Group) != 0 || item.Natural ||
			len(item.Using) != 0 || len(item.Columns) != 0 || !joinLookupInnerKind(item.Kind) {
			return nil
		}
	}
	return e.joinLookupObserver(ctx)
}

func (e *executor) joinLookupRunObserver(ctx context.Context, jp *joinPlan) *joinLookupCountMetrics {
	if len(jp.items) != joinLookupCountSources || len(jp.merged) != 0 || len(jp.unseen) != 0 {
		return nil
	}
	m := e.joinLookupObserver(ctx)
	if m == nil {
		return nil
	}
	for _, item := range jp.items {
		base := item.base
		if !joinLookupInnerKind(item.kind) || item.lateral != nil || item.nullable || item.isolated ||
			base == nil || base.Live || base.Unmanaged || base.isMem || base.join != nil || base.view != nil ||
			base.lazy != nil || base.SnapshotOverlay || base.SnapshotRows == nil {
			return nil
		}
	}
	return m
}

func joinLookupInnerKind(kind string) bool {
	return kind == "" || kind == "INNER" || kind == "CROSS"
}

func joinLookupClock(enabled bool) time.Time {
	if enabled {
		return time.Now()
	}
	return time.Time{}
}

func (m *joinLookupCountMetrics) export(counters map[string]int64) {
	if m.resolveCalls.Load() == 0 && m.whereCalls.Load() == 0 && m.firstScanCalls.Load() == 0 {
		return
	}
	counters["join_lookup_resolve_calls"] = m.resolveCalls.Load()
	counters["join_lookup_resolve_ns"] = m.resolveNs.Load()
	counters["join_lookup_where_calls"] = m.whereCalls.Load()
	counters["join_lookup_where_ns"] = m.whereNs.Load()
	counters["join_lookup_order_before_counts_ns"] = m.orderBeforeCountsNs.Load()
	counters["join_lookup_order_after_counts_ns"] = m.orderAfterCountsNs.Load()
	counters["join_lookup_first_scan_calls"] = m.firstScanCalls.Load()
	counters["join_lookup_first_scan_ns"] = m.firstScanNs.Load()
	counters["join_lookup_first_scan_empty"] = m.firstScanEmpty.Load()
	for i := range joinLookupCountSources {
		prefix := "join_lookup_count_" + strconv.Itoa(i) + "_"
		counters[prefix+"calls"] = m.countCalls[i].Load()
		counters[prefix+"complete"] = m.countComplete[i].Load()
		counters[prefix+"ns"] = m.countNs[i].Load()
	}
}
