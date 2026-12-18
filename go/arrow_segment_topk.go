// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
)

type arrowTopExpr struct {
	Op    string        `json:"op"`
	Name  string        `json:"name,omitempty"`
	Value string        `json:"value,omitempty"`
	Left  *arrowTopExpr `json:"left,omitempty"`
	Right *arrowTopExpr `json:"right,omitempty"`
	Input *arrowTopExpr `json:"input,omitempty"`
}
type arrowTopFilter struct {
	Op    string `json:"op"`
	Left  any    `json:"left,omitempty"`
	Right any    `json:"right,omitempty"`
	Input any    `json:"input,omitempty"`
}
type arrowTopOrder struct {
	Expr       *arrowTopExpr `json:"expr"`
	Desc       bool          `json:"desc"`
	NullsFirst bool          `json:"nulls_first"`
}
type arrowTopPlan struct {
	Order      []arrowTopOrder `json:"order"`
	Projection []string        `json:"projection"`
	Filter     *arrowTopFilter `json:"filter"`
	Limit      int             `json:"limit"`
}

func bindArrowTopExpr(meta *tableMeta, expr Expr, depth int, nodes *int) (*arrowTopExpr, bool) {
	*nodes++
	if depth > 16 || *nodes > 128 {
		return nil, false
	}
	if col, ok := arrowFixedColumn(meta, expr); ok {
		if col.Type.Kind != KindInt64 || col.Encoding != "" || col.Type.Alias != "" {
			return nil, false
		}
		scale, exists := meta.SnapshotArrow.columnScale(col.field())
		if !exists || scale != 0 {
			return nil, false
		}
		return &arrowTopExpr{Op: "field", Name: col.field()}, true
	}
	switch x := expr.(type) {
	case *Literal:
		if x.V.Null {
			return &arrowTopExpr{Op: "null"}, true
		}
		if x.V.T.Kind.isInteger() {
			return &arrowTopExpr{Op: "int", Value: strconv.FormatInt(x.V.I, 10)}, true
		}
	case *Unary:
		value, ok := bindArrowTopExpr(meta, x.X, depth+1, nodes)
		if !ok {
			return nil, false
		}
		if x.Op == "+" {
			return value, true
		}
		if x.Op == "-" {
			return &arrowTopExpr{Op: "neg", Input: value}, true
		}
	case *Binary:
		op := map[string]string{"+": "add", "-": "sub", "*": "mul"}[x.Op]
		if op == "" {
			return nil, false
		}
		l, ok := bindArrowTopExpr(meta, x.L, depth+1, nodes)
		if !ok {
			return nil, false
		}
		r, ok := bindArrowTopExpr(meta, x.R, depth+1, nodes)
		if !ok {
			return nil, false
		}
		return &arrowTopExpr{Op: op, Left: l, Right: r}, true
	}
	return nil, false
}
func bindArrowTopFilter(meta *tableMeta, expr Expr, depth int, nodes *int) (*arrowTopFilter, bool) {
	if expr == nil {
		return nil, true
	}
	*nodes++
	if depth > 16 || *nodes > 128 {
		return nil, false
	}
	switch x := expr.(type) {
	case *Binary:
		if x.Op == "AND" || x.Op == "OR" {
			l, ok := bindArrowTopFilter(meta, x.L, depth+1, nodes)
			if !ok {
				return nil, false
			}
			r, ok := bindArrowTopFilter(meta, x.R, depth+1, nodes)
			if !ok {
				return nil, false
			}
			return &arrowTopFilter{Op: strings.ToLower(x.Op), Left: l, Right: r}, true
		}
		op := map[string]string{"=": "eq", "<>": "ne", "!=": "ne", "<": "lt", "<=": "le", ">": "gt", ">=": "ge"}[x.Op]
		if op == "" {
			return nil, false
		}
		l, ok := bindArrowTopExpr(meta, x.L, depth+1, nodes)
		if !ok {
			return nil, false
		}
		r, ok := bindArrowTopExpr(meta, x.R, depth+1, nodes)
		if !ok {
			return nil, false
		}
		return &arrowTopFilter{Op: op, Left: l, Right: r}, true
	case *IsNull:
		input, ok := bindArrowTopExpr(meta, x.X, depth+1, nodes)
		if !ok {
			return nil, false
		}
		op := "is_null"
		if x.Not {
			op = "is_not_null"
		}
		return &arrowTopFilter{Op: op, Input: input}, true
	case *Unary:
		if x.Op == "NOT" {
			input, ok := bindArrowTopFilter(meta, x.X, depth+1, nodes)
			return &arrowTopFilter{Op: "not", Input: input}, ok
		}
	}
	return nil, false
}

