// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"math"
	"math/big"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
)

const (
	weightedRollupGroups = 4096
	weightedRollupKeys   = 1024
	weightedRollupAvgs   = 8
)

type weightedRollupPlan struct {
	native *selectPlan
	tail   *tableMeta
	key    string
	field  string
	avgs   []*Func
}

func (e *executor) reduceWeightedAverageRollup(ctx context.Context, gp *groupingPlan, wp wherePlan, params []Value) ([]map[string]Value, bool, error) {
	if os.Getenv("REDIS_ARROW_WEIGHTED_AVERAGE_ROLLUP") != "1" || wp.none || wp.keys != nil ||
		!exprEqual(arrowWherePredicate(wp), gp.base.sel.Where) || len(params) != 0 ||
		!e.managedSegmentStarAvailable(ctx) || !e.store.client.(*directRedisClient).segmentRangeCount {
		return nil, false, nil
	}
	bound := e.bindWeightedRollup(ctx, gp)
	if bound == nil {
		return nil, false, nil
	}
	capture := projectedRollupAverage{plan: bound.native, groupLimit: weightedRollupGroups}
	_, used, err := e.arrowSegmentTableJoin(context.WithValue(ctx, projectedRollupAverageKey{}, &capture),
		bound.native, wherePlan{residual: bound.native.sel.Where}, bound.avgs, nil)
	if err != nil || !used {
		return nil, used, err
	}

	keys := make([]int64, 0, len(capture.groups))
	for _, group := range capture.groups {
		key, ok := group.rep[bound.key]
		if !ok || !key.T.Kind.isInteger() || !key.Null && key.I == math.MaxInt64 {
			return nil, false, nil
		}
		if !key.Null {
			keys = append(keys, key.I)
		}
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	if len(keys) > weightedRollupKeys {
		return nil, false, nil
	}
	counts, work, rangeNanos, used, err := e.readWeightedRollupCounts(ctx, bound, keys)
	if err != nil || !used {
		return nil, used, err
	}
	groups, exact, err := weightedRollupStates(ctx, gp, bound.key, capture.groups, counts)
	if err != nil || !exact {
		return nil, err != nil, err
	}
	// Remove the extra key before finalization. Multiple demographics keys
	// can contribute to one original deepest group.
	groups, err = mergeRollupGroups(ctx, groups, len(gp.slots), gp.aggs)
	if err != nil {
		return nil, true, err
	}
	rows, err := finishPrefixRollup(ctx, gp, e.newEnv(ctx, gp.base.meta.types(), nil), groups)
	if err == nil {
		if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
			m.weightedAverageRollupPlans.Add(1)
			m.weightedAverageRollupKeys.Add(int64(len(keys)))
			m.weightedAverageRollupGroups.Add(int64(len(groups)))
			m.weightedRollupRangeCommands.Add(work.commands)
			m.weightedRollupRangeExchanges.Add(work.exchanges)
			m.weightedRollupRangeNanos.Add(rangeNanos)
			work.report(m)
		}
	}
	return rows, true, err
}

