// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"strings"
)

const materializedMaxJoinOption = "REDIS_ARROW_MATERIALIZED_MAX_JOIN"
const materializedMaxJoinRows = 4096
const materializedMaxJoinKeys = 32

// The already materialized input can finish its original MAX filter before
// a broad stored scan. Keep the ordinary join order's native count and use
// the same index and authoritative row fetch with a necessary integer union.
func (e *executor) tryMaterializedMaxJoin(ctx context.Context, jp *joinPlan, steps []joinStep, views []*tableMeta, wps []wherePlan, need map[string]bool, env *evalEnv, params []Value) ([]map[string]Value, bool, error) {
	if !arrowProfileOptimization(ctx, materializedMaxJoinOption) || e.planOnly || e.gpu != nil || e.outer != nil ||
		e.store == nil || e.store.flexEnabled() || e.store.restrictedReader || len(e.dmlSnapshots) != 0 ||
		len(jp.items) != 2 || len(jp.merged) != 0 || len(steps) != 2 ||
		steps[0].kind != "" || len(steps[0].conds) != 0 || steps[1].kind != "INNER" || len(steps[1].conds) != 1 {
		return nil, false, nil
	}
	first, second := steps[0].item, steps[1].item
	stored, mem := jp.items[first], jp.items[second]
	scope := snapshotOf(ctx)
	if !e.publishedJoinSource(ctx, stored.base) || scope.partition || stored.base.SnapshotOverlay ||
		len(stored.base.SnapshotSegments) != 0 || *stored.base.SnapshotRows < 4*materializedMaxJoinKeys ||
		!mem.base.isMem || mem.base.lazy != nil || mem.base.group != nil || mem.base.view != nil ||
		mem.base.join != nil || mem.base.sourceKeys != nil || mem.base.memLen() == 0 || mem.base.memLen() > materializedMaxJoinRows ||
		stored.nullable || mem.nullable || mem.isolated || need[stored.tag] || need[mem.tag] ||
		wps[first].query != "*" || wps[first].keys != nil || wps[first].residual != nil || !sameMaterializedMax(mem, wps[second].residual) {
		return nil, false, nil
	}

	eq, ok := steps[1].conds[0].(*Binary)
	if !ok || eq.Op != "=" {
		return nil, false, nil
	}
	a, aok := eq.L.(*ColumnRef)
	b, bok := eq.R.(*ColumnRef)
	if !aok || !bok || a.Outer != 0 || b.Outer != 0 || a.whole != nil || b.whole != nil {
		return nil, false, nil
	}
	if strings.HasPrefix(b.Name, stored.prefix) {
		a, b = b, a
	}
	physicalKey, pok := views[first].column(a.Name)
	localKey, lok := views[second].column(b.Name)
	if !pok || !lok || !physicalKey.Indexed || !simpleName(physicalKey.field()) ||
		!physicalKey.Type.Kind.isInteger() || physicalKey.Type.Alias != "" || localKey.Type != physicalKey.Type {
		return nil, false, nil
	}
	_, rows, err := e.scanJoinItem(ctx, mem, scanRequest{meta: views[second], where: wps[second]}, params)
	if err != nil {
		// Still visit the stored input in the original order if this attempt
		// could not finish its local filter. Cancellation remains authoritative.
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		return nil, false, nil
	}
	keys := make([]Value, 0, min(len(rows), materializedMaxJoinKeys))
	seen := make(map[int64]bool, cap(keys))
	for _, row := range rows {
		v, ok := row[b.Name]
		if !ok || v.T != physicalKey.Type || v.I <= -exactDoubleLimit || v.I >= exactDoubleLimit {
			return nil, false, nil
		}
		if v.Null || seen[v.I] {
			continue
		}
		if len(keys) == materializedMaxJoinKeys {
			return nil, false, nil
		}
		seen[v.I] = true
		keys = append(keys, v)
	}
	if len(keys) == 0 {
		return nil, false, nil
	}
	query, ok := unionQuery(physicalKey, keys, e.zone())
	if !ok || query == noMatchQuery {
		return nil, false, nil
	}
	storedNeed := make(map[string]bool)
	for name := range need {
		if strings.HasPrefix(name, stored.prefix) {
			storedNeed[name] = true
		}
	}
	wp := wps[first]
	wp.query = query
	_, candidates, err := e.scanJoinItem(ctx, stored, scanRequest{meta: views[first], where: wp, need: storedNeed}, params)
	if err != nil {
		return nil, true, err
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.materializedMaxJoinKeys.Add(int64(len(keys)))
	}
	out, err := e.joinRows(env, "INNER", candidates, rows, []equiPair{{left: a, right: b}}, nil)
	return out, true, err
}

// Admit only a direct exact numeric comparison with MAX of the same column
// and the same already materialized relation. This excludes correlated work,
// user expressions, and aggregates whose evaluation depends on row order.
func sameMaterializedMax(it *joinItem, expr Expr) bool {
	r, op, value, ok := comparison(expr)
	sq, scalar := value.(*Subquery)
	if !ok || op != "=" || !scalar || sq.Kind != SubqueryScalar || sq.correlated || sq.plan == nil {
		return false
	}
	plan := sq.plan
	if plan.meta != it.base || !plan.aggregate || plan.noRows || plan.setop != nil || plan.grouping != nil ||
		plan.having != nil || plan.windowed() || plan.distinct || len(plan.distinctOn) != 0 || len(plan.order) != 0 ||
		len(plan.items) != 1 || len(plan.outerAggs) != 0 {
		return false
	}
	sel := plan.sel
	if sel == nil || sel.Where != nil || len(sel.GroupBy) != 0 || sel.Limit != nil || sel.Offset != nil ||
		sel.LimitExpr != nil || sel.OffsetExpr != nil {
		return false
	}
	fn, ok := plan.items[0].expr.(*Func)
	if !ok || fn.Name != "MAX" || len(fn.Args) != 1 || fn.Filter != nil || fn.Distinct ||
		fn.Star || fn.WithinGroup || len(fn.OrderBy) != 0 {
		return false
	}
	c, ok := fn.Args[0].(*ColumnRef)
	if !ok || c.Outer != 0 || c.whole != nil || r.whole != nil || r.Name != it.prefix+c.Name {
		return false
	}
	col, ok := it.base.column(c.Name)
	return ok && col.Type.Alias == "" && (col.Type.Kind.isInteger() || col.Type.Kind == KindDecimal)
}
