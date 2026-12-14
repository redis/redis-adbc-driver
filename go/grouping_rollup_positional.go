// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"os"
)

const positionalPrefixRollupOption = "REDIS_ARROW_POSITIONAL_NATIVE_ROLLUP"
const positionalPrefixRollupMaxRows = 64 * 1024

var errPositionalPrefixRollupBudget = errors.New("positional native rollup row budget")

type positionalPrefixRollup struct {
	rows [][]Value
}

func (e *executor) bindPositionalPrefixRollup(ctx context.Context, plan *selectPlan) *positionalPrefixRollup {
	if os.Getenv(positionalPrefixRollupOption) != "1" || e.retained != nil || e.gpuRequested ||
		e.store == nil || e.store.restrictedReader || e.rbac != nil || ctx.Value(retainedAllocationKey{}) != nil {
		return nil
	}
	return bindPositionalPrefixRollup(plan)
}

func bindPositionalPrefixRollup(plan *selectPlan) *positionalPrefixRollup {
	gp, sel := plan.grouping, plan.sel
	if gp == nil || gp.base == nil || gp.base.meta == nil || gp.base.meta.join == nil || len(gp.slots) < 2 || len(gp.slots) > 8 ||
		len(gp.aggs) != 1 || gp.aggs[0].fn.Name != "SUM" || gp.aggs[0].typ.Kind != KindDecimal ||
		len(gp.calls) != 0 || gp.having != nil || plan.windowed() || plan.distinct || plan.noRows ||
		len(plan.order) != 0 || len(plan.outerAggs) != 0 || len(plan.extraNeed) != 0 ||
		sel.Limit != nil || sel.Offset != nil || sel.LimitExpr != nil || sel.OffsetExpr != nil ||
		len(plan.items) != len(gp.slots)+1 {
		return nil
	}
	matches := func(item planItem, name string, typ ColType) bool {
		ref, ok := item.expr.(*ColumnRef)
		return ok && ref.Name == name && ref.Outer == 0 && ref.whole == nil &&
			ref.outerAgg == nil && ref.item == "" && item.typ == typ
	}
	for i, slot := range gp.slots {
		if !matches(plan.items[i], slot.name, slot.typ) {
			return nil
		}
	}
	agg := gp.aggs[0]
	if !matches(plan.items[len(gp.slots)], agg.name, agg.typ) {
		return nil
	}
	return &positionalPrefixRollup{}
}

// The admitted SELECT only reads every grouping output column in slot order.
// Emit those exact values in the ordinary positional result representation,
// retaining the existing checked SUM finalization and prefix merge.
func (p *positionalPrefixRollup) finish(ctx context.Context, gp *groupingPlan, env *evalEnv, groups []*rollupGroup, interned bool, maxRows int) error {
	var rows [][]Value
	width := len(gp.slots) + 1
	agg := gp.aggs[0]
	err := visitPrefixRollupLevels(ctx, gp, groups, interned, func(set []int, level []*rollupGroup) error {
		if len(level) > maxRows-len(rows) {
			return errPositionalPrefixRollupBudget
		}
		data := make([]Value, len(level)*width)
		for i, group := range level {
			if err := cancelled(ctx); err != nil {
				return err
			}
			row := data[i*width : (i+1)*width : (i+1)*width]
			copy(row, group.keys)
			for j := len(set); j < len(gp.slots); j++ {
				row[j] = nullValue(gp.slots[j].typ)
			}
			v, err := group.accs[0].result(env, agg.typ)
			if err != nil {
				return invalidArg(err)
			}
			row[len(gp.slots)] = v
			rows = append(rows, row)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := cancelled(ctx); err != nil {
		return err
	}
	p.rows = rows
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.positionalNativeRollupRows.Add(int64(len(rows)))
	}
	return nil
}
