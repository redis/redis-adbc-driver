// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"sync/atomic"
)

const correlatedCountObserverOption = "REDIS_ARROW_CORRELATED_COUNT_OBSERVER"

type correlatedCountMetrics struct {
	runs, memoHits, failures       atomic.Int64
	nanoseconds, wireBatches       atomic.Int64
	indexed, wildcard, none, keyed atomic.Int64
}

type correlatedCountObserverKey struct{}

type correlatedCountObservation struct {
	plan    *selectPlan
	metrics *correlatedCountMetrics
}

func observeCorrelatedCount(ctx context.Context, sq *Subquery) *correlatedCountMetrics {
	if sq.Kind != SubqueryScalar || !sq.correlated || len(sq.outerRefs) != 1 || sq.outerUses != 2 ||
		sq.outerRefs[0].up != 0 || os.Getenv(correlatedCountObserverOption) != "1" {
		return nil
	}
	plan := sq.plan
	if plan == nil || plan.meta == nil || !plan.aggregate || plan.meta.isMem ||
		plan.meta.join != nil || plan.meta.Live || plan.having != nil || len(plan.sel.GroupBy) != 0 ||
		len(plan.items) != 1 {
		return nil
	}
	fn, ok := plan.items[0].expr.(*Func)
	if !ok || fn.Name != "COUNT" || !fn.Star || fn.Distinct || fn.Filter != nil {
		return nil
	}
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if m == nil {
		return nil
	}
	return &m.correlatedCount
}

// Measure only the single bound scan's final index envelope class. Neither the
// rendered search query nor any contents of a memo key enter the receipt.
func observeCorrelatedCountWhere(ctx context.Context, plan *selectPlan, wp wherePlan) {
	observation, _ := ctx.Value(correlatedCountObserverKey{}).(correlatedCountObservation)
	if observation.plan != plan {
		return
	}
	m := observation.metrics
	switch {
	case wp.none:
		m.none.Add(1)
	case wp.keys != nil:
		m.keyed.Add(1)
	case wp.query == "*":
		m.wildcard.Add(1)
	case wp.query != "":
		m.indexed.Add(1)
	}
}

func (m *correlatedCountMetrics) export(counters map[string]int64) {
	if m.runs.Load() == 0 && m.memoHits.Load() == 0 {
		return
	}
	counters["correlated_count_observer_runs"] = m.runs.Load()
	counters["correlated_count_observer_memo_hits"] = m.memoHits.Load()
	counters["correlated_count_observer_failures"] = m.failures.Load()
	counters["correlated_count_observer_ns"] = m.nanoseconds.Load()
	counters["correlated_count_observer_arrow_wire_batches"] = m.wireBatches.Load()
	counters["correlated_count_observer_indexed"] = m.indexed.Load()
	counters["correlated_count_observer_wildcard"] = m.wildcard.Load()
	counters["correlated_count_observer_no_candidates"] = m.none.Load()
	counters["correlated_count_observer_keyed"] = m.keyed.Load()
}
