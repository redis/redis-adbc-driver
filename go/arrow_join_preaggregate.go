// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"io"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
)

const arrowGroupedMembershipCommand = "ARROW.SEGMENT.GROUPFILTER"

// An exact grouped membership test can supply the matching fact input as
// well. An inner equijoin proves the outer membership operand and the fact
// key equal. All other reads of the fact must use that key or its SUM.
func (e *executor) reuseArrowJoinGroupedMembership(ctx context.Context, plan *selectPlan, params []Value) ([][]Value, bool, error) {
	snapshot := snapshotOf(ctx)
	jp := plan.meta.join
	if jp == nil || snapshot == nil || snapshot.pin == nil || snapshot.write || snapshot.maintenance || !e.managedSegmentStarAvailable(ctx) || e.retained != nil || e.gpu != nil || plan.having != nil || plan.windowed() ||
		plan.distinct || len(plan.outerAggs) != 0 || len(plan.extraNeed) != 0 ||
		!arrowReadOptimizationEnabled("REDIS_ARROW_REUSE_GROUPED_JOIN") {
		return nil, false, nil
	}
	if !e.store.client.(*directRedisClient).segmentGroupedMembership {
		return nil, false, nil
	}
	aggs := plan.aggregateCalls()
	if len(aggs) != 1 {
		return nil, false, nil
	}
	outerMeasure, ok := exactJoinSum(aggs[0])
	if !ok {
		return nil, false, nil
	}
	var fact *joinItem
	factIndex := -1
	for i, item := range jp.items {
		if item.kind != "" && item.kind != "INNER" && item.kind != "CROSS" || item.lateral != nil ||
			item.natural || len(item.using) != 0 || len(item.scopeRels) != 0 || item.isolated {
			return nil, false, nil
		}
		if strings.HasPrefix(outerMeasure, item.prefix) {
			fact, factIndex = item, i
		}
	}
	if fact == nil || !managedRowIDTable(fact.base) || fact.base.SnapshotRows == nil ||
		*fact.base.SnapshotRows > 1024*1024 || snapshotOwns(ctx, fact.base.prefix()) ||
		fact.base.SnapshotOverlay || len(fact.base.SnapshotSegments) != 0 || fact.base.SnapshotArrow == nil ||
		fact.base.SnapshotArrow.Data != snapshotDataID(fact.base.prefix()) {
		return nil, false, nil
	}

	var membership *Subquery
	var rest []Expr
	for _, term := range conjuncts(plan.sel.Where, nil) {
		if sq, ok := term.(*Subquery); ok && sq.Kind == SubqueryIn && !sq.Not && !sq.correlated && membership == nil {
			membership = sq
		} else {
			rest = append(rest, term)
		}
	}
	if membership == nil || membership.plan == nil {
		return nil, false, nil
	}
	x, ok := arrowComputeColumn(membership.X)
	if !ok {
		return nil, false, nil
	}
	inner := membership.plan
	if inner.meta == nil || inner.meta.join != nil || inner.meta.view != nil ||
		inner.meta.prefix() != fact.base.prefix() || inner.sel.Where != nil || inner.noRows ||
		inner.sel.Limit != nil || inner.sel.Offset != nil || inner.distinct || inner.windowed() ||
		inner.grouping != nil || len(inner.sel.GroupBy) != 1 || len(inner.items) != 1 ||
		len(inner.order) != 0 || len(inner.outerAggs) != 0 || len(inner.extraNeed) != 0 ||
		!exprEqual(inner.sel.GroupBy[0], inner.items[0].expr) {
		return nil, false, nil
	}
	key, ok := arrowFixedColumn(inner.meta, inner.items[0].expr)
	if !ok || !key.Type.Kind.isInteger() {
		return nil, false, nil
	}
	outerKey, ok := plan.meta.column(x.Name)
	if !ok || outerKey.Type != key.Type {
		return nil, false, nil
	}
	match := fact.prefix + key.Name
	innerAggs := inner.aggregateCalls()
	if len(innerAggs) != 1 {
		return nil, false, nil
	}
	inMeasure, ok := exactJoinSum(innerAggs[0])
	measure, present := inner.meta.column(inMeasure)
	if !ok || !present || measure.Type.Kind != KindDecimal || fact.prefix+measure.Name != outerMeasure {
		return nil, false, nil
	}
	having, hasHaving := inner.having.(*Binary)
	if !hasHaving || having.Op != ">" || !exprEqual(having.L, innerAggs[0]) {
		return nil, false, nil
	}
	threshold, constant := having.R.(*Literal)
	if !constant || threshold.V.Null || !threshold.V.T.Kind.isInteger() {
		return nil, false, nil
	}
	// Do not remove a membership test unless a preserved join equality
	// implies it. Equality also removes NULL-extended membership cases.
	keyJoined := x.Name == match
	keepTerm := func(expr Expr) bool {
		if expr == nil {
			return true
		}
		b, ok := expr.(*Binary)
		if !ok || b.Op != "=" || b.nested {
			return false
		}
		left, lok := arrowComputeColumn(b.L)
		right, rok := arrowComputeColumn(b.R)
		if !lok || !rok {
			return false
		}
		if left.Name == match && right.Name == x.Name || right.Name == match && left.Name == x.Name {
			keyJoined = true
		}
		return onlyGroupedFactKey(expr, fact.prefix, match)
	}

	for _, term := range rest {
		if !keepTerm(term) {
			return nil, false, nil
		}
	}
	for _, item := range jp.items {
		for _, term := range conjuncts(item.on, nil) {
			if !keepTerm(term) {
				return nil, false, nil
			}
		}
	}
	if !keyJoined || !slices.ContainsFunc(plan.sel.GroupBy, func(expr Expr) bool {
		ref, ok := arrowComputeColumn(expr)
		return ok && (ref.Name == match || ref.Name == x.Name)
	}) {
		return nil, false, nil
	}
	for _, item := range plan.items {
		if !exprEqual(item.expr, aggs[0]) && !onlyGroupedFactKey(item.expr, fact.prefix, match) {
			return nil, false, nil
		}
	}
	for _, expr := range plan.sel.GroupBy {
		if !onlyGroupedFactKey(expr, fact.prefix, match) {
			return nil, false, nil
		}
	}
	for _, order := range plan.order {
		if !exprEqual(order.expr, aggs[0]) && !onlyGroupedFactKey(order.expr, fact.prefix, match) {
			return nil, false, nil
		}
	}
	for _, item := range jp.items {
		for _, filters := range [][]Expr{item.pushed, item.extra} {
			for _, predicate := range filters {
				if predicate != membership && !onlyGroupedFactKey(predicate, fact.prefix, match) {
					return nil, false, nil
				}
			}
		}
	}

	typ, err := inferType(innerAggs[0], inner.meta.types(), nil)
	if err != nil || typ.Kind != KindDecimal || typ.Scale != measure.Type.Scale || typ.Scale < 0 || typ.Scale > 18 ||
		typ.Precision < measure.Type.Precision+7 {
		return nil, false, nil
	}
	cutoffValue := new(big.Int).Mul(big.NewInt(threshold.V.I), pow10(typ.Scale))
	if cutoffValue.BitLen() > 126 {
		return nil, false, nil
	}
	rows, handled, err := e.readGroupedArrowMembership(ctx, fact.base, key, measure, typ, cutoffValue.String())
	if !handled || err != nil {
		return nil, handled, err
	}
	if len(rows) == 0 {
		if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
			metrics.reusedGroupedJoin.Add(1)
		}
		return nil, true, nil
	}
	// Preserve a cheap indexed read of the qualifying outer keys.
	if len(rows) <= e.demandTermLimit() {
		values := make(map[string]Value, len(rows))
		for _, row := range rows {
			values[strconv.FormatInt(row[0].I, 10)] = row[0]
		}
		rest = append(rest, keyDemandExpr(x.Name, values))
	}

	base, err := heldMemTable(fact.alias, []resultColumn{{Name: key.Name, Type: key.Type}, {Name: measure.Name, Type: typ}}, rows, nil)
	if err != nil {
		return nil, true, err
	}
	joined := *jp
	joined.items = make([]*joinItem, len(jp.items))
	for i, item := range jp.items {
		copy := *item
		joined.items[i] = &copy
	}
	joined.items[factIndex].base = base
	meta := *plan.meta
	meta.join = &joined
	meta.Columns = slices.Clone(meta.Columns)
	for i := range meta.Columns {
		if meta.Columns[i].Name == outerMeasure {
			meta.Columns[i].Type = typ
		}
	}
	stmt := *plan.sel
	stmt.Where = andAll(rest)
	joined.planPushdown(ctx, stmt.Where)
	outer := *plan
	outer.sel, outer.meta = &stmt, &meta
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.reusedGroupedJoin.Add(1)
	}
	out, err := e.runSelect(ctx, &outer, params)
	return out, true, err
}

