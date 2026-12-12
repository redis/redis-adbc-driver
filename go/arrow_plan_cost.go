// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"slices"
	"strconv"
)

const maxExactProjectionDistinct = 1024
const maxProjectionCommonValues = 16

type arrowProjectionFrequency struct {
	Value string
	Rows  int
}

const arrowIndexMinSegmentRows = 16 * arrowManagedSegmentRows

type arrowProjectionColumnStats struct {
	Distinct     int                        `json:",omitempty"`
	Nulls        int                        `json:",omitempty"`
	MaxFrequency int                        `json:",omitempty"`
	Common       []arrowProjectionFrequency `json:",omitempty"`
}

// A missing distinct count means the column exceeded the bounded counter.
// These statistics are advisory and are published with the immutable pages.
func (p *arrowProjectionBuffer) collectCostStats(ctx context.Context) error {
	p.projection.Stats = make(map[string]arrowProjectionColumnStats, len(p.columns))
	for _, column := range p.columns {
		if column.wideText || !column.meta.Type.Kind.isInteger() && column.meta.Type.Kind != KindDate && column.meta.Type.Kind != KindString {
			continue
		}
		keys := make(map[int64]int)
		var stats arrowProjectionColumnStats
		for i, cell := range column.values {
			if i%arrowManagedSegmentRows == 0 {
				if err := cancelled(ctx); err != nil {
					return err
				}
			}
			if !cell.valid {
				stats.Nulls++
			} else if keys != nil {
				key := int64(cell.value.LowBits())
				keys[key]++
				stats.MaxFrequency = max(stats.MaxFrequency, keys[key])
				if len(keys) > maxExactProjectionDistinct {
					keys = nil
				}
			}
		}
		stats.Distinct = len(keys)
		if keys == nil {
			stats.MaxFrequency = 0
		} else if len(keys) != 0 {
			common := make([]arrowProjectionFrequency, 0, len(keys))
			for key, count := range keys {
				value := strconv.FormatInt(key, 10)
				if column.meta.Type.Kind == KindString {
					value = column.strings[key]
				}
				common = append(common, arrowProjectionFrequency{Value: value, Rows: count})
			}
			slices.SortFunc(common, func(a, b arrowProjectionFrequency) int {
				if a.Rows != b.Rows {
					return b.Rows - a.Rows
				}
				if a.Value < b.Value {
					return -1
				}
				if a.Value > b.Value {
					return 1
				}
				return 0
			})
			stats.Common = slices.Clone(common[:min(len(common), maxProjectionCommonValues)])
		}
		p.projection.Stats[column.meta.field()] = stats
	}
	return nil
}

type arrowRelationCost struct {
	rows, bytes float64
	distinct    float64
	projected   bool
}

func estimateArrowRelation(meta *tableMeta, rows int64, predicates []Expr, key string, env *evalEnv) arrowRelationCost {
	original := float64(rows)
	width := float64(24 + len(meta.Columns)*12)
	cost := arrowRelationCost{rows: original, bytes: original * width, distinct: original}
	p := meta.SnapshotArrow
	if p == nil || len(p.Stats) == 0 || meta.SnapshotOverlay || p.Data != snapshotDataID(meta.prefix()) {
		return cost
	}
	binding := arrowFixedBinding{}
	var lo, hi int64 = math.MinInt64, math.MaxInt64
	if len(predicates) != 0 && binding.filter(andAll(predicates), meta, env) {
		if a, b, bounded := managedSegmentFixedBounds(p, binding); bounded {
			lo, hi = a, b
		}
	}
	var pages, bytes float64
	for _, page := range p.Pages {
		if lo != math.MinInt64 || hi != math.MaxInt64 {
			if !page.HasFilter || page.Min > hi || page.Max < lo {
				continue
			}
		}
		pages += float64(page.Rows)
		bytes += float64(page.IPCBytes)
	}
	cost.projected = true
	cost.rows = min(original, pages)
	cost.bytes = bytes
	if col, ok := meta.column(key); ok {
		if stats, ok := p.Stats[col.field()]; ok && stats.Distinct > 0 {
			cost.distinct = float64(stats.Distinct)
		}
	}
	return cost
}

