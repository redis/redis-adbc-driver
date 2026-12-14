// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"sync/atomic"
	"time"
)

const queryStartupObserverOption = "REDIS_ARROW_QUERY_STARTUP_OBSERVER"

// Untimed, statement-local work for one ordinary buffered SELECT.
// InitialProof is nested in Acquire. Existing data-plane counts can overlap
// Plan or Execute, depending on where the statement reads rows.
type queryStartupMetrics struct {
	parse, parseCacheHit, acquire, initialProof   atomic.Int64
	plan, execute, terminalValid, release, reader atomic.Int64
	joinPrefetch, joinResolve, joinReadiness      atomic.Int64
	joinPlans, joinSources                        atomic.Int64
}

func queryStartupMetricsOf(ctx context.Context) *queryStartupMetrics {
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if metrics == nil {
		return nil
	}
	return metrics.startup
}

// Plain physical FROM lists avoid nested derived planning in these counters.
// Each occurrence of a table is counted as a FROM resolution.
func queryStartupJoinMetrics(ctx context.Context, items []JoinClause) *queryStartupMetrics {
	metrics := queryStartupMetricsOf(ctx)
	if metrics == nil {
		return nil
	}
	for _, item := range items {
		if item.Table == nil || item.Select != nil || item.Group != nil || item.Func != nil || item.Lateral {
			return nil
		}
	}
	return metrics
}

func queryStartupClock(enabled bool) time.Time {
	if !enabled {
		return time.Time{}
	}
	return time.Now()
}

func (m *queryStartupMetrics) addFields(fields map[string]int64) {
	if m == nil {
		return
	}
	fields["startup_parse_ns"] = m.parse.Load()
	fields["startup_parse_cache_hit"] = m.parseCacheHit.Load()
	fields["startup_snapshot_acquire_ns"] = m.acquire.Load()
	fields["startup_initial_proof_ns"] = m.initialProof.Load()
	fields["startup_plan_ns"] = m.plan.Load()
	fields["startup_execute_ns"] = m.execute.Load()
	fields["startup_terminal_valid_ns"] = m.terminalValid.Load()
	fields["startup_snapshot_release_ns"] = m.release.Load()
	fields["startup_reader_ns"] = m.reader.Load()
	fields["startup_join_prefetch_ns"] = m.joinPrefetch.Load()
	fields["startup_join_resolve_ns"] = m.joinResolve.Load()
	fields["startup_join_readiness_ns"] = m.joinReadiness.Load()
	fields["startup_join_plans"] = m.joinPlans.Load()
	fields["startup_join_sources"] = m.joinSources.Load()
}
