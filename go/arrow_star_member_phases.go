// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"strings"
	"time"
)

func starMemberPhaseMetrics(ctx context.Context) *arrowHashScanMetrics {
	if os.Getenv("REDIS_ARROW_STAR_MEMBER_PHASES") != "1" {
		return nil
	}
	m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics)
	return m
}

// Measure a physical, single-key dimension with a local decimal comparison.
// Only these candidates use the narrow observer, independently of which
// existing dimension reader handled them.
func (e *executor) starMemberMeasureDimension(ctx context.Context, shape *starShape, item *joinItem, dim *starDimension) bool {
	if dim.outer || dim.branch != nil || len(dim.dimCols) != 1 ||
		!e.publishedJoinSource(ctx, item.base) || item.base.SnapshotArrow == nil {
		return false
	}
	key := dim.dimCols[0]
	view := item.view()
	keyColumn, ok := view.column(key)
	if !ok || !keyColumn.Type.Kind.isInteger() {
		return false
	}
	for name := range shape.outNeed {
		if name != key && strings.HasPrefix(name, item.prefix) {
			return false
		}
	}
	for _, term := range shape.filters[dim.item] {
		ref, op, v, ok := comparison(term)
		if !ok || op != "=" || !isConstantTree(v) {
			continue
		}
		if col, ok := arrowFixedColumn(view, ref); ok && col.Type.Kind == KindDecimal {
			return true
		}
	}
	return false
}

type starMemberPhase struct {
	metrics                     *arrowHashScanMetrics
	start                       time.Time
	rows, request, decode, wire int64
}

func startStarMemberPhase(m *arrowHashScanMetrics) starMemberPhase {
	return starMemberPhase{m, time.Now(), m.rows.Load(), m.requestNanos.Load(), m.decodeNanos.Load(), m.wireBatches.Load()}
}

func (p starMemberPhase) finishDimension(inventory int64, retained, keys int) {
	m := p.metrics
	m.starMemberDimensions.Add(1)
	m.starMemberDimensionNanos.Add(time.Since(p.start).Nanoseconds())
	m.starMemberDimensionInventory.Add(inventory)
	m.starMemberDimensionDecoded.Add(m.rows.Load() - p.rows)
	m.starMemberDimensionRetained.Add(int64(retained))
	m.starMemberDimensionKeys.Add(int64(keys))
	m.starMemberDimensionRequestNanos.Add(m.requestNanos.Load() - p.request)
	m.starMemberDimensionDecodeNanos.Add(m.decodeNanos.Load() - p.decode)
	m.starMemberDimensionBatches.Add(m.wireBatches.Load() - p.wire)
}

func (p starMemberPhase) finishNative(used bool) {
	m := p.metrics
	m.starMemberNativeAttempts.Add(1)
	if used {
		m.starMemberNativeUsed.Add(1)
	}
	m.starMemberNativeNanos.Add(time.Since(p.start).Nanoseconds())
	m.starMemberNativeRequestNanos.Add(m.requestNanos.Load() - p.request)
}
