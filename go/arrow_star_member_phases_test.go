// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"testing"
)

func TestStarMemberPhaseReceipt(t *testing.T) {
	m := &arrowHashScanMetrics{}
	ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, m)
	t.Setenv("REDIS_ARROW_STAR_MEMBER_PHASES", "0")
	if starMemberPhaseMetrics(ctx) != nil {
		t.Fatal("disabled observer exposed metrics")
	}
	t.Setenv("REDIS_ARROW_STAR_MEMBER_PHASES", "1")
	m.rows.Store(20)
	m.requestNanos.Store(50)
	m.decodeNanos.Store(10)
	m.wireBatches.Store(2)
	dimension := startStarMemberPhase(starMemberPhaseMetrics(ctx))
	m.rows.Add(5000)
	m.requestNanos.Add(23)
	m.decodeNanos.Add(5)
	m.wireBatches.Add(3)
	dimension.finishDimension(5000, 1828, 1827)
	native := startStarMemberPhase(m)
	m.requestNanos.Add(9)
	native.finishNative(true)
	if m.starMemberDimensions.Load() != 1 || m.starMemberDimensionInventory.Load() != 5000 ||
		m.starMemberDimensionDecoded.Load() != 5000 || m.starMemberDimensionRetained.Load() != 1828 ||
		m.starMemberDimensionKeys.Load() != 1827 || m.starMemberDimensionRequestNanos.Load() != 23 ||
		m.starMemberDimensionDecodeNanos.Load() != 5 || m.starMemberDimensionBatches.Load() != 3 {
		t.Fatal("dimension phase counters must represent only its observed work")
	}
	if m.starMemberNativeAttempts.Load() != 1 || m.starMemberNativeUsed.Load() != 1 ||
		m.starMemberNativeRequestNanos.Load() != 9 {
		t.Fatal("native receipt overlapped dimension work")
	}
}
