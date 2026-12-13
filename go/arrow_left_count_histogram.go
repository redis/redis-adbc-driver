// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/bits"
)

func arrowLeftHistogramFromShape(sel *SelectStmt) bool {
	inner := sel.FromSelect
	return inner != nil && !sel.FromLateral && len(sel.Joins) == 0 && len(sel.GroupBy) == 1 &&
		len(inner.Joins) == 1 && inner.Joins[0].Kind == "LEFT" && len(inner.GroupBy) == 1
}

// An explicit FROM column alias list keeps the deferred subquery inside a
// singleton join item. The joined metadata already owns its qualified output
// names. If the histogram declines, materialize the renamed input just as
// the ordinary singleton join would have done during binding.
func (e *executor) arrowAliasedLeftHistogram(ctx context.Context, outer *selectPlan, item *joinItem,
	aggs []*Func, params []Value,
) ([]aggGroup, bool, error) {
	input := item.base.lazy
	if input == nil || !input.arrowJoinProjection || !input.sq.plan.aggregate {
		return nil, false, nil
	}
	groups, used, err := e.arrowProjectedLeftHistogram(ctx, outer, input.sq.plan, aggs)
	if used || err != nil {
		return groups, used, err
	}
	rows, err := e.lazyRows(ctx, item.base, params)
	if err != nil {
		return nil, true, err
	}
	base := *item.base
	base.lazy = nil
	base.setMem(rows)
	item.base = &base
	return nil, false, nil
}

// An outer COUNT(*) histogram need not materialize each grouped LEFT join
// row. Exact projected keys cover the preserved table only if the keyset's
// cardinality equals the pinned row count. That proves there are no
// duplicate or NULL keys, so each key contributes to one histogram bucket.
func (e *executor) arrowProjectedLeftHistogram(ctx context.Context, outer, inner *selectPlan,
	aggs []*Func,
) ([]aggGroup, bool, error) {
	if !managedSegmentReadsAllowed(ctx) || !arrowReadOptimizationEnabled("REDIS_ARROW_PROJECTED_LEFT_HISTOGRAM") ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_KEYSET") || !arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_GROUP_COUNT") ||
		outer.sel.Where != nil || outer.grouping != nil || len(outer.outerAggs) != 0 ||
		len(outer.sel.GroupBy) != 1 || len(aggs) != 1 || len(outer.meta.Columns) != 2 {
		return nil, false, nil
	}
	count := aggs[0]
	if count.Name != "COUNT" || !count.Star || count.Distinct || count.Filter != nil ||
		len(count.OrderBy) != 0 || count.WithinGroup {
		return nil, false, nil
	}
	source := e.bindArrowLeftCountSource(ctx, inner)
	if source == nil || !e.scalarCohortSource(ctx, source.left) || !e.scalarCohortSource(ctx, source.right) {
		return nil, false, nil
	}
	field, ok := arrowFixedColumn(outer.meta, outer.sel.GroupBy[0])
	if !ok || field.Name != outer.meta.Columns[source.countAt].Name {
		return nil, false, nil
	}
	for name := range aggregateRepresentativeNeed(outer, aggs) {
		if name != field.Name {
			return nil, false, nil
		}
	}
	left, p := source.left, source.left.SnapshotArrow
	direct, ok := e.store.client.(*directRedisClient)
	if !ok || !direct.segmentKeyset || !direct.segmentGroupCount || p == nil ||
		left.SnapshotOverlay || len(left.SnapshotSegments) != 0 || p.Data != snapshotDataID(left.prefix()) ||
		*left.SnapshotRows > arrowSegmentKeysetRows {
		return nil, false, nil
	}
	if scale, projected := p.columnScale(source.leftKey.field()); !projected || scale != 0 {
		return nil, false, nil
	}
	// Check the right predicate and required projection before reading the
	// left keyset. That keeps unavailable COUNT sources on the normal path.
	filter, _, _, ok := bindArrowGroupCountLike(source.right, source.filters)
	if !ok || source.right.SnapshotArrow == nil || !source.right.SnapshotArrow.Strings[filter] {
		return nil, false, nil
	}

	keys, _, err := e.readProjectedIntegerKeyset(ctx, left, source.leftKey)
	if err != nil || keys == nil {
		return nil, err != nil, err
	}
	var cardinality int64
	for _, octet := range keys.bits {
		cardinality += int64(bits.OnesCount8(octet))
	}
	if cardinality != *left.SnapshotRows {
		return nil, false, nil
	}
	right, ok, err := e.readArrowProjectedLeftCounts(ctx, source.right, source.rightKey, source.value, source.filters)
	if !ok || err != nil {
		return nil, ok || err != nil, err
	}
	histogram, err := projectedCountHistogram(ctx, keys, right)
	if err != nil {
		return nil, true, err
	}
	out := make([]aggGroup, 0, len(histogram))
	for matches, rows := range histogram {
		out = append(out, aggGroup{rep: map[string]Value{field.Name: intValue(field.Type, matches)},
			results: map[*Func]Value{count: intValue(typeInt64, rows)}})
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.preaggregatedLeftJoin.Add(1)
		metrics.projectedLeftHistogramKeys.Add(cardinality)
	}
	return out, true, nil
}

func projectedCountHistogram(ctx context.Context, keys *segmentSemiKeys, right map[int64]int64) (map[int64]int64, error) {
	histogram := make(map[int64]int64)
	for i, octet := range keys.bits {
		if i%1024 == 0 {
			if err := cancelled(ctx); err != nil {
				return nil, err
			}
		}
		for octet != 0 {
			k := keys.lo + int64(8*i+bits.TrailingZeros8(octet))
			histogram[right[k]]++
			octet &= octet - 1
		}
	}
	return histogram, nil
}
