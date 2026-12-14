// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"runtime/metrics"
)

type joinedMapObserverKey struct{}

// joinedMapObserver reports bounded, completed serial materialization only.
// Process-wide allocation deltas include unrelated concurrent Go work and
// are useful only for an isolated untimed observation.
type joinedMapObserver struct {
	join      *joinPlan
	metrics   *arrowHashScanMetrics
	maps      int
	scanBytes int64
	lastAlloc uint64
	sample    [1]metrics.Sample
}

func newJoinedMapObserver(ctx context.Context, join *joinPlan) *joinedMapObserver {
	if os.Getenv("REDIS_ARROW_JOINED_MAP_OBSERVER") != "1" {
		return nil
	}
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	if m == nil {
		return nil
	}
	return &joinedMapObserver{
		join: join, metrics: m,
		sample: [1]metrics.Sample{{Name: "/gc/heap/allocs:bytes"}},
	}
}

// allocations samples Go's cumulative allocator counter. The first sample
// in each interval only primes lastAlloc.
func (o *joinedMapObserver) allocations() int64 {
	metrics.Read(o.sample[:])
	now := o.sample[0].Value.Uint64()
	delta := now - o.lastAlloc
	o.lastAlloc = now
	return int64(delta)
}

func (o *joinedMapObserver) report(kept int) {
	residualBytes := o.allocations()
	o.metrics.joinedMapScanBytes.Add(o.scanBytes)
	o.metrics.joinedMapResidualBytes.Add(residualBytes)
	o.metrics.joinedMapCopies.Add(int64(o.maps))
	o.metrics.joinedMapRowsKept.Add(int64(kept))
	o.metrics.joinedMapObservations.Add(1)
}
