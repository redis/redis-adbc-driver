// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
)

const arrowRangeInputLimit = 32768

var errArrowRangeInputLimit = errors.New("Arrow range count input exceeds work limit")

type arrowRangeInput struct {
	probe      arrowRangeProbe
	pairProbe  arrowRangeProbe
	hasPair    bool
	copies     int64
	keys       []Value
	increments []int64
}

// The range command counts an inner branch by key without materializing its
// rows. Only a proved order-independent group reduction consumes the counts.
func (e *executor) arrowSegmentRangeAggregate(ctx context.Context, plan *selectPlan, wp wherePlan,
	aggs []*Func, params []Value,
) ([]aggGroup, bool, error) {
	if e.store == nil || plan.meta.join == nil || wp.none || !managedSegmentReadsAllowed(ctx) ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_RANGE_COUNT") {
		return nil, false, nil
	}
	direct, ok := e.store.client.(*directRedisClient)
	if !ok || !direct.segmentRangeCount {
		return nil, false, nil
	}
	bound, ok := e.bindArrowRangeCount(ctx, plan, wp, aggs)
	if !ok || !e.rangeCountDateGuards(ctx, plan.meta.join, bound.dateGuards) {
		return nil, false, nil
	}

	inventory := bound.inventory.view()
	fields, ok := e.rangeCountInventory(ctx, inventory, bound)
	if !ok {
		return nil, false, nil
	}
	buckets, warehouse, usable, err := e.rangeCountLookups(ctx, bound, inventory, params)
	if !usable || err != nil {
		return nil, usable, err
	}

	env := e.newEnv(ctx, plan.meta.types(), params)
	if direct.segmentJoinProjection && arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_RANGE_RETAINED_GROUPS") {
		if retained := e.bindArrowRangeRetainedGroups(ctx, plan, bound); retained != nil {
			inputs, probes, used, err := e.collectGroupedRangeInputs(ctx, bound, retained, env, params)
			if err != nil {
				return nil, used, err
			}
			if used {
				groups, handled, err := e.finishRangeCount(ctx, bound, env, inputs, probes, inventory, fields, buckets, warehouse)
				if handled && err == nil {
					if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
						metrics.segmentRangeRetainedGroups.Add(int64(len(inputs)))
					}
					e.diagnostics.setPhase("managed_arrow_segment_range_retained_groups")
				}
				if handled || err != nil {
					return groups, handled, err
				}
			}
		}
	}
	if arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_LEFT_PAIR_COUNT") {
		if pair := e.bindArrowLeftPairCount(ctx, plan, bound); pair != nil {
			candidate := *bound
			pruned := *bound.join
			pruned.items = pruned.items[:len(pruned.items)-1]
			candidate.join, candidate.leftPair = &pruned, pair
			if groups, used, err := e.executeRangeCount(ctx, &candidate, env, params, inventory, fields, buckets, warehouse); used || err != nil {
				return groups, used, err
			}
		}
	}
	return e.executeRangeCount(ctx, bound, env, params, inventory, fields, buckets, warehouse)
}

func (e *executor) executeRangeCount(ctx context.Context, bound *arrowRangeCountBinding, env *evalEnv, params []Value,
	inventory *tableMeta, fields arrowRangeCountPlan, buckets map[int64]int64, warehouse map[int64]Value,
) ([]aggGroup, bool, error) {
	inputs, probes, used, err := e.collectRangeCountInputs(ctx, bound, env, params)
	if !used || err != nil {
		return nil, used, err
	}
	return e.finishRangeCount(ctx, bound, env, inputs, probes, inventory, fields, buckets, warehouse)
}

