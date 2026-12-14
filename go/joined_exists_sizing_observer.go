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

const joinedExistsSizingObserverOption = "REDIS_ARROW_JOINED_EXISTS_SIZING_OBSERVER"

type joinedExistsSizingKey struct{}
type joinedExistsSizingContext struct {
	profile *joinedExistsSizingObserver
	native  bool
}

// Counts only ordinary FT.SEARCH sizing attempts, including failed attempts.
type joinedExistsSizingCount struct {
	calls, nanos atomic.Int64
}

type joinedExistsSizingObserver struct {
	plan      *selectPlan
	leaves    [3]*Subquery
	planWhere [3]joinedExistsSizingCount
	native    [3]joinedExistsSizingCount
	qualified [3]atomic.Int64
	planNanos atomic.Int64
}

func beginJoinedExistsSizingObserver(ctx context.Context, plan *selectPlan) *joinedExistsSizingObserver {
	if plan.meta.join == nil || os.Getenv(joinedExistsSizingObserverOption) != "1" {
		return nil
	}
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if metrics == nil {
		return nil
	}
	var leaves [3]*Subquery
	var ok bool
	if n := len(plan.sel.GroupBy); (n == 5 || n == 8) && os.Getenv(joinedExistsBitmapCountsOption) == "1" {
		leaves, _, _, _, ok = joinedExistsBitmapCountTerms(plan, n == 5)
	} else {
		leaves, _, ok = joinedExistsBitmapTerms(plan.sel.Where)
	}
	if !ok {
		return nil
	}
	p := &joinedExistsSizingObserver{plan: plan, leaves: leaves}
	if !metrics.joinedExistsSizing.CompareAndSwap(nil, p) {
		return nil
	}
	return p
}

func joinedExistsSizingCounter(ctx context.Context, sq *Subquery) *joinedExistsSizingCount {
	stage, _ := ctx.Value(joinedExistsSizingKey{}).(joinedExistsSizingContext)
	if stage.profile == nil {
		return nil
	}
	for i, leaf := range stage.profile.leaves {
		if leaf == sq {
			if stage.native {
				return &stage.profile.native[i]
			}
			return &stage.profile.planWhere[i]
		}
	}
	return nil
}

func (c *joinedExistsSizingCount) start() time.Time {
	if c == nil {
		return time.Time{}
	}
	return time.Now()
}

func (c *joinedExistsSizingCount) record(start time.Time) {
	if c != nil {
		c.calls.Add(1)
		c.nanos.Add(time.Since(start).Nanoseconds())
	}
}

func (p *joinedExistsSizingObserver) export(counters map[string]int64) {
	if p == nil {
		return
	}
	counters["joined_exists_sizing_plan_where_ns"] = p.planNanos.Load()
	for i := range p.leaves {
		prefix := "joined_exists_sizing_leaf_" + strconv.Itoa(i+1) + "_"
		counters[prefix+"plan_where_calls"] = p.planWhere[i].calls.Load()
		counters[prefix+"plan_where_ns"] = p.planWhere[i].nanos.Load()
		counters[prefix+"native_calls"] = p.native[i].calls.Load()
		counters[prefix+"native_ns"] = p.native[i].nanos.Load()
		counters[prefix+"exact_set"] = p.qualified[i].Load()
	}
}
