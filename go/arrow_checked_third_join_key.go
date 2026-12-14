// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"slices"

	"github.com/apache/arrow-adbc/go/adbc"
)

const arrowThirdJoinTupleLimit = 4096
const arrowThirdJoinDescriptorRows = 256
const arrowThirdJoinNativeEqualityOption = "REDIS_ARROW_CHECKED_THIRD_JOIN_NATIVE_EQUALITY"

const arrowTableJoinJoinedEqualCommand = "ARROW.SEGMENT.TABLEJOIN.PLAN.V17"

type arrowJoinedEqual struct {
	Left  int `json:"left"`
	Right int `json:"right"`
}

type arrowThirdJoinPlanKey struct{}

type arrowThirdJoin struct {
	plan                           *selectPlan
	where                          wherePlan
	descriptor                     *joinItem
	descriptorKey                  columnMeta
	descriptors                    []columnMeta
	deferredKey                    [2]columnMeta
	nativeAttempted, nativeRefused bool
}

func (e *executor) arrowCheckedThirdJoinAggregate(ctx context.Context, plan *selectPlan, wp wherePlan,
	aggs []*Func, params []Value,
) ([]aggGroup, bool, error) {
	if !arrowProfileOptimization(ctx, "REDIS_ARROW_CHECKED_THIRD_JOIN_KEY") || wp.none || wp.keys != nil || len(params) != 0 ||
		e.outer != nil || plan.meta == nil || plan.meta.join == nil || !e.managedSegmentStarAvailable(ctx) ||
		!e.store.client.(*directRedisClient).segmentJoinProjection {
		return nil, false, nil
	}
	candidate, ok := bindArrowThirdJoin(plan, wp, aggs)
	if !ok {
		return nil, false, nil
	}
	source := candidate.descriptor.base
	if !e.scalarCohortSource(ctx, source) || source.SnapshotOverlay || len(source.SnapshotSegments) != 0 ||
		*source.SnapshotRows <= 0 || *source.SnapshotRows > arrowThirdJoinDescriptorRows {
		return nil, false, nil
	}
	descriptors, used, err := e.readArrowThirdJoinDescriptors(ctx, candidate)
	if err != nil || !used {
		return nil, false, cancelled(ctx)
	}
	count := &Func{Name: "COUNT", Star: true}
	native := context.WithValue(ctx, arrowThirdJoinPlanKey{}, &candidate)
	raw, used, err := e.arrowSegmentTableJoin(native, candidate.plan, candidate.where, []*Func{count}, nil)
	if err != nil || !used {
		if candidate.nativeAttempted && !candidate.nativeRefused {
			if err == nil {
				err = cancelled(ctx)
			}
			if err == nil {
				err = errorf(adbc.StatusIO, "native checked-third join did not complete")
			}
			return nil, true, err
		}
		return nil, false, cancelled(ctx)
	}
	groups, matched, ok := finishArrowThirdJoin(ctx, e.newEnv(ctx, plan.meta.types(), nil), candidate, aggs, count, raw, descriptors)
	if !ok {
		// The native stream has fully completed. Leave the ordinary
		// aggregate to report any SQL expression or group errors.
		return nil, false, cancelled(ctx)
	}
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		if candidate.nativeAttempted {
			m.managedThirdKeyNativeEqualityPlans.Add(1)
		}
		m.managedThirdKeyJoinPlans.Add(1)
		m.managedThirdKeyJoinTuples.Add(int64(len(raw)))
		m.managedThirdKeyJoinMatchedRows.Add(matched)
	}
	return groups, true, nil
}