func (e *executor) finishRangeCount(ctx context.Context, bound *arrowRangeCountBinding, env *evalEnv,
	inputs []arrowRangeInput, probes []arrowRangeProbe, inventory *tableMeta, fields arrowRangeCountPlan,
	buckets map[int64]int64, warehouse map[int64]Value,
) ([]aggGroup, bool, error) {
	if len(probes) == 0 || len(buckets) == 0 || len(warehouse) == 0 {
		return nil, true, snapshotOf(ctx).pin.valid(ctx)
	}
	matches, handled, err := e.readArrowRangeCounts(ctx, inventory, fields, probes, buckets)
	if !handled || err != nil {
		return nil, handled, err
	}
	if bound.leftPair != nil {
		if usable, err := e.readArrowLeftPairCounts(ctx, bound.leftPair, inputs); !usable || err != nil {
			return nil, usable, err
		}
	}
	groups, err := e.reduceRangeCounts(ctx, bound, env, inputs, probes, matches, warehouse)
	if errors.Is(err, errArrowRangeInputLimit) {
		return nil, false, nil
	}
	if err != nil {
		return nil, true, err
	}
	e.diagnostics.setPhase("managed_arrow_segment_range_count")
	if bound.leftPair != nil {
		e.diagnostics.setPhase("managed_arrow_segment_left_pair_count")
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.segmentRangeCountProbes.Add(int64(len(probes)))
		metrics.segmentRangeCountInputs.Add(int64(len(inputs)))
	}
	return groups, true, nil
}

func (e *executor) rangeCountInventory(ctx context.Context, inventory *tableMeta, bound *arrowRangeCountBinding) (arrowRangeCountPlan, bool) {
	var spec arrowRangeCountPlan
	seg := inventory.SnapshotArrow
	if !e.scalarCohortSource(ctx, inventory) || inventory.SnapshotOverlay || len(inventory.SnapshotSegments) != 0 ||
		seg == nil || seg.Data != snapshotDataID(inventory.prefix()) {
		return spec, false
	}
	for _, field := range []struct {
		name string
		wire *string
	}{{bound.inventoryItem, &spec.Key}, {bound.inventoryBucket, &spec.Bucket},
		{bound.inventoryQuantity, &spec.Quantity}, {bound.inventoryWarehouse, &spec.Group}} {
		col, ok := inventory.column(field.name)
		if !ok || !col.Type.Kind.isInteger() || col.Type.Alias != "" || col.MissingThrough != 0 || col.Encoding != "" {
			return spec, false
		}
		if scale, exists := seg.columnScale(col.field()); !exists || scale != 0 {
			return spec, false
		}
		*field.wire = col.field()
	}
	return spec, true
}

func (e *executor) rangeCountDateGuards(ctx context.Context, jp *joinPlan, guards []snowflakeDateGuard) bool {
	for _, guard := range guards {
		if guard.item < 0 || guard.item >= len(jp.items) {
			return false
		}
		view := jp.items[guard.item].view()
		col, ok := view.column(guard.col)
		if !ok || col.Type.Kind != KindDate || !e.scalarCohortSource(ctx, view) {
			return false
		}
		// Arrow persists DATE as the signed day coefficient.
		col.Type = typeInt64
		low, lok := projectedSnowflakeRange(view, col, false)
		high, hok := projectedSnowflakeRange(view, col, true)
		if !lok || !hok || !snowflakeDateShiftFits(low, guard.delta) || !snowflakeDateShiftFits(high, guard.delta) {
			return false
		}
	}
	return true
}

func (e *executor) rangeCountLookups(ctx context.Context, bound *arrowRangeCountBinding, inventory *tableMeta,
	params []Value,
) (map[int64]int64, map[int64]Value, bool, error) {
	dateSource, _ := inventory.column(bound.inventoryBucket)
	low, lok := projectedSnowflakeRange(inventory, dateSource, false)
	high, hok := projectedSnowflakeRange(inventory, dateSource, true)
	dateView := bound.date.view()
	dateKey, keyOK := dateView.column(bound.dateKey)
	if !lok || !hok || low > high || low <= -exactDoubleLimit || high >= exactDoubleLimit || !keyOK || !dateKey.Indexed {
		return nil, nil, false, nil
	}
	rangeWhere := andAll([]Expr{
		(snowflakeRangeDemand{target: &ColumnRef{Name: bound.dateKey}, op: ">="}).predicate(low),
		(snowflakeRangeDemand{target: &ColumnRef{Name: bound.dateKey}, op: "<="}).predicate(high),
	})
	dateRows, used, err := e.readArrowRangeLookup(ctx, dateView, bound.dateKey, bound.dateBucket, rangeWhere, params)
	if !used || err != nil {
		return nil, nil, used, err
	}
	buckets := make(map[int64]int64, len(dateRows))
	for key, value := range dateRows {
		if value.Null {
			continue
		}
		if !value.T.Kind.isInteger() {
			return nil, nil, false, nil
		}
		buckets[key] = value.I
	}
	var warehouseGroup string
	for _, ref := range bound.groupRefs {
		if strings.HasPrefix(ref.Name, bound.warehouse.prefix) {
			warehouseGroup = ref.Name
		}
	}
	if warehouseGroup == "" {
		return nil, nil, false, nil
	}
	warehouse, used, err := e.readArrowRangeLookup(ctx, bound.warehouse.view(), bound.warehouseKey, warehouseGroup, nil, params)
	return buckets, warehouse, used, err
}

