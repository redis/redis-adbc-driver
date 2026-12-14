// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"slices"
	"time"
)

const projectedUnionProofRows = 4096

type projectedUnionOperands struct {
	source     *joinItem
	filter     Expr
	filterCol  columnMeta
	candidates []columnMeta
	output     []columnMeta
	operands   []columnMeta
	orderKey   columnMeta
}

type projectedUnionConstant struct {
	pin         *snapshotPin
	source      *tableMeta
	filter      Expr
	columns     []columnMeta
	column      columnMeta
	value       Value
	orderKey    columnMeta
	orderUnique bool
}

// The V4 join can return the operands of a net value as groups. Proving
// that one projected dimension value is constant leaves eight group slots.
func bindProjectedUnionOperands(leaf *selectPlan) (projectedUnionOperands, bool) {
	var bound projectedUnionOperands
	if !streamableSetRows(leaf) || leaf.meta.join == nil || len(leaf.items) != 7 {
		return bound, false
	}
	join := leaf.meta.join.items
	if len(join) != 4 || join[1].kind != "INNER" || join[2].kind != "INNER" || join[3].kind != "LEFT" {
		return bound, false
	}
	fact, returns := join[0].view(), join[3].view()
	for _, item := range leaf.items[:5] {
		c, ok := arrowFixedColumn(leaf.meta, item.expr)
		if !ok || !c.Type.Kind.isInteger() {
			return bound, false
		}
		bound.output = append(bound.output, c)
	}
	for _, item := range leaf.items[5:] {
		sub, ok := item.expr.(*Binary)
		if !ok || sub.Op != "-" || sub.nested {
			return bound, false
		}
		a, factOK := arrowFixedColumn(fact, sub.L)
		f, callOK := sub.R.(*Func)
		if !factOK || !arrowFixedComparable(a.Type) || a.Type.Kind == KindDate ||
			!callOK || f.Name != "COALESCE" || len(f.Args) != 2 || f.Distinct || f.Filter != nil {
			return bound, false
		}
		b, returnOK := arrowFixedColumn(returns, f.Args[0])
		zero, literal := f.Args[1].(*Literal)
		if !returnOK || !arrowFixedComparable(b.Type) || b.Type.Kind == KindDate || !literal || zero.V.Null ||
			!(zero.V.T.Kind.isInteger() && zero.V.I == 0 ||
				zero.V.T.Kind == KindDecimal && zero.V.D != nil && zero.V.D.Sign() == 0) {
			return bound, false
		}
		bound.operands = append(bound.operands, a, b)
	}
	var source int
	terms := conjuncts(leaf.sel.Where, nil)
	for _, term := range terms {
		c, op, _, ok := arrowMultiJoinTextComparison(leaf.meta, term)
		refs, movable := leaf.meta.join.itemsOf(term)
		if !ok || op != "eq" || !movable || len(refs) != 1 || refs[0] == 0 || refs[0] == 3 {
			continue
		}
		if bound.source != nil {
			return bound, false
		}
		source = refs[0]
		bound.source, bound.filter, bound.filterCol = join[source], term, c
	}
	if bound.source == nil {
		return bound, false
	}
	for _, term := range terms {
		refs, movable := leaf.meta.join.itemsOf(term)
		if !movable || term != bound.filter && slices.Contains(refs, source) {
			return bound, false
		}
	}
	view := bound.source.view()
	for _, c := range bound.output {
		if col, ok := view.column(c.Name); ok {
			bound.candidates = append(bound.candidates, col)
		}
	}
	return bound, len(bound.candidates) > 0
}

