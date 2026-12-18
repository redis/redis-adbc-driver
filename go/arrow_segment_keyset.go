// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"io"
	"math/bits"
	"strconv"
	"strings"
)

const (
	arrowSegmentKeysetCommand = "ARROW.SEGMENT.KEYSET"
	arrowSegmentKeysetWidth   = 1 << 18
	arrowSegmentKeysetPages   = 8
	arrowSegmentKeysetRows    = 512 * 1024
)

type segmentSemiKeys struct {
	lo, hi int64
	bits   []byte
}

func (s *segmentSemiKeys) contains(key int64) bool {
	if key < s.lo || key > s.hi {
		return false
	}
	i := uint64(key) - uint64(s.lo)
	return s.bits[i/8]&(1<<(i%8)) != 0
}

func segmentSemiKeysetWorthwhile(inner int64, probes int) bool {
	return inner > 0 && inner <= arrowSegmentKeysetRows &&
		int64(probes) >= 64+(inner+2047)/2048
}

// On an eligible first probe, the projection can answer all integer keys
// without encoding SQL key strings or consulting the Search key mirror.
// A sparse page, prior probes, or an unavailable projection keeps the
// ordinary keyed-probe cost decision and fallback.
func (e *executor) tryFirstProjectedSemiKeys(ctx context.Context, sq *Subquery, r *semiResult, rows []map[string]Value) bool {
	if r.projectedAttempted || len(r.probed) != 0 || !segmentSemiKeysetWorthwhile(r.inner, len(rows)) ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_KEYSET_REUSE") {
		return false
	}
	if _, ok := e.projectedSemiKeyColumn(ctx, sq); !ok {
		return false
	}
	column := sq.semi.outer[0].name
	seen := make(map[int64]struct{})
	for _, row := range rows {
		v, ok := row[column]
		if !ok || !v.T.Kind.isInteger() {
			return false
		}
		if !v.Null {
			seen[v.I] = struct{}{}
			if segmentSemiKeysetWorthwhile(r.inner, len(seen)) {
				return e.buildProjectedSemiKeys(ctx, sq, r)
			}
		}
	}
	return false
}

func projectedSemiKeyBounds(p *arrowSegmentProjection, pages []int, field string) (int64, int64, bool) {
	var lo, hi int64
	for i, index := range pages {
		page := p.Pages[index]
		bounds, ok := page.IntegerBounds[field]
		if field == p.Filter && page.HasFilter {
			bounds, ok = arrowSegmentIntegerBounds{Min: page.Min, Max: page.Max}, true
		}
		if !ok || bounds.Min > bounds.Max {
			return 0, 0, false
		}
		if i == 0 {
			lo, hi = bounds.Min, bounds.Max
		} else {
			lo, hi = min(lo, bounds.Min), max(hi, bounds.Max)
		}
	}
	return lo, hi, len(pages) > 0 && uint64(hi)-uint64(lo) < arrowSegmentKeysetWidth
}

// An unfiltered single-integer-key EXISTS reduces to exact membership.
// The caller applies the existing SQL NOT EXISTS negation.
func (e *executor) projectedSemiKeyColumn(ctx context.Context, sq *Subquery) (columnMeta, bool) {
	sj := sq.semi
	if sq.Kind != SubqueryExists || sj.joined || len(sj.resid) != 0 ||
		len(sj.outer) != 1 || !sj.types[0].Kind.isInteger() ||
		!managedSegmentReadsAllowed(ctx) || !arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_KEYSET") ||
		e.store == nil || !e.store.arrowFeatureAvailable(arrowFeatureSegments) {
		return columnMeta{}, false
	}
	direct, directOK := e.store.client.(*directRedisClient)
	plan, m := sj.plan, sj.plan.meta
	if !directOK || !direct.segmentKeyset || plan.sel.Where != nil || len(plan.items) != 1 ||
		m == nil || !e.scalarCohortSource(ctx, m) || m.SnapshotOverlay ||
		len(m.SnapshotSegments) != 0 || *m.SnapshotRows > arrowSegmentKeysetRows {
		return columnMeta{}, false
	}
	p := m.SnapshotArrow
	col, ok := arrowFixedColumn(m, plan.items[0].expr)
	if !ok || !col.Type.Kind.isInteger() || p == nil || p.Data != snapshotDataID(m.prefix()) {
		return columnMeta{}, false
	}
	scale, hasField := p.columnScale(col.field())
	return col, hasField && scale == 0
}