func (e *executor) readArrowRangeLookup(ctx context.Context, view *tableMeta, key, value string,
	filter Expr, params []Value,
) (map[int64]Value, bool, error) {
	if !e.scalarCohortSource(ctx, view) {
		return nil, false, nil
	}
	wp, err := e.planWhere(ctx, filter, view, params)
	if err != nil {
		return nil, true, err
	}
	if wp.none {
		return map[int64]Value{}, true, nil
	}
	out := make(map[int64]Value)
	req := scanRequest{meta: view, where: wp, need: map[string]bool{key: true, value: true}}
	err = e.scanPages(ctx, req, params, func(rows []map[string]Value) error {
		for _, row := range rows {
			k, exists := row[key]
			v, present := row[value]
			if !exists || !present {
				return errArrowRangeInputLimit
			}
			if k.Null {
				continue
			}
			if _, duplicate := out[k.I]; duplicate || !k.T.Kind.isInteger() || len(out) >= arrowRangeMapLimit {
				return errArrowRangeInputLimit
			}
			out[k.I] = v
		}
		return nil
	})
	if errors.Is(err, errArrowRangeInputLimit) {
		return nil, false, nil
	}
	return out, true, err
}

func (e *executor) collectRangeCountInputs(ctx context.Context, bound *arrowRangeCountBinding,
	env *evalEnv, params []Value,
) ([]arrowRangeInput, []arrowRangeProbe, bool, error) {
	need := map[string]bool{bound.retainedItem: true, bound.retainedBucket: true, bound.retainedThreshold: true}
	if bound.leftPair != nil {
		for _, name := range bound.leftPair.inputs {
			need[name] = true
		}
	}
	for _, ref := range bound.groupRefs {
		if !strings.HasPrefix(ref.Name, bound.warehouse.prefix) {
			need[ref.Name] = true
		}
	}
	for _, call := range bound.aggregates {
		if !call.Star {
			columnRefs(call.Args[0], need)
		}
	}
	var inputs []arrowRangeInput
	distinct := make(map[arrowRangeProbe]struct{})
	handled, err := e.streamJoinPages(ctx, bound.join, need, bound.where, params, true, func(rows []map[string]Value) error {
		for _, row := range rows {
			if err := cancelled(ctx); err != nil {
				return err
			}
			item, hasItem := row[bound.retainedItem]
			bucket, hasBucket := row[bound.retainedBucket]
			threshold, hasThreshold := row[bound.retainedThreshold]
			if !hasItem || !hasBucket || !hasThreshold || item.Null || bucket.Null || threshold.Null {
				continue
			}
			if !item.T.Kind.isInteger() || !bucket.T.Kind.isInteger() || !threshold.T.Kind.isInteger() || len(inputs) >= arrowRangeInputLimit {
				return errArrowRangeInputLimit
			}
			p := arrowRangeProbe{item.I, bucket.I, threshold.I}
			distinct[p] = struct{}{}
			if len(distinct) > arrowRangeProbeLimit {
				return errArrowRangeInputLimit
			}
			input := arrowRangeInput{probe: p, copies: 1, keys: make([]Value, len(bound.groupRefs)), increments: make([]int64, len(bound.aggregates))}
			if bound.leftPair != nil {
				pair, nonNull, valid := bound.leftPair.collect(row)
				if !valid {
					return errArrowRangeInputLimit
				}
				input.pairProbe, input.hasPair = pair, nonNull
			}
			for i, ref := range bound.groupRefs {
				value, exists := row[ref.Name]
				if !exists {
					value = nullValue(env.types[ref.Name])
				}
				input.keys[i] = value
			}
			env.row = row
			for i, call := range bound.aggregates {
				if call.Star {
					input.increments[i] = 1
					continue
				}
				v, err := env.eval(call.Args[0])
				if err != nil {
					return err
				}
				if v.Null || !v.T.Kind.isInteger() || (v.I != 0 && v.I != 1) {
					return errArrowRangeInputLimit
				}
				input.increments[i] = v.I
			}
			inputs = append(inputs, input)
		}
		return nil
	})
	if errors.Is(err, errArrowRangeInputLimit) || (!handled && err == nil) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, true, err
	}
	probes := make([]arrowRangeProbe, 0, len(distinct))
	for p := range distinct {
		probes = append(probes, p)
	}
	slices.SortFunc(probes, compareArrowRangeProbes)
	return inputs, probes, true, nil
}