// The deferred equality already belongs to the private grouping. Resolve it
// through that exact binding without adding fields or changing the grouping.
func (c *arrowThirdJoin) nativeEquality(prepare string, bound arrowFixedBinding, program arrowTableJoinProgram) (arrowJoinedEqual, bool) {
	if c == nil || os.Getenv(arrowThirdJoinNativeEqualityOption) != "1" ||
		prepare != arrowTableJoinProjectionCommand || len(program.Dimensions) != 4 || program.Left ||
		program.PreaggregateCounts || program.Witness != nil || len(program.WhereArms) != 0 ||
		slices.ContainsFunc(program.Dimensions, func(d arrowMultiJoinDimension) bool { return d.Left || d.Anti }) {
		return arrowJoinedEqual{}, false
	}
	var slots [2]int
	for i, key := range c.deferredKey {
		group := slices.Index(bound.groups, key)
		if group < 0 || group >= len(bound.spec.Groups) || !key.Type.Kind.isInteger() ||
			key.Encoding != "" || key.Type.Alias != "" || key.MissingThrough != 0 {
			return arrowJoinedEqual{}, false
		}
		slot := bound.spec.Groups[group]
		if slot < 0 || slot >= len(program.Fields) || slot >= len(program.Aggregate.Scales) {
			return arrowJoinedEqual{}, false
		}
		field, scale := program.Fields[slot], program.Aggregate.Scales[slot]
		// Field name and relation are already resolved from the immutable
		// projection by bindArrowMultiJoinOrdered. V17 also verifies Int64
		// Arrow arrays when the corresponding pages are opened.
		if field.Build || field.TextCase != nil || scale == nil || *scale != 0 ||
			field.Relation < 0 || field.Relation > len(program.Dimensions) {
			return arrowJoinedEqual{}, false
		}
		slots[i] = slot
	}
	if program.Fields[slots[0]].Relation == program.Fields[slots[1]].Relation {
		return arrowJoinedEqual{}, false
	}
	return arrowJoinedEqual{Left: min(slots[0], slots[1]), Right: max(slots[0], slots[1])}, true
}

func bindArrowThirdJoin(plan *selectPlan, wp wherePlan, aggs []*Func) (arrowThirdJoin, bool) {
	var candidate arrowThirdJoin
	jp := plan.meta.join
	if len(jp.items) != 5 || len(jp.merged) != 0 || len(jp.unseen) != 0 || plan.grouping != nil ||
		plan.windowed() || len(plan.outerAggs) != 0 || len(plan.sel.GroupBy) == 0 ||
		len(plan.sel.GroupBy) > 12 || len(aggs) == 0 || len(aggs) > 8 {
		return candidate, false
	}
	for _, item := range jp.items {
		if item.base == nil || item.kind != "" && item.kind != "INNER" && item.kind != "CROSS" ||
			item.on != nil || item.lateral != nil || item.natural || item.nullable || item.isolated ||
			len(item.using) != 0 || len(item.scopeRels) != 0 {
			return candidate, false
		}
	}
	var delay *Binary
	for _, agg := range aggs {
		expr, ok := arrowThirdJoinCase(agg, plan.meta.types())
		if !ok || delay != nil && !exprEqual(delay, expr) {
			return candidate, false
		}
		delay = expr
	}
	rangeSides, movable := jp.itemsOf(delay)
	if !movable || len(rangeSides) != 2 {
		return candidate, false
	}
	leftDate, lok := arrowFixedColumn(plan.meta, delay.L)
	rightDate, rok := arrowFixedColumn(plan.meta, delay.R)
	if !lok || !rok || !leftDate.Type.Kind.isInteger() || !rightDate.Type.Kind.isInteger() {
		return candidate, false
	}

	descriptorAt := -1
	need := aggregateRepresentativeNeed(plan, aggs)
	for _, expr := range plan.sel.GroupBy {
		col, found := arrowFixedColumn(plan.meta, expr)
		owners, movable := jp.itemsOf(expr)
		if !found || col.Encoding != "" || !movable || len(owners) != 1 ||
			descriptorAt >= 0 && descriptorAt != owners[0] || owners[0] == rangeSides[0] || owners[0] == rangeSides[1] ||
			!col.Type.Kind.isInteger() && (col.Type.Kind != KindString || col.Type.Fixed || col.Type.Collation != "") {
			return candidate, false
		}
		descriptorAt = owners[0]
		candidate.descriptors = append(candidate.descriptors, col)
		delete(need, col.Name)
	}
	if len(need) != 0 || descriptorAt < 0 {
		return candidate, false
	}
	candidate.descriptor = jp.items[descriptorAt]

	where := arrowWherePredicate(wp)
	if where == nil {
		return candidate, false
	}
	var kept []Expr
	var rangeEdges, descriptorEdges, allEdges int
	for _, term := range conjuncts(where, nil) {
		if edge, ok := snowflakeEdgeOf(jp, term); ok {
			l, lOK := arrowFixedColumn(plan.meta, &ColumnRef{Name: edge.aCol})
			r, rOK := arrowFixedColumn(plan.meta, &ColumnRef{Name: edge.bCol})
			if !lOK || !rOK || !l.Type.Kind.isInteger() || l.Type != r.Type || l.Encoding != "" || r.Encoding != "" {
				return candidate, false
			}
			allEdges++
			if edge.a == descriptorAt || edge.b == descriptorAt {
				descriptorEdges++
				candidate.descriptorKey = l
				if edge.b == descriptorAt {
					candidate.descriptorKey = r
				}
			}
			if edge.a == rangeSides[0] && edge.b == rangeSides[1] || edge.a == rangeSides[1] && edge.b == rangeSides[0] {
				rangeEdges++
				if rangeEdges == 3 {
					candidate.deferredKey = [2]columnMeta{l, r}
					continue
				}
			}
		} else if owners, local := jp.itemsOf(term); !local || len(owners) != 1 {
			return candidate, false
		}
		kept = append(kept, term)
	}
	if rangeEdges != 3 || descriptorEdges != 1 || allEdges != 6 {
		return candidate, false
	}
	keys := [5]columnMeta{candidate.descriptorKey, leftDate, rightDate, candidate.deferredKey[0], candidate.deferredKey[1]}
	unique := make(map[string]bool, len(keys))
	grouping := make([]Expr, 0, len(keys))
	for _, col := range keys {
		if unique[col.Name] {
			continue
		}
		unique[col.Name] = true
		grouping = append(grouping, &ColumnRef{Name: col.Name})
	}
	predicate := andAll(kept)
	candidate.plan = &selectPlan{meta: plan.meta, sel: &SelectStmt{Where: predicate, GroupBy: grouping}}
	candidate.where = wherePlan{residual: predicate}
	return candidate, true
}