// The projection is complete for a single immutable generation. Overlay,
// tombstone, retained, partition and private sources retain their authoritative
// visibility merge. No partial GROUP BY results are pruned by local top-K.
func (e *executor) tryArrowSegmentTopK(ctx context.Context, plan *selectPlan, params []Value) ([][]Value, bool, error) {
	m := plan.meta
	if e.store == nil || e.store.standardArrowProfile || e.store.restrictedReader || e.rbac != nil || !e.store.arrowFeatureAvailable(arrowFeatureSegments) || len(plan.order) == 0 || len(plan.order) > 4 || aggregateTopLimit(plan, math.MaxInt) < 1 || aggregateTopLimit(plan, math.MaxInt) > 4096 {
		return nil, false, nil
	}
	direct, ok := e.store.client.(*directRedisClient)
	if !ok || !direct.segmentTopK {
		return nil, false, nil
	}
	if e.store == nil || e.store.standardArrowProfile || m == nil || !managedSegmentReadsAllowed(ctx) || !e.scalarCohortSource(ctx, m) || m.SnapshotOverlay || len(m.SnapshotSegments) != 0 || m.SnapshotArrow == nil || m.SnapshotArrow.Data != snapshotDataID(m.prefix()) || plan.aggregate || plan.distinct || plan.windowed() || plan.grouping != nil || plan.setop != nil || plan.hasCorrelated() || len(plan.extraNeed) != 0 || plan.sel.LimitExpr != nil || plan.sel.OffsetExpr != nil || len(params) != 0 {
		return nil, false, nil
	}
	if *m.SnapshotRows == 0 {
		return nil, false, nil
	}
	k := aggregateTopLimit(plan, math.MaxInt)
	if k < 1 || k > 4096 || len(plan.order) > 4 {
		return nil, false, nil
	}
	spec := arrowTopPlan{Limit: k}
	nodes := 0
	ordered := map[string]bool{}
	derived := false
	for _, order := range plan.order {
		expr, ok := bindArrowTopExpr(m, order.expr, 0, &nodes)
		if !ok {
			return nil, false, nil
		}
		derived = derived || expr.Op == "add" || expr.Op == "sub" || expr.Op == "mul" || expr.Op == "neg"
		spec.Order = append(spec.Order, arrowTopOrder{expr, order.desc, order.nullFirst(Value{})})
		if expr.Op == "field" {
			ordered[expr.Name] = true
		}
	}
	if !derived {
		return nil, false, nil
	}
	// Preserve observable tie behavior: equal sort keys must either identify one
	// row by the validated PK or imply equal values in every selected column.
	equalOutputs := true
	for _, item := range plan.items {
		col, ok := arrowFixedColumn(m, item.expr)
		if !ok || col.Type.Kind != KindInt64 || col.Encoding != "" {
			return nil, false, nil
		}
		scale, present := m.SnapshotArrow.columnScale(col.field())
		if !present || scale != 0 {
			return nil, false, nil
		}
		spec.Projection = append(spec.Projection, col.field())
		equalOutputs = equalOutputs && ordered[col.field()]
	}
	unique := m.PrimaryKey != nil && len(m.PrimaryKey.Fields) > 0
	if unique {
		for _, field := range m.PrimaryKey.Fields {
			unique = unique && ordered[field]
		}
	}
	if !unique && !equalOutputs {
		return nil, false, nil
	}
	spec.Filter, ok = bindArrowTopFilter(m, plan.sel.Where, 0, &nodes)
	if !ok {
		return nil, false, nil
	}
	payload, err := json.Marshal(spec)
	if err != nil || len(payload) > 65536 {
		return nil, false, nil
	}
	pages, err := m.SnapshotArrow.allPages(*m.SnapshotRows)
	if err != nil {
		return nil, true, err
	}
	pin := snapshotOf(ctx).pin
	top := aggregateTopK{order: plan.order}
	ordinal := 0
	var candidates int64
	for _, page := range pages {
		if err := cancelled(ctx); err != nil {
			return nil, true, err
		}
		if err := pin.valid(ctx); err != nil {
			return nil, true, err
		}
		reply, err := once(ctx, e.store.redis(ctx), arrowSegmentTopKCommand, arrowSegmentKey(m.prefix(), page), payload).Slice()
		if err != nil {
			text := err.Error()
			if arrowTopKRefused(err) {
				return nil, false, nil
			}
			if text == "ERR Arrow top-K integer overflow" {
				return nil, true, stateErrorf(stateNumericRange, "bigint out of range")
			}
			return nil, true, arrowHashReadError(ctx, arrowSegmentTopKCommand, err)
		}
		expected := m.SnapshotArrow.Pages[page].Rows
		invalid := errorf(adbc.StatusInvalidData, "invalid Arrow segment top-K reply")
		if len(reply) != 3 || reply[0] != int64(expected) {
			return nil, true, invalid
		}
		matched, mok := reply[1].(int64)
		rows, rok := reply[2].([]any)
		if !mok || !rok || matched < 0 || matched > int64(expected) || len(rows) != min(k, int(matched)) {
			return nil, true, invalid
		}
		seen := map[int64]bool{}
		for _, raw := range rows {
			record, ok := raw.([]any)
			if !ok || len(record) != 1+len(plan.order)+len(plan.items) {
				return nil, true, invalid
			}
			pos, pok := record[0].(int64)
			if !pok || pos < 0 || pos >= int64(expected) || seen[pos] {
				return nil, true, invalid
			}
			seen[pos] = true
			out := aggregateOutput{ordinal: ordinal + int(pos), keys: make([]Value, len(plan.order)), vals: make([]Value, len(plan.items))}
			for i := range out.keys {
				if record[i+1] == nil {
					out.keys[i] = nullValue(typeInt64)
				} else if n, ok := record[i+1].(int64); ok {
					out.keys[i] = intValue(typeInt64, n)
				} else {
					return nil, true, invalid
				}
			}
			for i, item := range plan.items {
				value := record[1+len(plan.order)+i]
				if value == nil {
					out.vals[i] = nullValue(item.typ)
				} else if n, ok := value.(int64); ok {
					out.vals[i] = intValue(item.typ, n)
				} else {
					return nil, true, invalid
				}
			}
			retainTopK(&top, out, k)
		}
		ordinal += expected
		candidates += int64(len(rows))
	}
	if err := pin.valid(ctx); err != nil {
		return nil, true, err
	}
	if err := sortSliceUnstable(ctx, top.rows, func(i, j int) bool { return top.better(top.rows[i], top.rows[j]) }); err != nil {
		return nil, true, err
	}
	kept := applyLimit(top.rows, plan.sel.Offset, plan.sel.Limit)
	out := make([][]Value, len(kept))
	for i, row := range kept {
		out[i] = row.vals
	}
	e.diagnostics.setPhase("managed_arrow_segment_topk")
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.segmentTopKPages.Add(int64(len(pages)))
		metrics.segmentTopKInputRows.Add(*m.SnapshotRows)
		metrics.segmentTopKCandidates.Add(candidates)
	}
	return out, true, nil
}

// A complete native refusal is safe to retry through the existing read path.
// Wrapped/joined errors can include a transport failure and are never classified
// by their text.
func arrowTopKRefused(err error) bool {
	native, ok := err.(interface {
		error
		RedisError()
	})
	if !ok {
		return false
	}
	text := native.Error()
	return text == "ERR Arrow segment worker queue is full" || text == "ERR Arrow segment top-K unavailable" || strings.HasPrefix(text, "ERR unknown command 'ARROW.SEGMENT.TOPK'") || strings.HasPrefix(strings.ToLower(text), "noperm ") && strings.HasSuffix(strings.ToLower(text), "'arrow.segment.topk' command")
}
