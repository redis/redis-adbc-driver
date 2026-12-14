// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"os"
	"slices"
)

type positionalRelation struct {
	names    []string
	rows     [][]Value
	presence string
	compact  *compactWindowGroupResult // only an ordered prefix consumer can use this arm
}

func (p positionalRelation) len() int {
	if p.compact != nil {
		return len(p.compact.groups)
	}
	return len(p.rows)
}

// Only ordinary held rows have the same read semantics as their positional
// slots. Views, live readers, external source keys and correlated readers
// still run their established scan.
func heldPositionalRelation(m *tableMeta) (positionalRelation, bool) {
	if m.memPos == nil || m.group != nil || m.sourceKeys != nil ||
		m.lazy != nil || m.view != nil || m.join != nil {
		return positionalRelation{}, false
	}
	names, rows, ok := m.memPos.positional()
	return positionalRelation{names: names, rows: rows}, ok
}

func positionalSelectExpr(x Expr) bool {
	if window, ok := x.(*WindowFunc); ok {
		for _, child := range window.children() {
			if !rowLocalExpr(child) {
				return false
			}
		}
		return true
	}
	return rowLocalExpr(x)
}

func (e *executor) selectPositional(ctx context.Context, plan *selectPlan, sc selectScan, params []Value) ([][]Value, bool, error) {
	req := sc.req
	if !req.meta.isMem || req.where.none || req.late != nil || e.gpuRequested || e.retained != nil ||
		ctx.Value(retainedAllocationKey{}) != nil || plan.hasSetReturning() ||
		!rowLocalExpr(req.where.residual) || !positionalSelectExpr(plan.qualify) {
		return nil, false, nil
	}
	for _, item := range plan.items {
		if !positionalSelectExpr(item.expr) {
			return nil, false, nil
		}
	}
	for _, order := range plan.order {
		if !positionalSelectExpr(order.expr) {
			return nil, false, nil
		}
	}
	for _, call := range plan.windows {
		if !positionalSelectExpr(call.fn) {
			return nil, false, nil
		}
	}
	var count int
	var read func(int) map[string]Value
	var joined bool
	var leftInputs, leftJoinedRows int
	if held, ok := heldPositionalRelation(req.meta); ok {
		count = len(held.rows)
		if count < 128 || !arrowReadOptimizationEnabled("REDIS_POSITIONAL_SELECT") {
			return nil, false, nil
		}
		scratch := make(map[string]Value, len(held.names))
		read = func(i int) map[string]Value {
			scratchMemRow(scratch, held.names, held.rows[i])
			return scratch
		}
	} else if req.meta.group == nil && req.meta.sourceKeys == nil && req.meta.lazy == nil && req.meta.view == nil && req.meta.join != nil {
		var err error
		switch {
		case len(req.meta.join.items) == 3 && os.Getenv(positionalLeftJoinOption) == "1" &&
			!plan.aggregate && !plan.windowed() && !plan.hasCorrelated() && ctx.Value(subBudgetKey{}) == nil:
			count, read, leftInputs, err = positionalLeftJoin(ctx, req.meta.join)
			leftJoinedRows = count
		case arrowReadOptimizationEnabled("REDIS_POSITIONAL_FULL_JOIN"):
			count, read, err = positionalFullJoin(ctx, req.meta.join)
		}
		if err != nil {
			return nil, true, err
		}
		if read == nil {
			return nil, false, nil
		}
		joined = true
	} else {
		return nil, false, nil
	}

	// scanMem evaluates every source predicate before window functions,
	// ordering or SELECT expressions. Keep that order and only hold indexes.
	if residual := req.where.residual; residual != nil {
		env := e.newEnv(ctx, plan.meta.types(), params)
		var ratio *positionalDecimalRatio
		if !joined {
			ratio = bindPositionalDecimalRatio(plan, req.meta, residual)
		}
		kept := make([]int, 0, count)
		for i := range count {
			if err := cancelled(ctx); err != nil {
				return nil, true, err
			}
			env.row = read(i)
			var v Value
			var err error
			if ratio != nil {
				v, err = ratio.eval(env)
			} else {
				v, err = env.eval(residual)
			}
			if err != nil {
				return nil, true, invalidArg(err)
			}
			if pass, valid := truthy(v); valid && pass {
				kept = append(kept, i)
			}
		}
		if ratio != nil {
			if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
				m.positionalDecimalRatioPlans.Add(1)
				m.positionalDecimalRatioAccepted.Add(ratio.accepted)
				m.positionalDecimalRatioRejected.Add(ratio.rejected)
				m.positionalDecimalRatioFallbacks.Add(ratio.fallback)
			}
		}
		source := read
		read = func(i int) map[string]Value { return source(kept[i]) }
		count = len(kept)
	}

	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		switch {
		case leftInputs != 0:
			metrics.positionalLeftJoinPlans.Add(1)
			metrics.positionalLeftJoinInputRows.Add(int64(leftInputs))
			metrics.positionalLeftJoinRows.Add(int64(leftJoinedRows))
			metrics.positionalLeftJoinRetainedRows.Add(int64(count))
		case joined:
			metrics.positionalFullJoinRows.Add(int64(count))
		default:
			metrics.positionalSelectRows.Add(int64(count))
		}
	}
	k := aggregateTopLimit(plan, math.MaxInt)
	decimalTopK := !joined && os.Getenv(positionalDecimalTopKOption) == "1" &&
		positionalDecimalTopK(plan, sc, count, k)
	if decimalTopK || selectTopKShape(plan, sc, k) {
		rows, err := e.selectTopKRows(ctx, plan, params, k, func(visit func(map[string]Value) error) error {
			for i := range count {
				if err := visit(read(i)); err != nil {
					return err
				}
			}
			return nil
		})
		if decimalTopK && err == nil {
			if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
				metrics.positionalDecimalTopKPlans.Add(1)
				metrics.positionalDecimalTopKInputRows.Add(int64(count))
				metrics.positionalDecimalTopKRetainedRows.Add(int64(len(rows)))
			}
		}
		return rows, true, err
	}
	rows, err := e.selectRowSource(ctx, plan, sc, count, read, nil, params)
	return rows, true, err
}