// Bind only integer range indicators over the same plain cross-relation
// subtraction. The checked SQL evaluator still owns runtime arithmetic,
// including any overflow in values which survive the deferred equality.
func arrowThirdJoinCase(agg *Func, types map[string]ColType) (*Binary, bool) {
	if agg.Name != "SUM" || len(agg.Args) != 1 || agg.Star || agg.Distinct || agg.Filter != nil ||
		len(agg.OrderBy) != 0 || agg.WithinGroup || agg.Nulls != NullsUnspecified || agg.JSON != nil {
		return nil, false
	}
	kind, err := inferType(agg, types, nil)
	expr, ok := agg.Args[0].(*Case)
	if err != nil || kind != typeInt64 || !ok || expr.Operand != nil || len(expr.Whens) != 1 {
		return nil, false
	}
	one, oneOK := expr.Whens[0].Then.(*Literal)
	zero, zeroOK := expr.Else.(*Literal)
	if !oneOK || !zeroOK || one.Unknown || zero.Unknown || one.V.Null || zero.V.Null ||
		!one.V.T.Kind.isInteger() || !zero.V.T.Kind.isInteger() || one.V.I != 1 || zero.V.I != 0 {
		return nil, false
	}
	var input *Binary
	var lower, upper bool
	for _, condition := range conjuncts(expr.Whens[0].When, nil) {
		test, ok := condition.(*Binary)
		if !ok || test.nested || test.Op != ">" && test.Op != "<=" ||
			test.Op == ">" && lower || test.Op == "<=" && upper {
			return nil, false
		}
		value, ok := test.R.(*Literal)
		delta, plain := test.L.(*Binary)
		if !ok || value.Unknown || value.V.Null || !value.V.T.Kind.isInteger() ||
			!plain || delta.nested || delta.Op != "-" || input != nil && !exprEqual(input, delta) {
			return nil, false
		}
		input = delta
		lower, upper = lower || test.Op == ">", upper || test.Op == "<="
	}
	return input, input != nil
}

