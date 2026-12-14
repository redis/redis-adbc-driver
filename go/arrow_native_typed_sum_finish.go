// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math/big"
	"time"

	"github.com/apache/arrow-go/v18/arrow/decimal128"
)

type nativeTypedSumFinish struct {
	subtotal groupedHavingSubtotal
	keyType  ColType
	sumType  ColType
	keySlot  int
}

func (e *executor) bindNativeTypedSumFinish(ctx context.Context, plan *selectPlan, key columnMeta,
	result ColType, aggs []*Func) (nativeTypedSumFinish, bool) {
	var finish nativeTypedSumFinish
	if !arrowProfileOptimization(ctx, "REDIS_ARROW_NATIVE_TYPED_SUM_FINISH") || len(plan.items) != 2 ||
		plan.grouping != nil || plan.distinct || len(plan.distinctOn) != 0 || plan.sel.Distinct ||
		len(plan.sel.DistinctOn) != 0 || plan.windowed() || plan.hasSetReturning() ||
		len(plan.outerAggs) != 0 || len(plan.extraNeed) != 0 || len(plan.order) != 1 ||
		!plan.order[0].desc || !exprEqual(plan.order[0].expr, aggs[0]) ||
		plan.sel.Limit != nil || plan.sel.Offset != nil || plan.sel.LimitExpr != nil || plan.sel.OffsetExpr != nil {
		return finish, false
	}
	having, ok := plan.having.(*Binary)
	if !ok || having.nested || having.Op != ">" {
		return finish, false
	}
	bound, ok := e.bindGroupedHavingSubtotal(ctx, plan)
	if !ok || bound.result != result || !exprEqual(bound.outer, aggs[0]) {
		return finish, false
	}
	for i, item := range plan.items {
		ref, ok := arrowComputeColumn(item.expr)
		if ok && ref.Name == key.Name && item.typ == key.Type &&
			plan.items[1-i].typ == result && exprEqual(plan.items[1-i].expr, aggs[0]) {
			return nativeTypedSumFinish{subtotal: bound, keyType: key.Type, sumType: result, keySlot: i}, true
		}
	}
	return finish, false
}

// A signed integer coefficient exceeds the SQL threshold exactly when it
// exceeds the floor of that threshold expressed at the coefficient scale.
func nativeSumFloor(v Value, scale int32) (*big.Int, bool) {
	if v.Null || v.T.Kind != KindDecimal || v.D == nil || v.T.Scale < 0 || v.T.Scale > 76 ||
		scale < 0 || scale > 18 {
		return nil, false
	}
	floor := new(big.Int).Set(v.D)
	if v.T.Scale > scale {
		floor.Div(floor, pow10(v.T.Scale-scale))
	} else if v.T.Scale < scale {
		floor.Mul(floor, pow10(scale-v.T.Scale))
	}
	return floor, true
}

func compareNativeSumCoefficients(left, right *compactFixedCoefficient) int {
	if left.wide == nil && right.wide == nil {
		return left.small.Cmp(right.small)
	}
	if left.wide == nil {
		return -right.wide.Cmp(left.small.BigInt())
	}
	if right.wide == nil {
		return left.wide.Cmp(right.small.BigInt())
	}
	return left.wide.Cmp(right.wide)
}

func (f nativeTypedSumFinish) threshold(ctx context.Context, e *executor, groups []nativeTypedSumGroup,
	params []Value) (Value, bool, bool, error) {
	sq := f.subtotal.subquery
	e.ensureCache()
	if rows, ok := e.cache.sub[sq]; ok {
		if len(rows) == 1 && len(rows[0]) == 1 {
			return rows[0][0], true, false, nil
		}
		return Value{}, false, false, nil
	}
	var total compactFixedCoefficient
	for i := range groups {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return Value{}, false, false, err
		}
		total.merge(&groups[i].sum)
	}
	// Evaluate the original scalar multiplication so SQL precision and
	// range checks run exactly as in ordinary grouped subtotal reuse.
	env := e.newEnv(ctx, f.subtotal.types, params)
	env.aggs = map[*Func]Value{f.subtotal.sum: total.value(f.subtotal.result)}
	row, err := evalItems(env, sq.plan.items)
	if err != nil || len(row) != 1 {
		return Value{}, false, false, nil
	}
	return row[0], true, true, nil
}

func (f nativeTypedSumFinish) rows(ctx context.Context, e *executor, groups []nativeTypedSumGroup,
	params []Value) ([][]Value, bool, error) {
	if len(groups) == 0 {
		return make([][]Value, 0), true, nil
	}
	phase := nativeGroupPhaseMetrics(ctx)
	var started time.Time
	var subtotal, having time.Duration
	if phase != nil {
		started = time.Now()
	}
	threshold, ok, reused, err := f.threshold(ctx, e, groups, params)
	if err != nil || !ok {
		return nil, false, err
	}
	if phase != nil {
		subtotal = time.Since(started)
		started = time.Now()
	}
	if threshold.Null {
		if phase != nil {
			phase.nativeGroupSubtotalNanos.Add(subtotal.Nanoseconds())
		}
		if reused {
			recordNativeTypedSubtotal(ctx)
		}
		return make([][]Value, 0), true, nil
	}
	floor, ok := nativeSumFloor(threshold, f.sumType.Scale)
	if !ok {
		return nil, false, nil
	}
	cutoff := compactFixedCoefficient{wide: floor}
	if floor.BitLen() <= 127 {
		cutoff = compactFixedCoefficient{small: decimal128.FromBigInt(floor)}
	}
	order := make([]int, 0, len(groups))
	for i := range groups {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, false, err
		}
		sum := &groups[i].sum
		if sum.present && compareNativeSumCoefficients(sum, &cutoff) > 0 {
			order = append(order, i)
		}
	}
	if phase != nil {
		having = time.Since(started)
		started = time.Now()
	}
	if err := sortSlice(ctx, order, func(i, j int) bool {
		a, b := order[i], order[j]
		cmp := compareNativeSumCoefficients(&groups[a].sum, &groups[b].sum)
		return cmp > 0 || cmp == 0 && a < b
	}); err != nil {
		return nil, false, err
	}
	values := make([]Value, 2*len(order))
	rows := make([][]Value, len(order))
	for row, index := range order {
		if err := fixedJoinCheckpoint(ctx, row); err != nil {
			return nil, false, err
		}
		group := &groups[index]
		out := values[2*row : 2*row+2 : 2*row+2]
		out[f.keySlot] = group.keyValue(f.keyType)
		out[1-f.keySlot] = group.sum.value(f.sumType)
		rows[row] = out
	}
	if phase != nil {
		phase.nativeGroupOutputNanos.Add(time.Since(started).Nanoseconds())
		phase.nativeGroupSubtotalNanos.Add(subtotal.Nanoseconds())
		phase.nativeGroupHavingNanos.Add(having.Nanoseconds())
	}
	if reused {
		recordNativeTypedSubtotal(ctx)
	}
	return rows, true, nil
}

func recordNativeTypedSubtotal(ctx context.Context) {
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.reusedGroupedHavingSubtotal.Add(1)
	}
}
