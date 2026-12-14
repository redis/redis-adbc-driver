// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"time"
)

const q77PhaseObserverOption = "REDIS_ARROW_Q77_PHASE_OBSERVER"

type q77PhaseObserver struct {
	diagnostics *executionDiagnostics
	arm         int
}

func newQ77PhaseObserver(d *executionDiagnostics, jp *joinPlan) q77PhaseObserver {
	if d == nil || d.metricsOnly || d.stages == nil || os.Getenv(q77PhaseObserverOption) != "1" ||
		jp == nil || len(jp.items) < 2 || len(jp.items) > 3 {
		return q77PhaseObserver{}
	}
	arm, date := 0, false
	for _, item := range jp.items {
		if item == nil || item.base == nil || item.base.Schema != defaultSchema {
			return q77PhaseObserver{}
		}
		if item.base.Name == "date_dim" {
			date = true
		}
		if fact := q77FactOrdinal(item.base); fact != 0 {
			if arm != 0 {
				return q77PhaseObserver{}
			}
			arm = fact
		}
	}
	if arm == 0 || !date {
		return q77PhaseObserver{}
	}
	return q77PhaseObserver{diagnostics: d, arm: arm}
}

func q77FactOrdinal(fact *tableMeta) int {
	if fact.Schema != defaultSchema {
		return 0
	}
	switch fact.Name {
	case "store_sales":
		return 1
	case "store_returns":
		return 2
	case "catalog_sales":
		return 3
	case "catalog_returns":
		return 4
	case "web_sales":
		return 5
	case "web_returns":
		return 6
	}
	return 0
}

func (o q77PhaseObserver) start() time.Time {
	if o.diagnostics != nil {
		return time.Now()
	}
	return time.Time{}
}

func (o q77PhaseObserver) emit(kind string, fields map[string]any) {
	fields["kind"], fields["arm"] = kind, o.arm
	o.diagnostics.setPlan(fields)
}

func (o q77PhaseObserver) fixedRefusal(err error, phase int, buildNanos int64, probeStart time.Time) {
	_, rawServer := err.(arrowSearchServerError)
	if o.diagnostics == nil || !rawServer && !isDirectServerError(err) || err.Error() != "ERR Arrow HASH aggregate value exceeds fixed-point budget" {
		return
	}
	var probeNanos int64
	if !probeStart.IsZero() {
		probeNanos = time.Since(probeStart).Nanoseconds()
	}
	o.emit("q77_multiway_fixed_refusal", map[string]any{
		"native_phase": phase, "build_ns": buildNanos, "probe_and_merge_ns": probeNanos,
	})
}