// Compare build and probe orientations for a pair of inner inputs before
// reading either side. Unknown or close estimates keep the existing choice.
// The ordinary shape, key and visibility proofs still run after orientation.
func costArrowStarPair(jp *joinPlan, rows []int64, conds []Expr, need map[string]bool, env *evalEnv, fallback int) int {
	if env == nil || len(jp.items) != 2 {
		return fallback
	}
	var filters [2][]Expr
	var keys [2]string
	for _, cond := range conds {
		idx, movable := jp.itemsOf(cond)
		if movable && len(idx) == 1 && starPurePredicate(cond, env.types) {
			filters[idx[0]] = append(filters[idx[0]], cond)
		}
		if edge, ok := snowflakeEdgeOf(jp, cond); ok && keys[0] == "" {
			keys[edge.a], keys[edge.b] = edge.aCol, edge.bCol
		}
	}
	if keys[0] == "" {
		return fallback
	}
	var estimates [2]arrowRelationCost
	var eligible [2]bool
	for i, item := range jp.items {
		meta := item.view()
		estimates[i] = estimateArrowRelation(meta, rows[i], filters[i], keys[i], env)
		build := jp.items[1-i]
		buildFits := build.base.view == nil && (rows[1-i] <= starDimensionRows || len(build.pushed) != 0)
		eligible[i] = buildFits && estimates[i].projected && segmentStarCanReadFact(meta, need)
	}
	if !eligible[0] && !eligible[1] {
		return fallback
	}
	work := func(fact int) float64 {
		build := 1 - fact
		// The build tuples cross RESP and are retained in Go. A segment
		// probe reads its Arrow bytes locally and returns partial groups.
		// Use unpruned build rows because the prepared path still reads
		// the build relation through the driver's normal scan.
		buildRows := float64(rows[build])
		buildBytes := buildRows * float64(24+len(jp.items[build].base.Columns)*12)
		probe := estimates[fact]
		fanout := max(1, buildRows/max(1, estimates[build].distinct))
		return buildBytes*3 + probe.bytes + probe.rows*16*(1+fanout)
	}
	other := 1 - fallback
	if eligible[other] && (!eligible[fallback] || work(other)*1.25 < work(fallback)) {
		return other
	}
	return fallback
}

func arrowFixedIndexPreferred(meta *tableMeta, wp wherePlan, bound arrowFixedBinding) bool {
	p := meta.SnapshotArrow
	if wp.query == "" || wp.query == "*" || meta.SnapshotRows == nil || p == nil || len(p.Stats) == 0 || !arrowReadOptimizationEnabled("REDIS_ARROW_PLAN_COST") {
		return false
	}
	// A highly selective indexed equality on a known distribution
	// field is still cheap in Redis Search. If a segment's primary range
	// can discard pages, compare to the retained segment rows.
	lo, hi, bounded := managedSegmentFixedBounds(p, bound)
	var scanned int
	for _, page := range p.Pages {
		if !bounded || page.HasFilter && page.Min <= hi && page.Max >= lo {
			scanned += page.Rows
		}
	}
	// A few contiguous segment pages can be cheaper than opening the
	// index cursor and fetching even a handful of qualifying HASH rows.
	if scanned < arrowIndexMinSegmentRows {
		return false
	}
	for _, filter := range bound.spec.Filters {
		if filter.Op != "eq" || filter.Field < 0 || filter.Field >= len(bound.fields) {
			continue
		}
		field := bound.fields[filter.Field]
		col, ok := meta.column(field)
		stats, known := p.Stats[field]
		if ok && col.Indexed && known && stats.Distinct >= 256 && stats.MaxFrequency > 0 && stats.MaxFrequency <= 32 {
			return true
		}
	}
	return false
}

// Exact frequencies for retained values and the mean of the remaining
// distinct values model skew without attaching a full dictionary to the
// snapshot. Unsupported literals and older projections retain the prior estimate.
func projectionEqualityRows(column columnMeta, other Expr, stats arrowProjectionColumnStats, total int64) (float64, bool) {
	lit, ok := other.(*Literal)
	if !ok || lit.V.Null || len(stats.Common) == 0 || stats.Distinct < len(stats.Common) ||
		stats.Nulls < 0 || int64(stats.Nulls) > total {
		return 0, false
	}
	var key string
	switch {
	case column.Type.Kind == KindString && lit.V.T.Kind == KindString:
		key = lit.V.S
	case column.Type.Kind.isInteger() && lit.V.T.Kind.isInteger():
		key = strconv.FormatInt(lit.V.I, 10)
	case column.Type.Kind == KindDate && lit.V.T.Kind == KindDate:
		key = strconv.FormatInt(lit.V.I, 10)
	default:
		return 0, false
	}
	remaining := total - int64(stats.Nulls)
	var matches int64 = -1
	for _, frequency := range stats.Common {
		if frequency.Rows <= 0 || int64(frequency.Rows) > remaining {
			return 0, false
		}
		remaining -= int64(frequency.Rows)
		if frequency.Value == key {
			matches = int64(frequency.Rows)
		}
	}
	if matches >= 0 {
		return float64(matches), true
	}
	if missing := stats.Distinct - len(stats.Common); missing > 0 {
		return float64(remaining) / float64(missing), true
	}
	return 0, true
}