func (e *executor) bindWeightedRollup(ctx context.Context, gp *groupingPlan) *weightedRollupPlan {
	base := gp.base
	jp := base.meta.join
	if jp == nil || len(jp.items) != arrowTableJoinV3MaxRelations+1 || len(jp.merged) != 0 ||
		len(jp.unseen) != 0 || len(base.sel.Joins) != len(jp.items)-1 || len(gp.slots) != 4 || len(gp.aggs) < 2 || len(gp.aggs) > weightedRollupAvgs {
		return nil
	}
	for i, item := range jp.items {
		m := item.base
		if (item.kind != "" && item.kind != "INNER" && item.kind != "CROSS") || (i > 0 && !item.comma) ||
			item.on != nil || item.nullable || item.natural || len(item.using) != 0 || item.lateral != nil ||
			item.isolated || len(item.scopeRels) != 0 || !e.scalarCohortSource(ctx, m) ||
			m.SnapshotOverlay || len(m.SnapshotSegments) != 0 || m.SnapshotArrow == nil ||
			m.SnapshotArrow.Data != snapshotDataID(m.prefix()) {
			return nil
		}
	}

	where := conjuncts(base.sel.Where, nil)
	var bound *weightedRollupPlan
	for i, item := range jp.items[1:] {
		i++ // The first FROM item stays in the lowered query.
		m := item.base
		if !slices.ContainsFunc(jp.items, func(other *joinItem) bool {
			return other != item && sameSemiTable(m, other.base) && slices.Equal(m.Columns, other.base.Columns)
		}) {
			continue
		}
		edge, key, field, ok := weightedRollupTailEdge(base.meta, item, where)
		if !ok || m.SnapshotArrow.Filter != field || len(m.SnapshotArrow.Pages) > 64 {
			continue
		}
		if slices.ContainsFunc(gp.slots, func(slot groupingSlot) bool {
			return referencesWeightedRollupTail(slot.expr, item.prefix)
		}) {
			continue
		}
		avgs := make([]*Func, 0, len(gp.aggs))
		for _, agg := range gp.aggs {
			if referencesWeightedRollupTail(agg.fn, item.prefix) {
				break
			}
			lowered, ok := weightedRollupAverageInput(base.meta, agg.fn)
			if !ok {
				break
			}
			avgs = append(avgs, lowered)
		}
		if len(avgs) != len(gp.aggs) {
			continue
		}
		if bound != nil {
			return nil
		}

		filters := slices.Clone(where)
		filters = slices.Delete(filters, edge, edge+1)
		native := gp.setPlan(gp.sets[0], nil)
		native.sel.Where = andAll(filters)
		native.sel.Joins = slices.Delete(slices.Clone(native.sel.Joins), i-1, i)
		native.sel.GroupBy = append(native.sel.GroupBy, &ColumnRef{Name: key.Name})
		native.items = append(native.items[:len(gp.slots)],
			planItem{expr: &ColumnRef{Name: key.Name}, name: key.Name, typ: key.Type})
		for j, f := range avgs {
			native.items = append(native.items, planItem{expr: f, name: gp.aggs[j].name, typ: gp.aggs[j].typ})
		}
		meta := *base.meta
		meta.Columns = slices.DeleteFunc(slices.Clone(meta.Columns), func(col columnMeta) bool {
			return strings.HasPrefix(col.Name, item.prefix)
		})
		meta.join = &joinPlan{items: slices.Delete(slices.Clone(jp.items), i, i+1)}
		native.meta = &meta
		bound = &weightedRollupPlan{native: native, tail: m, key: key.Name, field: field, avgs: avgs}
	}
	return bound
}