func (e *executor) projectedUnionConstant(ctx context.Context, bound projectedUnionOperands, previous *projectedUnionConstant) (projectedUnionConstant, error) {
	source := bound.source.base
	if !e.scalarCohortSource(ctx, source) || len(source.SnapshotSegments) != 0 || source.SnapshotOverlay ||
		*source.SnapshotRows <= 0 || *source.SnapshotRows > projectedUnionProofRows {
		return projectedUnionConstant{}, nil
	}
	view := bound.source.view()
	anchor, ok := view.column(bound.filterCol.Name)
	if !ok || source.SnapshotArrow == nil || source.SnapshotArrow.Data != snapshotDataID(source.prefix()) ||
		!source.SnapshotArrow.Strings[anchor.field()] {
		return projectedUnionConstant{}, nil
	}
	for _, col := range bound.candidates {
		scale, ok := source.SnapshotArrow.columnScale(col.field())
		if !ok || scale != 0 {
			return projectedUnionConstant{}, nil
		}
	}
	if scale, ok := source.SnapshotArrow.columnScale(bound.orderKey.field()); !ok || scale != 0 {
		bound.orderKey = columnMeta{}
	}
	pin := snapshotOf(ctx).pin
	if previous.source != nil && previous.pin == pin && sameSemiTable(previous.source, source) &&
		exprEqual(previous.filter, bound.filter) && slices.Equal(previous.columns, bound.candidates) &&
		previous.orderKey == bound.orderKey {
		return *previous, nil
	}
	proof := projectedUnionConstant{pin: pin, source: source, filter: bound.filter, columns: bound.candidates,
		orderKey: bound.orderKey, orderUnique: bound.orderKey.Name != ""}
	items := []planItem{{expr: &ColumnRef{Name: anchor.Name}}}
	need := map[string]bool{anchor.Name: true}
	for _, col := range bound.candidates {
		need[col.Name] = true
		items = append(items, planItem{expr: &ColumnRef{Name: col.Name}})
	}
	var orderKeys map[int64]struct{}
	if proof.orderUnique {
		orderKeys = make(map[int64]struct{})
		need[bound.orderKey.Name] = true
		items = append(items, planItem{expr: &ColumnRef{Name: bound.orderKey.Name}})
	}
	// Read all rows of the pinned dimension. Evaluate the original filter
	// exactly instead of using a potentially lossy search predicate as proof.
	env := e.newEnv(ctx, view.types(), nil)
	row := make(map[string]Value, 1)
	var seen, matched int64
	var first [5]Value
	var differs [5]bool
	used, err := e.scanAggregateProjection(ctx, scanRequest{
		meta: view, where: wherePlan{query: "*"}, need: need, aggregateInputs: true,
	}, nil, items, func(values []Value) error {
		seen++
		if seen > projectedUnionProofRows {
			return errArrowFixedBudget
		}
		row[anchor.Name] = values[0]
		pass, err := starResidualPasses(env, bound.filter, row)
		if !pass || err != nil {
			return err
		}
		if proof.orderUnique {
			proof.orderUnique = rememberProjectedUnionUniqueKey(orderKeys, values[len(items)-1], bound.orderKey.Type)
		}
		for i, col := range bound.candidates {
			v := values[i+1]
			if v.Null {
				v = nullValue(col.Type)
			}
			if v.T != col.Type {
				return errArrowFixedBudget
			}
			if matched == 0 {
				first[i] = v
			} else if v != first[i] {
				differs[i] = true
			}
		}
		matched++
		return nil
	})
	if err != nil || !used || seen != *source.SnapshotRows {
		return projectedUnionConstant{}, err
	}
	if matched != 0 {
		for i, col := range bound.candidates {
			if !differs[i] {
				proof.column, proof.value = col, first[i]
				break
			}
		}
	}
	*previous = proof
	return proof, nil
}

func (e *executor) projectedUnionOperandRows(ctx context.Context, leaf *selectPlan, params []Value, previous *projectedUnionConstant, phase *projectedUnionOperandPhase) ([][]Value, bool, error) {
	if !e.managedSegmentStarAvailable(ctx) || !e.store.client.(*directRedisClient).segmentJoinProjection ||
		e.outer != nil || len(params) != 0 {
		return nil, false, nil
	}
	bound, ok := bindProjectedUnionOperands(leaf)
	if !ok {
		return nil, false, nil
	}
	if os.Getenv(projectedUnionDateFirstOption) == "1" && arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_TABLE_JOIN_PRUNING") {
		bound.orderKey, _ = bindProjectedUnionDateFirst(leaf, bound)
	}
	proof, err := e.projectedUnionConstant(ctx, bound, previous)
	if err != nil || proof.column.Name == "" {
		return nil, false, cancelled(ctx)
	}
	groups := make([]Expr, 0, 8)
	for _, col := range bound.output {
		if col.Name != proof.column.Name {
			groups = append(groups, &ColumnRef{Name: col.Name})
		}
	}
	for _, col := range bound.operands {
		groups = append(groups, &ColumnRef{Name: col.Name})
	}
	if len(groups) != 8 {
		return nil, false, nil
	}
	projection := &selectPlan{meta: leaf.meta, sel: &SelectStmt{GroupBy: groups}}
	if proof.orderUnique {
		ctx = context.WithValue(ctx, projectedUnionDateFirstPlanKey{}, projection)
	}
	if phase != nil {
		phase.plan = projection
		ctx = context.WithValue(ctx, projectedUnionOperandPhaseKey{}, phase)
	}
	raw, used, err := e.arrowSegmentTableJoin(ctx, projection, wherePlan{residual: leaf.sel.Where},
		[]*Func{{Name: "COUNT", Star: true}}, params)
	if err != nil || !used {
		return nil, false, cancelled(ctx)
	}
	var finishStart time.Time
	if phase != nil {
		finishStart = time.Now()
	}
	rows := make([][]Value, 0, len(raw))
	env := e.newEnv(ctx, leaf.meta.types(), params)
	for i, group := range raw {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, true, err
		}
		group.rep[proof.column.Name] = proof.value
		env.row = group.rep
		row, err := evalItems(env, leaf.items)
		if err != nil {
			return nil, false, cancelled(ctx)
		}
		rows = append(rows, row)
	}
	if phase != nil {
		phase.finish = time.Since(finishStart)
		phase.groups = int64(len(raw))
		phase.complete = true
	}
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.projectedUnionOperandArms.Add(1)
		m.projectedUnionOperandTuples.Add(int64(len(raw)))
	}
	return rows, true, nil
}
