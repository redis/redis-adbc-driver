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
}

func queryStartupMetricsOf(ctx context.Context) *queryStartupMetrics {
	metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if metrics == nil {
		return nil
	}
	return metrics.startup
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
}