const positionalDecimalTopKOption = "REDIS_POSITIONAL_DECIMAL_TOPK"

// Called after the complete WHERE pass on held rows. Projected columns
// cannot fail when read early by the heap. ORDER expressions still run for
// every qualifying row, in input order, before testing the heap bound.
func positionalDecimalTopK(plan *selectPlan, sc selectScan, count, k int) bool {
	if k < 1 || k > 512 || k >= count || sc.indexSort || sc.pushLimit ||
		plan.sel.Offset != nil || plan.sel.OffsetExpr != nil || plan.sel.LimitExpr != nil ||
		plan.aggregate || plan.windowed() || plan.qualify != nil || plan.grouping != nil ||
		len(plan.order) == 0 || len(plan.items) == 0 || len(plan.extraNeed) != 0 ||
		len(plan.outerAggs) != 0 || plan.hasCorrelated() {
		return false
	}
	column := func(expr Expr) (columnMeta, bool) {
		ref, ok := arrowComputeColumn(expr)
		if !ok {
			return columnMeta{}, false
		}
		return sc.req.meta.column(ref.Name)
	}
	lead, ok := plan.order[0].expr.(*Binary)
	if !ok || lead.nested || lead.Op != "-" {
		return false
	}
	for _, operand := range []Expr{lead.L, lead.R} {
		col, ok := column(operand)
		if !ok || col.Type.Kind != KindDecimal || col.Type.Alias != "" {
			return false
		}
	}
	for _, order := range plan.order[1:] {
		if _, ok := column(order.expr); !ok {
			return false
		}
	}
	for _, item := range plan.items {
		col, ok := column(item.expr)
		if !ok || item.typ != col.Type {
			return false
		}
	}
	return true
}