func (e *executor) reduceRangeCounts(ctx context.Context, bound *arrowRangeCountBinding, env *evalEnv,
	inputs []arrowRangeInput, probes []arrowRangeProbe, matches map[arrowRangeMatch]int64, warehouses map[int64]Value,
) ([]aggGroup, error) {
	type countedGroup struct {
		keys   []Value
		totals []int64
	}
	type warehouseCount struct {
		output Value
		count  int64
	}
	buckets := make(map[arrowRangeProbe][]warehouseCount)
	for match, count := range matches {
		if value, ok := warehouses[match.group]; ok {
			p := probes[match.probe]
			buckets[p] = append(buckets[p], warehouseCount{value, count})
		}
	}
	groups := make(map[string]*countedGroup)
	var ordered []*countedGroup
	warehouseSlot := -1
	for i, ref := range bound.groupRefs {
		if strings.HasPrefix(ref.Name, bound.warehouse.prefix) {
			warehouseSlot = i
		}
	}
	if warehouseSlot < 0 {
		return nil, errArrowRangeInputLimit
	}
	work := 0
	for _, input := range inputs {
		for _, match := range buckets[input.probe] {
			work++
			if work > 1<<20 {
				return nil, errArrowRangeInputLimit
			}
			if err := cancelled(ctx); err != nil {
				return nil, err
			}
			input.keys[warehouseSlot] = match.output
			key := rowKey(input.keys)
			group := groups[key]
			if group == nil {
				group = &countedGroup{keys: slices.Clone(input.keys), totals: make([]int64, len(bound.aggregates))}
				groups[key] = group
				ordered = append(ordered, group)
			}
			if match.count > math.MaxInt64/input.copies {
				return nil, errArrowRangeInputLimit
			}
			copies := match.count * input.copies
			for i, inc := range input.increments {
				if inc == 0 {
					continue
				}
				if group.totals[i] > math.MaxInt64-copies {
					return nil, errArrowRangeInputLimit
				}
				group.totals[i] += copies
			}
		}
	}
	types := make([]ColType, len(bound.aggregates))
	for i, call := range bound.aggregates {
		typ, err := inferType(call, env.types, e.paramTypes)
		if err != nil {
			return nil, err
		}
		types[i] = typ
	}
	out := make([]aggGroup, 0, len(ordered))
	for _, group := range ordered {
		rep := make(map[string]Value, len(bound.groupRefs))
		for i, ref := range bound.groupRefs {
			rep[ref.Name] = group.keys[i]
		}
		result := make(map[*Func]Value, len(bound.aggregates))
		for i, call := range bound.aggregates {
			count := group.totals[i]
			if call.Star {
				result[call] = intValue(typeInt64, count)
				continue
			}
			acc := exactSum{}
			acc.sum.SetInt64(count)
			value, err := acc.sumValue(types[i])
			if err != nil {
				return nil, err
			}
			result[call] = value
		}
		out = append(out, aggGroup{rep: rep, results: result})
	}
	return out, nil
}