func referencesWeightedRollupTail(expr Expr, prefix string) bool {
	refs := map[string]bool{}
	columnRefs(expr, refs)
	for name := range refs {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

func weightedRollupTailEdge(meta *tableMeta, tail *joinItem, where []Expr) (int, columnMeta, string, bool) {
	at := -1
	var key columnMeta
	var field string
	view := tail.view()
	for i, term := range where {
		if !referencesWeightedRollupTail(term, tail.prefix) {
			continue
		}
		eq, ok := term.(*Binary)
		if at >= 0 || !ok || eq.nested || eq.Op != "=" {
			return 0, key, "", false
		}
		left, leftOK := arrowFixedColumn(meta, eq.L)
		right, rightOK := arrowFixedColumn(meta, eq.R)
		if !leftOK || !rightOK || left.Type != right.Type || !left.Type.Kind.isInteger() {
			return 0, key, "", false
		}
		if strings.HasPrefix(right.Name, tail.prefix) {
			left, right = right, left
		}
		physical, found := view.column(left.Name)
		if !found || strings.HasPrefix(right.Name, tail.prefix) || physical.Encoding != "" {
			return 0, key, "", false
		}
		scale, projected := tail.base.SnapshotArrow.columnScale(physical.field())
		if !projected || scale != 0 {
			return 0, key, "", false
		}
		at, key, field = i, right, physical.field()
	}
	return at, key, field, at >= 0
}

func weightedRollupAverageInput(meta *tableMeta, fn *Func) (*Func, bool) {
	if fn.Name != "AVG" || len(fn.Args) != 1 || fn.Star || fn.Filter != nil || fn.Distinct ||
		fn.WithinGroup || len(fn.OrderBy) != 0 {
		return nil, false
	}
	cast, ok := fn.Args[0].(*Cast)
	if !ok || cast.OnError != nil || cast.T.Kind != KindDecimal || cast.T.Alias != "" ||
		cast.T.Precision <= 0 || cast.T.Precision > 34 || cast.T.Scale < 0 || cast.T.Scale > 18 {
		return nil, false
	}
	col, ok := arrowFixedColumn(meta, cast.X)
	if !ok {
		return nil, false
	}
	for _, item := range meta.join.items {
		view := item.view()
		if input, ok := view.column(col.Name); ok && weightedRollupCastFits(item.base, input, cast.T) {
			copy := *fn
			copy.Args = []Expr{cast.X}
			return &copy, true
		}
	}
	return nil, false
}

func weightedRollupCastFits(meta *tableMeta, input columnMeta, target ColType) bool {
	p := meta.SnapshotArrow
	source := input.Type
	scale, present := p.columnScale(input.field())
	if !present || scale != source.Scale || input.Encoding != "" || source.Alias != "" {
		return false
	}
	if source.Kind == KindDecimal {
		return source.Precision > 0 && scale >= 0 && scale <= target.Scale &&
			source.Precision-scale <= target.Precision-target.Scale
	}
	digits := target.Precision - target.Scale
	if !source.Kind.isInteger() || scale != 0 || digits <= 0 {
		return false
	}
	limit := int64(math.MaxInt64)
	if digits < 19 {
		limit = pow10(digits).Int64() - 1
	}
	pages, err := p.allPages(*meta.SnapshotRows)
	if err != nil {
		return false
	}
	for _, page := range pages {
		bounds := p.Pages[page]
		limits, known := bounds.IntegerBounds[input.field()]
		if p.Filter == input.field() {
			limits, known = arrowSegmentIntegerBounds{Min: bounds.Min, Max: bounds.Max}, bounds.HasFilter
		}
		if !known || limits.Min < -limit || limits.Max > limit {
			return false
		}
	}
	return true
}

func (e *executor) readWeightedRollupCounts(ctx context.Context, bound *weightedRollupPlan, keys []int64) (map[int64]int64, arrowRangeCountWork, int64, bool, error) {
	if len(keys) == 0 {
		return nil, arrowRangeCountWork{}, 0, true, nil
	}
	probes := make([]arrowRangeProbe, len(keys))
	for i, k := range keys {
		probes[i] = arrowRangeProbe{key: k, bucket: k, threshold: k + 1}
	}
	field := bound.field
	start := time.Now()
	matches, work, used, err := e.readArrowRangeCountWork(ctx, bound.tail,
		arrowRangeCountPlan{Key: field, Bucket: field, Quantity: field, Group: field}, probes, nil,
		os.Getenv("REDIS_ARROW_WEIGHTED_ROLLUP_RANGE_PIPELINE") == "1")
	elapsed := time.Since(start).Nanoseconds()
	// RANGECOUNT needs its own command grant. Refuse this optional
	// lowering when that grant is absent and let the original SQL run.
	var status adbc.Error
	if errors.As(err, &status) && status.Code == adbc.StatusUnauthorized {
		return nil, arrowRangeCountWork{}, 0, false, nil
	}
	if err != nil || !used {
		return nil, arrowRangeCountWork{}, 0, used, err
	}
	counts := make(map[int64]int64, len(matches))
	remaining := *bound.tail.SnapshotRows
	for match, n := range matches {
		if match.probe < 0 || match.probe >= len(keys) || match.group != keys[match.probe] || n <= 0 || n > remaining {
			return nil, arrowRangeCountWork{}, 0, false, nil
		}
		remaining -= n
		counts[match.group] = n
	}
	return counts, work, elapsed, true, nil
}

func weightedRollupStates(ctx context.Context, gp *groupingPlan, key string, partials []*arrowFixedGroupState,
	counts map[int64]int64) ([]*rollupGroup, bool, error) {
	groups := make([]*rollupGroup, 0, len(partials))
	var totals [weightedRollupAvgs]int64
	for _, partial := range partials {
		if err := cancelled(ctx); err != nil {
			return nil, false, err
		}
		id := partial.rep[key]
		copies := counts[id.I]
		if id.Null || copies == 0 {
			continue
		}
		keys := make([]Value, len(gp.slots))
		for i, slot := range gp.slots {
			v, ok := partial.rep[slot.name]
			if !ok {
				return nil, false, nil
			}
			keys[i] = v
		}
		if copies < 0 || len(partial.accs) != len(gp.aggs) {
			return nil, false, nil
		}
		g := newRollupGroup(keys, gp.aggs)
		factor := big.NewInt(copies)
		for i, source := range partial.accs {
			from, to := source.sum, g.accs[i].sum
			if from == nil || source.count < 0 || source.count != from.n || from.nan != 0 || from.inf != 0 ||
				from.ninf != 0 || source.count > (math.MaxInt64-totals[i])/copies {
				return nil, false, nil
			}
			g.accs[i].count = source.count * copies
			totals[i] += g.accs[i].count
			to.n, to.scale, to.exp = g.accs[i].count, from.scale, from.exp
			to.sum.Mul(&from.sum, factor)
		}
		groups = append(groups, g)
	}
	return groups, true, nil
}