type arrowThirdJoinDescriptor struct {
	key string
	row map[string]Value
}

func (e *executor) readArrowThirdJoinDescriptors(ctx context.Context, c arrowThirdJoin) (map[int64]arrowThirdJoinDescriptor, bool, error) {
	view := c.descriptor.view()
	columns := append([]columnMeta{c.descriptorKey}, c.descriptors...)
	items := make([]planItem, len(columns))
	need := make(map[string]bool, len(columns))
	for i, col := range columns {
		items[i] = planItem{expr: &ColumnRef{Name: col.Name}, typ: col.Type}
		need[col.Name] = true
	}
	out := make(map[int64]arrowThirdJoinDescriptor)
	var seen int64
	used, err := e.scanAggregateProjection(ctx, scanRequest{meta: view, where: wherePlan{query: "*"}, need: need, aggregateInputs: true},
		nil, items, func(values []Value) error {
			seen++
			if seen > arrowThirdJoinDescriptorRows {
				return errArrowFixedBudget
			}
			return addArrowThirdJoinDescriptor(out, c, values)
		})
	if err != nil || !used || seen != *view.SnapshotRows {
		return nil, false, err
	}
	return out, true, nil
}

func addArrowThirdJoinDescriptor(dst map[int64]arrowThirdJoinDescriptor, c arrowThirdJoin, values []Value) error {
	if len(values) != len(c.descriptors)+1 || values[0].T != c.descriptorKey.Type {
		return errArrowFixedBudget
	}
	if values[0].Null {
		return nil
	}
	id := values[0].I
	for i, col := range c.descriptors {
		if values[i+1].T != col.Type {
			return errArrowFixedBudget
		}
	}
	key := rowKey(values[1:])
	if prior, found := dst[id]; found {
		if key != prior.key {
			return errArrowFixedBudget
		}
		return nil
	}
	row := make(map[string]Value, len(c.descriptors))
	for i, col := range c.descriptors {
		row[col.Name] = values[i+1]
	}
	dst[id] = arrowThirdJoinDescriptor{key: key, row: row}
	return nil
}

func finishArrowThirdJoin(ctx context.Context, env *evalEnv, c arrowThirdJoin, aggs []*Func, count *Func,
	raw []aggGroup, descriptors map[int64]arrowThirdJoinDescriptor,
) ([]aggGroup, int64, bool) {
	groups := make([]aggGroup, 0, len(descriptors))
	index := make(map[string]int, len(descriptors))
	var visited, matched int64
	for i, tuple := range raw {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, 0, false
		}
		n := tuple.results[count]
		if n.T != typeInt64 || n.Null || n.I < 1 || n.I > arrowThirdJoinTupleLimit-visited {
			return nil, 0, false
		}
		visited += n.I
		left, right := tuple.rep[c.deferredKey[0].Name], tuple.rep[c.deferredKey[1].Name]
		if left.T != c.deferredKey[0].Type || right.T != c.deferredKey[1].Type {
			return nil, 0, false
		}
		if left.Null || right.Null || left.I != right.I {
			continue
		}
		id := tuple.rep[c.descriptorKey.Name]
		if id.T != c.descriptorKey.Type || id.Null {
			return nil, 0, false
		}
		descriptor, found := descriptors[id.I]
		if !found {
			return nil, 0, false
		}
		at, found := index[descriptor.key]
		if !found {
			at = len(groups)
			index[descriptor.key] = at
			groups = append(groups, aggGroup{rep: descriptor.row, results: make(map[*Func]Value, len(aggs))})
		}
		matched += n.I
		env.row = tuple.rep
		for _, agg := range aggs {
			value, err := env.eval(agg.Args[0])
			if err != nil || value.Null || !value.T.Kind.isInteger() || value.I < 0 || value.I > 1 {
				return nil, 0, false
			}
			prev := groups[at].results[agg].I
			groups[at].results[agg] = intValue(typeInt64, prev+value.I*n.I)
		}
	}
	return groups, matched, true
}
