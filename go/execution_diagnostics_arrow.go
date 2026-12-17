// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"encoding/json"
	"time"
)

// One immutable observation, replaced atomically so the sampler never mixes
// settings from different discovery replies. No routing keys or endpoints.
type arrowModuleLimitsDiagnostics struct {
	PostingsMemory int64     `json:"segment-postings-max-memory"`
	WorkerQueue    int64     `json:"worker-queue-limit"`
	ObservedAt     time.Time `json:"observed_at"`
}

// Only successful admission discovery calls supply replies here. Diagnostic
// fields cannot change write admission or turn a successful discovery into an
// error. A missing/invalid observation leaves the last valid sample intact.
func (d *executionDiagnostics) recordArrowModuleLimits(reply string) {
	if d == nil || d.metricsOnly {
		return
	}
	var limits struct {
		PostingsMemory *int64 `json:"segment-postings-max-memory"`
		WorkerQueue    *int64 `json:"worker-queue-limit"`
	}
	if json.Unmarshal([]byte(reply), &limits) != nil || limits.PostingsMemory == nil || limits.WorkerQueue == nil ||
		*limits.PostingsMemory < 0 || *limits.PostingsMemory > 24<<20 || *limits.WorkerQueue < 1 || *limits.WorkerQueue > 1024 {
		return
	}
	d.arrowModuleLimits.Store(&arrowModuleLimitsDiagnostics{
		PostingsMemory: *limits.PostingsMemory, WorkerQueue: *limits.WorkerQueue, ObservedAt: time.Now().UTC(),
	})
}
