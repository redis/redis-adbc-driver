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
const maxProjectionPairRows = 128 * 1024
const maxProjectionPairAttempts = 8
const maxProjectionPairValues = 64

type arrowProjectionFrequency struct {
	Value string
	Rows  int
}

type arrowProjectionPairFrequency struct {
	Common [2]int
	Rows   int
}

type arrowProjectionPairStats struct {
	Fields      [2]string
	Distinct    int
	Frequencies []arrowProjectionPairFrequency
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
		if column.wideTextBytes != 0 || !column.meta.Type.Kind.isInteger() && column.meta.Type.Kind != KindDate && column.meta.Type.Kind != KindString {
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
				value := projectionStatsKey(&column, key)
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
	return p.collectPairCostStats(ctx)
}

func projectionStatsKey(column *arrowProjectionColumn, key int64) string {
	if column.meta.Type.Kind == KindString {
		return column.strings[key]
	}
	return strconv.FormatInt(key, 10)
}

// Complete sparse distributions can measure correlated equalities and include
// NULLs in the denominator. Keep the extra read and descriptor sizes bounded.
func (p *arrowProjectionBuffer) collectPairCostStats(ctx context.Context) error {
	p.projection.PairStats = nil
	if p.rows <= 0 || p.rows > maxProjectionPairRows {
		return nil
	}
	columns := make([]*arrowProjectionColumn, 0, len(p.columns))
	for i := range p.columns {
		column := &p.columns[i]
		stats := p.projection.Stats[column.meta.field()]
		if stats.Distinct > 0 && stats.Distinct <= maxProjectionPairValues &&
			(stats.Distinct > 1 || stats.Nulls > 0) {
			columns = append(columns, column)
		}
	}
	attempts := 0
	for i, first := range columns {
		for _, second := range columns[i+1:] {
			if attempts == maxProjectionPairAttempts {
				return nil
			}
			attempts++
			stats, err := p.projectionPairCostStats(ctx, first, second)
			if err != nil {
				return err
			}
			if stats.Frequencies != nil {
				p.projection.PairStats = append(p.projection.PairStats, stats)
			}
		}
	}
	return nil
}

func (p *arrowProjectionBuffer) projectionPairCostStats(ctx context.Context, first, second *arrowProjectionColumn) (arrowProjectionPairStats, error) {
	stats := arrowProjectionPairStats{Fields: [2]string{first.meta.field(), second.meta.field()}}
	keys := make(map[[2]int64]int)
	for i, left := range first.values {
		if i%arrowManagedSegmentRows == 0 {
			if err := cancelled(ctx); err != nil {
				return arrowProjectionPairStats{}, err
			}
		}
		right := second.values[i]
		if !left.valid || !right.valid {
			continue
		}
		key := [2]int64{int64(left.value.LowBits()), int64(right.value.LowBits())}
		keys[key]++
		if len(keys) > maxProjectionPairValues {
			return stats, nil
		}
	}
	// Use indexes into the existing common-value lists so publishing joint
	// frequencies does not add source values to the shared metadata.
	stats.Distinct = len(keys)
	stats.Frequencies = make([]arrowProjectionPairFrequency, 0, len(keys))
	leftCommon := p.projection.Stats[stats.Fields[0]].Common
	rightCommon := p.projection.Stats[stats.Fields[1]].Common
	for pair, count := range keys {
		li := projectionCommonIndex(leftCommon, projectionStatsKey(first, pair[0]))
		ri := projectionCommonIndex(rightCommon, projectionStatsKey(second, pair[1]))
		if li >= 0 && ri >= 0 {
			stats.Frequencies = append(stats.Frequencies, arrowProjectionPairFrequency{Common: [2]int{li, ri}, Rows: count})
		}
	}
	slices.SortFunc(stats.Frequencies, func(a, b arrowProjectionPairFrequency) int {
		return slices.Compare(a.Common[:], b.Common[:])
	})
	return stats, nil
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
	if len(stats.Common) == 0 || stats.Distinct < len(stats.Common) ||
		stats.Nulls < 0 || int64(stats.Nulls) > total {
		return 0, false
	}
	key, known := projectionEqualityKey(column, other)
	if !known {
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

func projectionEqualityKey(column columnMeta, other Expr) (string, bool) {
	lit, ok := other.(*Literal)
	if !ok || lit.V.Null {
		return "", false
	}
	switch {
	case column.Type.Kind == KindString && lit.V.T.Kind == KindString:
		return lit.V.S, true
	case column.Type.Kind.isInteger() && lit.V.T.Kind.isInteger():
		return strconv.FormatInt(lit.V.I, 10), true
	case column.Type.Kind == KindDate && lit.V.T.Kind == KindDate:
		return strconv.FormatInt(lit.V.I, 10), true
	default:
		return "", false
	}
}

func projectionCommonIndex(frequencies []arrowProjectionFrequency, key string) int {
	return slices.IndexFunc(frequencies, func(f arrowProjectionFrequency) bool { return f.Value == key })
}

func projectionPairEqualityRows(projection *arrowSegmentProjection, stats arrowProjectionPairStats, keys [2]string, total int64) (float64, bool) {
	if stats.Frequencies == nil || stats.Distinct < len(stats.Frequencies) || stats.Distinct > maxProjectionPairValues {
		return 0, false
	}
	left, right := projection.Stats[stats.Fields[0]].Common, projection.Stats[stats.Fields[1]].Common
	li, ri := projectionCommonIndex(left, keys[0]), projectionCommonIndex(right, keys[1])
	if li < 0 || ri < 0 {
		return 0, false
	}
	indexes := [2]int{li, ri}
	remaining := total
	matches := 0
	for _, frequency := range stats.Frequencies {
		if frequency.Rows <= 0 || int64(frequency.Rows) > remaining ||
			frequency.Common[0] < 0 || frequency.Common[0] >= len(left) ||
			frequency.Common[1] < 0 || frequency.Common[1] >= len(right) {
			return 0, false
		}
		remaining -= int64(frequency.Rows)
		if frequency.Common == indexes {
			matches = frequency.Rows
		}
	}
	return float64(matches), true
}

// Both source orders use the same distinct count, and single-column estimates
// remain available for projections without a complete pair distribution.
func projectionPairDistinct(projection *arrowSegmentProjection, fields [2]string) int {
	reverse := [2]string{fields[1], fields[0]}
	for _, stats := range projection.PairStats {
		if stats.Fields == fields || stats.Fields == reverse {
			if n := stats.Distinct; stats.Frequencies != nil && n >= len(stats.Frequencies) && n <= maxProjectionPairValues {
				return n
			}
			break
		}
	}
	return 0
}

// SQL literal IN lists are represented as OR trees. Sum distinct alternatives
// only when the bounded immutable distribution contains their exact frequencies.
// Unrecorded tail values and unsupported expressions keep the old estimate.
func projectionSetSelectivity(view *tableMeta, expr Expr, rows int64) (columnMeta, float64, bool) {
	root, ok := expr.(*Binary)
	if !ok || root.Op != "OR" || root.nested || rows <= 0 || view.SnapshotArrow == nil {
		return columnMeta{}, 0, false
	}
	pending := []Expr{expr}
	var column columnMeta
	keys := make(map[string]bool)
	var selected float64
	leaves := 0
	for len(pending) > 0 {
		term := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if binary, ok := term.(*Binary); ok && binary.Op == "OR" && !binary.nested {
			if len(pending)+leaves+2 > arrowMultiJoinTextSetLimit {
				return columnMeta{}, 0, false
			}
			pending = append(pending, binary.L, binary.R)
			continue
		}
		leaves++
		equality, ok := term.(*Binary)
		if !ok || equality.Op != "=" || equality.nested {
			return columnMeta{}, 0, false
		}
		col, ok := arrowFixedColumn(view, equality.L)
		other := equality.R
		if !ok {
			col, ok = arrowFixedColumn(view, equality.R)
			other = equality.L
		}
		literal, literalOK := other.(*Literal)
		if !ok || !literalOK || leaves > 1 && column != col {
			return columnMeta{}, 0, false
		}
		column = col
		// A NULL alternative cannot make a WHERE predicate true.
		if literal.V.Null {
			continue
		}
		key, known := projectionEqualityKey(col, other)
		stats, present := view.SnapshotArrow.Stats[col.field()]
		if !known || !present || stats.Distinct <= 0 {
			return columnMeta{}, 0, false
		}
		if keys[key] {
			continue
		}
		keys[key] = true
		if projectionCommonIndex(stats.Common, key) < 0 && stats.Distinct > len(stats.Common) {
			return columnMeta{}, 0, false
		}
		estimate, known := projectionEqualityRows(col, other, stats, rows)
		if !known {
			return columnMeta{}, 0, false
		}
		selected += estimate
	}
	return column, min(1, selected/float64(rows)), true
}