func (e *executor) buildProjectedSemiKeys(ctx context.Context, sq *Subquery, r *semiResult) bool {
	if r.projectedAttempted {
		return false
	}
	r.projectedAttempted = true
	col, ok := e.projectedSemiKeyColumn(ctx, sq)
	if !ok {
		return false
	}
	keyset, pages, err := e.readProjectedIntegerKeyset(ctx, sq.semi.plan.meta, col)
	if err != nil {
		r.projectedErr = err
		return true
	}
	if keyset == nil {
		return false
	}
	r.projectedKeys, r.built = keyset, true
	r.groups, r.probed, r.rowGroups = nil, nil, nil
	r.rows = 0
	var distinct []Value
	for i, value := range keyset.bits {
		r.rows += bits.OnesCount8(value)
		for value != 0 && len(distinct) <= maxUnionTerms {
			n := bits.TrailingZeros8(value)
			distinct = append(distinct, intValue(col.Type, keyset.lo+int64(8*i+n)))
			value &= value - 1
		}
	}
	r.distinct = [][]Value{distinct}
	if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
		m.segmentSemiKeysetPages.Add(int64(pages))
		m.segmentSemiKeysetBytes.Add(int64(len(keyset.bits) * ((pages + arrowSegmentKeysetPages - 1) / arrowSegmentKeysetPages)))
	}
	return true
}

// readProjectedIntegerKeyset reads a bounded exact membership bitmap over
// one immutable projected integer column. The caller proves eligibility.
func (e *executor) readProjectedIntegerKeyset(ctx context.Context, m *tableMeta, col columnMeta) (*segmentSemiKeys, int, error) {
	p := m.SnapshotArrow
	pages, err := p.allPages(*m.SnapshotRows)
	if err != nil {
		return nil, 0, nil
	}
	lo, hi, ok := projectedSemiKeyBounds(p, pages, col.field())
	if !ok {
		return nil, 0, nil
	}
	wire := e.store.arrowHashConnection(ctx, nil)
	if wire == nil {
		return nil, 0, nil
	}
	width := uint64(hi) - uint64(lo) + 1
	keyset := &segmentSemiKeys{lo: lo, hi: hi, bits: make([]byte, (width+7)/8)}
	chunk := make([]byte, len(keyset.bits))
	pin := snapshotOf(ctx).pin
	for start := 0; start < len(pages); {
		if err := pin.valid(ctx); err != nil {
			return nil, 0, err
		}
		var requests []arrowHashRequest
		for len(requests) < 4 && start < len(pages) {
			end := min(start+arrowSegmentKeysetPages, len(pages))
			args := []string{arrowSegmentKeysetCommand, col.field(), strconv.FormatInt(lo, 10), strconv.FormatInt(hi, 10)}
			for _, i := range pages[start:end] {
				args = append(args, arrowSegmentKey(m.prefix(), i))
			}
			requests = append(requests, arrowHashRequest{args: args})
			start = end
		}
		replies, err := wire.requestArrowHashBatch(ctx, requests, func(_ int, input io.Reader) error {
			if _, err := io.ReadFull(input, chunk); err != nil {
				return err
			}
			if tail := width % 8; tail != 0 && chunk[len(chunk)-1]>>tail != 0 {
				return errArrowSearchRESP
			}
			for i, v := range chunk {
				keyset.bits[i] |= v
			}
			return nil
		})
		if err != nil {
			return nil, 0, arrowHashReadError(ctx, arrowSegmentKeysetCommand, err)
		}
		refused := false
		for _, reply := range replies {
			if reply.err == nil {
				continue
			}
			message := reply.err.Error()
			if automaticSegmentDenied(ctx, reply.err) || message == "ERR Arrow segment keyset unavailable" ||
				message == "ERR Arrow segment worker queue is full" || strings.HasPrefix(message, "ERR unknown command") {
				refused = true
				continue
			}
			return nil, 0, arrowHashReadError(ctx, arrowSegmentKeysetCommand, reply.err)
		}
		if refused {
			return nil, 0, nil
		}
	}
	if err := pin.valid(ctx); err != nil {
		return nil, 0, err
	}
	return keyset, len(pages), nil
}