// With a pure FULL equijoin we can hold matches as pairs of input indexes and
// read both sides through one map.
func positionalFullJoin(ctx context.Context, jp *joinPlan) (int, func(int) map[string]Value, error) {
	source := bindPositionalFullJoin(jp, false)
	if source == nil {
		return 0, nil, nil
	}
	pairs, err := source.pairs(ctx)
	if err != nil || pairs == nil {
		return 0, nil, err
	}
	scratch := make(map[string]Value, len(source.sides[0].names)+len(source.sides[1].names)+2)
	return len(pairs), func(i int) map[string]Value {
		pair := pairs[i]
		fillPositionalJoinRow(scratch, source.sides[0], pair.left)
		fillPositionalJoinRow(scratch, source.sides[1], pair.right)
		return scratch
	}, nil
}

func fillPositionalJoinRow(scratch map[string]Value, side positionalRelation, row int) {
	if row < 0 {
		for _, name := range side.names {
			delete(scratch, name)
		}
		delete(scratch, side.presence)
		return
	}
	scratchMemRow(scratch, side.names, side.rows[row])
	if side.presence != "" {
		scratch[side.presence] = boolValue(true)
	}
}

type positionalFullJoinSource struct {
	sides [2]positionalRelation
	keys  [2][]positionalJoinColumn
}

func (s *positionalFullJoinSource) pairs(ctx context.Context) ([]positionalJoinPair, error) {
	left, right := s.sides[0], s.sides[1]
	return positionalFullJoinPairs(ctx, left, right, s.keys[0], s.keys[1], 2*(left.len()+right.len()))
}

func bindPositionalFullJoin(jp *joinPlan, compact bool) *positionalFullJoinSource {
	if len(jp.items) != 2 || len(jp.merged) != 0 || jp.items[0].kind != "" || jp.items[1].kind != "FULL" {
		return nil
	}
	left, ok := positionalJoinInput(jp.items[0], compact)
	if !ok || jp.items[0].on != nil {
		return nil
	}
	right, ok := positionalJoinInput(jp.items[1], compact)
	// Leave small inputs and very large, unbounded results to the ordinary path.
	inputRows := left.len() + right.len()
	if !ok || inputRows < 1024 || inputRows > 262144 {
		return nil
	}
	for _, name := range left.names {
		if name == right.presence || slices.Contains(right.names, name) {
			return nil
		}
	}
	if left.presence != "" && (left.presence == right.presence || slices.Contains(right.names, left.presence)) {
		return nil
	}
	terms := conjuncts(jp.items[1].on, nil)
	if len(terms) < 1 || len(terms) > 2 {
		return nil
	}
	var leftCols, rightCols [2]positionalJoinColumn
	for i, term := range terms {
		pair, ok := term.(*Binary)
		if !ok || pair.Op != "=" || pair.nested {
			return nil
		}
		a, aOK := positionalJoinSlot(jp.items[0], left, pair.L)
		b, bOK := positionalJoinSlot(jp.items[1], right, pair.R)
		if !aOK || !bOK {
			a, aOK = positionalJoinSlot(jp.items[0], left, pair.R)
			b, bOK = positionalJoinSlot(jp.items[1], right, pair.L)
		}
		if !aOK || !bOK || a.kind != b.kind {
			return nil
		}
		leftCols[i], rightCols[i] = a, b
	}
	return &positionalFullJoinSource{
		sides: [2]positionalRelation{left, right},
		keys:  [2][]positionalJoinColumn{leftCols[:len(terms)], rightCols[:len(terms)]},
	}
}

func positionalJoinInput(item *joinItem, compact bool) (positionalRelation, bool) {
	if item.lateral != nil || item.natural || item.isolated || item.comma ||
		len(item.using) != 0 || len(item.scopeRels) != 0 || len(item.extra) != 0 || len(item.pushed) != 0 {
		return positionalRelation{}, false
	}
	side, ok := heldPositionalRelation(item.base)
	if arm := item.base.compactWindow; compact && arm != nil {
		side = positionalRelation{names: item.base.memNames(), compact: arm}
		ok = true
	}
	if ok {
		names := make([]string, len(side.names))
		for i, name := range side.names {
			names[i] = item.prefix + name
		}
		side.names, side.presence = names, item.tag
	}
	return side, ok
}