func exactJoinSum(fn *Func) (string, bool) {
	if fn.Name != "SUM" || fn.Star || fn.Distinct || fn.Filter != nil || len(fn.OrderBy) != 0 || len(fn.Args) != 1 {
		return "", false
	}
	col, ok := arrowComputeColumn(fn.Args[0])
	if !ok {
		return "", false
	}
	return col.Name, true
}

func onlyGroupedFactKey(expr Expr, prefix, key string) bool {
	valid := true
	walkExpr(expr, func(node Expr) {
		switch n := node.(type) {
		case *ColumnRef:
			valid = valid && (n.Outer == 0 && (!strings.HasPrefix(n.Name, prefix) || n.Name == key))
		case *Subquery, *Func:
			valid = false
		}
	})
	return valid
}

func (e *executor) readGroupedArrowMembership(ctx context.Context, meta *tableMeta, key, measure columnMeta, typ ColType, cutoff string) ([][]Value, bool, error) {
	p := meta.SnapshotArrow
	keyScale, haveKey := p.columnScale(key.field())
	measureScale, haveMeasure := p.columnScale(measure.field())
	if !haveKey || !haveMeasure || keyScale != 0 || measureScale != typ.Scale || typ.Scale > 18 {
		return nil, false, nil
	}
	pages, err := p.allPages(*meta.SnapshotRows)
	if err != nil {
		return nil, true, err
	}
	wire := e.store.arrowHashConnection(ctx, nil)
	if wire == nil {
		return nil, false, nil
	}
	pin := snapshotOf(ctx).pin
	if err := pin.valid(ctx); err != nil {
		return nil, true, err
	}
	args := []string{arrowGroupedMembershipCommand, key.field(), measure.field(), strconv.Itoa(int(typ.Scale)), cutoff}
	for _, page := range pages {
		args = append(args, arrowSegmentKey(meta.prefix(), page))
	}
	var rows [][]Value
	replies, err := wire.requestArrowHashBatch(ctx, []arrowHashRequest{{args: args}}, func(_ int, reply io.Reader) error {
		batch, err := readArrowComputePage(reply)
		if err != nil {
			return err
		}
		defer batch.Release()
		bad := errorf(adbc.StatusInvalidData, "invalid Arrow grouped membership response")
		if batch.NumCols() != 2 || batch.NumRows() > 256*1024 || batch.NumRows() > *meta.SnapshotRows {
			return bad
		}
		keys, kOK := batch.Column(0).(*array.Int64)
		values, vOK := batch.Column(1).(*array.Decimal128)
		if !kOK || !vOK || keys.NullN() != 0 || values.NullN() != 0 ||
			values.DataType().(*arrow.Decimal128Type).Scale != typ.Scale {
			return bad
		}
		rows = make([][]Value, keys.Len())
		seen := make(map[int64]struct{}, keys.Len())
		for i := range rows {
			if i%arrowManagedSegmentRows == 0 {
				if err := cancelled(ctx); err != nil {
					return err
				}
			}
			k := keys.Value(i)
			if _, duplicate := seen[k]; duplicate {
				return bad
			}
			seen[k] = struct{}{}
			rows[i] = []Value{intValue(key.Type, k), decimalValue(values.Value(i).BigInt(), typ.Precision, typ.Scale)}
		}
		return nil
	})
	if err == nil {
		err = replies[0].err
	}
	if err != nil {
		if err.Error() == "ERR Arrow segment grouped membership unavailable" {
			return nil, false, nil
		}
		handled, err := arrowTableJoinError(ctx, arrowGroupedMembershipCommand, err)
		return nil, handled, err
	}
	if err := pin.valid(ctx); err != nil {
		return nil, true, err
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.managedSegmentPages.Add(int64(len(pages)))
	}
	return rows, true, nil
}
