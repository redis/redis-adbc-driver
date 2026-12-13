// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"slices"

	"github.com/apache/arrow-adbc/go/adbc"
)

type arrowLeftPairCount struct {
	source *tableMeta
	fields arrowRangeCountPlan
	inputs [2]string
}

// The last LEFT JOIN can be factored only when its rows affect multiplicity
// alone. The range binder has already proved the surviving joins and the
// count/indicator aggregates safe to reorder.
func (e *executor) bindArrowLeftPairCount(ctx context.Context, plan *selectPlan, bound *arrowRangeCountBinding) *arrowLeftPairCount {
	last := len(bound.join.items) - 1
	if last < 1 {
		return nil
	}
	leaf := bound.join.items[last]
	if plan.meta.join.items[len(plan.meta.join.items)-1].prefix != leaf.prefix ||
		leaf.kind != "LEFT" || !leaf.nullable || leaf.comma || leaf.natural || leaf.usingOn != nil ||
		len(leaf.using) != 0 || leaf.lateral != nil || len(leaf.extra)+len(leaf.pushed) != 0 {
		return nil
	}
	source := leaf.view()
	projection := source.SnapshotArrow
	if !e.scalarCohortSource(ctx, source) || source.SnapshotOverlay || len(source.SnapshotSegments) != 0 ||
		projection == nil || projection.Data != snapshotDataID(source.prefix()) {
		return nil
	}
	leafNames := map[string]bool{leaf.tag: true}
	for _, col := range source.scanColumns() {
		leafNames[col.Name] = true
	}
	safe := func(expr Expr) bool {
		valid := true
		walkExpr(expr, func(x Expr) {
			switch v := x.(type) {
			case *Subquery:
				valid = false
			case *ColumnRef:
				if v.Outer != 0 || v.whole != nil || leafNames[v.Name] {
					valid = false
				}
			}
		})
		return valid
	}
	if !safe(bound.where) {
		return nil
	}
	for _, item := range plan.items {
		if !safe(item.expr) {
			return nil
		}
	}
	for _, item := range plan.order {
		if !safe(item.expr) {
			return nil
		}
	}
	for _, expr := range plan.sel.GroupBy {
		if !safe(expr) {
			return nil
		}
	}
	for _, call := range bound.aggregates {
		if !safe(call) {
			return nil
		}
	}
	// Also check the original join to cover predicates moved by the first
	// range binding. The fact or an earlier join must own each input key.
	retained := make(map[string]columnMeta)
	for _, item := range bound.join.items[:last] {
		for _, col := range item.view().scanColumns() {
			retained[col.Name] = col
		}
	}
	for _, item := range plan.meta.join.items {
		if (item.prefix != leaf.prefix && !safe(item.on)) || !safe(andAll(item.extra)) || !safe(andAll(item.pushed)) {
			return nil
		}
	}
	terms := conjuncts(leaf.on, nil)
	if len(terms) != 2 {
		return nil
	}
	out := &arrowLeftPairCount{source: source}
	var stored [2]columnMeta
	for i, expr := range terms {
		t, ok := arrowRangeCountComparison(expr)
		if !ok || t.op != "=" {
			return nil
		}
		if !leafNames[t.left] {
			t = t.reversed()
		}
		right, found := retained[t.right]
		left, ok := arrowIntegerField(source, t.left)
		if !ok || !found || !right.Type.Kind.isInteger() || right.MissingThrough != 0 ||
			left.Type.Alias != "" || right.Type.Alias != "" || left.Encoding != "" || right.Encoding != "" {
			return nil
		}
		if scale, ok := projection.columnScale(left.field()); !ok || scale != 0 {
			return nil
		}
		stored[i], out.inputs[i] = left, right.Name
	}
	if stored[0].Name == stored[1].Name || out.inputs[0] == out.inputs[1] {
		return nil
	}
	if projection.Filter == stored[1].field() {
		stored[0], stored[1] = stored[1], stored[0]
		out.inputs[0], out.inputs[1] = out.inputs[1], out.inputs[0]
	}
	out.fields.Key, out.fields.Bucket = stored[0].field(), stored[1].field()
	out.fields.Group = out.fields.Key
	// Reuse the strict range operator as an equality count. Its quantity
	// must be a non-NULL equality key with a complete maximum below the
	// sentinel, or an otherwise matching MaxInt64 row could disappear.
	for _, col := range stored {
		if high, complete := projectedSnowflakeRange(source, col, true); complete && high < math.MaxInt64 {
			out.fields.Quantity = col.field()
			return out
		}
	}
	return nil
}

func (b *arrowLeftPairCount) collect(row map[string]Value) (arrowRangeProbe, bool, bool) {
	key, first := row[b.inputs[0]]
	bucket, second := row[b.inputs[1]]
	if !first || !second {
		return arrowRangeProbe{}, false, false
	}
	if key.Null || bucket.Null {
		return arrowRangeProbe{}, false, true // NULL never equals a return key.
	}
	if !key.T.Kind.isInteger() || !bucket.T.Kind.isInteger() {
		return arrowRangeProbe{}, false, false
	}
	return arrowRangeProbe{key.I, bucket.I, math.MaxInt64}, true, true
}

func (e *executor) readArrowLeftPairCounts(ctx context.Context, b *arrowLeftPairCount, inputs []arrowRangeInput) (bool, error) {
	distinct := make(map[arrowRangeProbe]struct{})
	for _, input := range inputs {
		if input.hasPair {
			distinct[input.pairProbe] = struct{}{}
		}
	}
	if len(distinct) == 0 {
		return true, nil
	}
	if len(distinct) > arrowRangeProbeLimit {
		return false, nil
	}
	probes := make([]arrowRangeProbe, 0, len(distinct))
	for probe := range distinct {
		probes = append(probes, probe)
	}
	slices.SortFunc(probes, compareArrowRangeProbes)
	counts, used, err := e.readArrowRangeCounts(ctx, b.source, b.fields, probes, nil)
	if !used || err != nil {
		return used, err
	}
	weights := make(map[arrowRangeProbe]int64, len(counts))
	for match, count := range counts {
		p := probes[match.probe]
		if match.group != p.key {
			return true, errorf(adbc.StatusInvalidData, "invalid Arrow left pair count group")
		}
		weights[p] = count
	}
	for i := range inputs {
		if inputs[i].hasPair {
			inputs[i].copies = max(1, weights[inputs[i].pairProbe])
		}
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.segmentLeftPairCountProbes.Add(int64(len(probes)))
	}
	return true, nil
}