type positionalJoinColumn struct {
	slot int
	kind Kind
}

func positionalJoinSlot(item *joinItem, side positionalRelation, x Expr) (positionalJoinColumn, bool) {
	ref, ok := x.(*ColumnRef)
	if !ok || ref.Outer != 0 || ref.whole != nil || ref.outerAgg != nil || ref.item != "" {
		return positionalJoinColumn{}, false
	}
	slot := slices.Index(side.names, ref.Name)
	if slot < 0 || slices.Contains(side.names[slot+1:], ref.Name) {
		return positionalJoinColumn{}, false
	}
	if side.compact != nil && side.compact.layout.output[slot] == 2 {
		return positionalJoinColumn{}, false
	}
	col, ok := item.base.column(ref.Name[len(item.prefix):])
	if !ok || col.Type.Alias != "" {
		return positionalJoinColumn{}, false
	}
	kind := col.Type.Kind
	if kind.isInteger() {
		kind = KindInt64
	}
	return positionalJoinColumn{slot, kind}, kind == KindInt64 || kind == KindDate
}

func positionalJoinKey(row []Value, cols []positionalJoinColumn) (key [2]int64, matchable, supported bool) {
	for i, col := range cols {
		if col.slot >= len(row) || row[col.slot].Null {
			return key, false, true
		}
		v := &row[col.slot]
		if v.T.Alias != "" || (col.kind == KindInt64 && !v.T.Kind.isInteger()) ||
			(col.kind == KindDate && (v.T.Kind != KindDate || v.I < math.MinInt32 || v.I > math.MaxInt32)) {
			return key, false, false
		}
		key[i] = v.I
	}
	return key, true, true
}

func (p positionalRelation) joinKey(row int, cols []positionalJoinColumn) ([2]int64, bool, bool) {
	if p.compact == nil {
		return positionalJoinKey(p.rows[row], cols)
	}
	var key [2]int64
	group := p.compact.groups[row].key
	for i, col := range cols {
		slot := p.compact.layout.output[col.slot]
		if group.null(slot) {
			return key, false, true
		}
		key[i] = group.values[slot]
	}
	return key, true, true
}

type positionalJoinPair struct{ left, right int }

// Build right chains in reverse to preserve duplicate order. Emit
// left-major matches, unmatched left rows and then unmatched right rows.
func positionalFullJoinPairs(ctx context.Context, left, right positionalRelation, leftCols, rightCols []positionalJoinColumn, limit int) ([]positionalJoinPair, error) {
	index := fixedWidthJoinIndex{first: make(map[[2]int64]int), next: make([]int, right.len())}
	for i := right.len() - 1; i >= 0; i-- {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, err
		}
		key, matchable, supported := right.joinKey(i, rightCols)
		if !supported {
			return nil, nil
		}
		if matchable {
			index.prepend(key, i)
		}
	}
	pairs := make([]positionalJoinPair, 0, left.len()+right.len())
	matchedRight := make([]bool, right.len())
	for i := range left.len() {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, err
		}
		key, matchable, supported := left.joinKey(i, leftCols)
		if !supported {
			return nil, nil
		}
		head := 0
		if matchable {
			head = index.head(key)
		}
		if head == 0 {
			pairs = append(pairs, positionalJoinPair{i, -1})
		}
		for j := head; j != 0; j = index.next[j-1] {
			if len(pairs) >= limit {
				return nil, nil
			}
			if err := fixedJoinCheckpoint(ctx, len(pairs)); err != nil {
				return nil, err
			}
			pairs = append(pairs, positionalJoinPair{i, j - 1})
			matchedRight[j-1] = true
		}
	}
	for j, matched := range matchedRight {
		if err := fixedJoinCheckpoint(ctx, j); err != nil {
			return nil, err
		}
		if !matched {
			pairs = append(pairs, positionalJoinPair{-1, j})
		}
	}
	if len(pairs) > limit {
		return nil, nil
	}
	return pairs, nil
}
