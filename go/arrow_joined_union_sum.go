// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
)

const arrowJoinedUnionArms = 3
const arrowJoinedUnionRows = 512 * 1024
const arrowJoinedUnionPages = 128
const arrowJoinedUnionBytes = 96 << 20

// Admission receipts carry no SQL, values, physical names, or transport text.
const (
	joinedUnionTargetSeen = 1 << iota
	joinedUnionTargetCapability
	joinedUnionBindReached
	joinedUnionLeavesBound
	joinedUnionSourcesBound
	joinedUnionAggregateReached
	joinedUnionLazyInputBound
	joinedUnionSumBound
	joinedUnionGroupKeysBound
	joinedUnionPredicatesBound
	joinedUnionBranchesBound
	joinedUnionNativeArmReturned
	joinedUnionPartialsMerged
)

func recordJoinedUnionAdmission(ctx context.Context, step int64) {
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.managedJoinedUnionAdmission.Or(step)
	}
}

// The separate first-arm observer leaves the original thirteen-bit receipt intact.
const joinedUnionNativeTraceOption = "REDIS_ARROW_JOINED_UNION_NATIVE_TRACE"

const (
	joinedUnionNativeEntered = 1 << iota
	joinedUnionNativeSources
	joinedUnionNativeOrder
	joinedUnionNativeAggregate
	joinedUnionNativeProjection
	joinedUnionNativeBound
	joinedUnionNativePayload
	joinedUnionNativePrepareSent
	joinedUnionNativePrepareAccepted
	joinedUnionNativeProbeSent
	joinedUnionNativeProbeCompleted
	joinedUnionNativeArmCompleted
)

const (
	joinedUnionNativeBudget = 1 + iota
	joinedUnionNativeUnavailable
	joinedUnionNativeQueueFull
	joinedUnionNativeDenied
	joinedUnionNativeUnsupported
	joinedUnionNativeInvalidData
	joinedUnionNativeCanceled
	joinedUnionNativeOther
	joinedUnionNativeFieldMetadata
	joinedUnionNativeFieldMissing
	joinedUnionNativeScaleMismatch
)

type joinedUnionNativeTraceKey struct{}

type joinedUnionNativeTrace struct {
	milestones int64
	failure    int64
}

func joinedUnionNativeTraceOf(ctx context.Context) *joinedUnionNativeTrace {
	if ctx == nil {
		return nil
	}
	trace, _ := ctx.Value(joinedUnionNativeTraceKey{}).(*joinedUnionNativeTrace)
	return trace
}

func (t *joinedUnionNativeTrace) reached(stage int64) {
	if t != nil {
		t.milestones |= stage
	}
}

func (t *joinedUnionNativeTrace) failed(err error) {
	if t == nil || t.failure != 0 || err == nil {
		return
	}
	message := strings.TrimPrefix(err.Error(), "ERR ")
	switch {
	case errors.Is(err, errArrowFixedBudget), message == "Arrow HASH aggregate value exceeds fixed-point budget":
		t.failure = joinedUnionNativeBudget
	case message == "Arrow segment table join unavailable":
		t.failure = joinedUnionNativeUnavailable
	case message == "Arrow segment worker queue is full":
		t.failure = joinedUnionNativeQueueFull
	case strings.HasPrefix(err.Error(), "NOPERM "):
		t.failure = joinedUnionNativeDenied
	case strings.HasPrefix(err.Error(), "ERR unknown command"):
		t.failure = joinedUnionNativeUnsupported
	case message == "invalid Arrow segment table join":
		t.failure = joinedUnionNativeInvalidData
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		t.failure = joinedUnionNativeCanceled
	default:
		var status adbc.Error
		if errors.As(err, &status) {
			switch status.Code {
			case adbc.StatusInvalidData:
				t.failure = joinedUnionNativeInvalidData
			case adbc.StatusCancelled, adbc.StatusTimeout:
				t.failure = joinedUnionNativeCanceled
			case adbc.StatusUnauthorized, adbc.StatusUnauthenticated:
				t.failure = joinedUnionNativeDenied
			}
		}
		if t.failure == 0 {
			t.failure = joinedUnionNativeOther
		}
	}
}

type arrowJoinedUnionSourceKey struct{}
type arrowJoinedUnionArmLimitKey struct{}

type arrowJoinedUnionBranch struct {
	plan *selectPlan
	sum  *Func
}

func (e *executor) arrowJoinedUnionTarget(ctx context.Context, sel *SelectStmt) *SelectStmt {
	if os.Getenv("REDIS_ARROW_JOINED_UNION_SUM") != "1" || ctx.Value(arrowJoinedUnionSourceKey{}) != nil {
		return nil
	}
	target := joinedUnionSumTarget(sel)
	if target == nil {
		return nil
	}
	recordJoinedUnionAdmission(ctx, joinedUnionTargetSeen)
	if e.planOnly || e.outer != nil || len(e.params) != 0 || len(e.paramTypes) != 0 || !e.managedSegmentStarAvailable(ctx) {
		return nil
	}
	if e.store.client.(*directRedisClient).segmentJoinExecution {
		recordJoinedUnionAdmission(ctx, joinedUnionTargetCapability)
		return target
	}
	return nil
}

func joinedUnionSumTarget(sel *SelectStmt) *SelectStmt {
	if len(sel.Joins) != 2 || sel.From == nil || sel.FromSelect != nil || sel.FromFunc != nil ||
		len(sel.With) != 0 || sel.Where == nil || len(sel.GroupBy) != 4 || sel.GroupingSets != nil ||
		sel.Distinct || len(sel.DistinctOn) != 0 || sel.Having != nil || sel.Qualify != nil {
		return nil
	}
	var target *SelectStmt
	for _, join := range sel.Joins {
		if !join.Comma || join.On != nil || join.Natural || len(join.Using) != 0 || len(join.Columns) != 0 ||
			join.Func != nil || join.Lateral || len(join.Group) != 0 {
			return nil
		}
		if join.Select == nil {
			if join.Table == nil {
				return nil
			}
			continue
		}
		if target != nil || join.Table != nil || join.Alias == "" || join.Select.SetOp == nil {
			return nil
		}
		target = join.Select
	}
	return target
}

// Admit only identity UNION ALL conversions and pure, already-bound inner
// leaves. The private grouped plans may omit their unused output columns.
func joinedUnionSumLeaves(root *selectPlan, env *evalEnv) ([]*selectPlan, bool) {
	if root == nil || root.setop == nil || len(root.items) != 4 {
		return nil, false
	}
	var leaves []*selectPlan
	nodes := 0
	var collect func(*selectPlan) bool
	collect = func(plan *selectPlan) bool {
		nodes++
		if nodes > 2*arrowJoinedUnionArms-1 || plan == nil || plan.sel == nil ||
			len(plan.items) != len(root.items) || len(plan.sel.With) != 0 {
			return false
		}
		for i, item := range plan.items {
			if item.typ != root.items[i].typ {
				return false
			}
		}
		if set := plan.setop; set != nil {
			return collect(set.left) && collect(set.right)
		}
		if len(leaves) == arrowJoinedUnionArms || !streamedUnionSafe(plan) || !joinedUnionSumLeaf(plan, env) {
			return false
		}
		leaves = append(leaves, plan)
		return true
	}
	ok := collect(root)
	return leaves, ok && len(leaves) == arrowJoinedUnionArms && streamedUnionSafe(root)
}

func joinedUnionSumLeaf(leaf *selectPlan, env *evalEnv) bool {
	jp := leaf.meta.join
	if jp == nil || len(jp.items) != 2 || len(jp.merged) != 0 || len(jp.unseen) != 0 || leaf.sel.Where == nil {
		return false
	}
	for _, item := range jp.items {
		if !joinedUnionPureInner(item) {
			return false
		}
	}
	fact, decimal := -1, 0
	for _, item := range leaf.items {
		col, ok := arrowFixedColumn(leaf.meta, item.expr)
		owners, local := jp.itemsOf(item.expr)
		if !ok || !local || len(owners) != 1 || col.Type != item.typ || col.Encoding != "" ||
			fact >= 0 && fact != owners[0] {
			return false
		}
		fact = owners[0]
		if col.Type.Kind == KindDecimal && arrowFixedComparable(col.Type) && col.Type.Precision <= 18 {
			decimal++
		} else if !col.Type.Kind.isInteger() {
			return false
		}
	}
	var edges, filters int
	dim := 1 - fact
	for _, term := range conjuncts(leaf.sel.Where, nil) {
		if edge, ok := snowflakeEdgeOf(jp, term); ok {
			col, found := arrowFixedColumn(leaf.meta, &ColumnRef{Name: edge.aCol})
			if !found || !col.Type.Kind.isInteger() {
				return false
			}
			edges++
			continue
		}
		owners, local := jp.itemsOf(term)
		ref, op, value, compare := comparison(term)
		if !local || len(owners) != 1 || owners[0] != dim || !compare || op != "=" ||
			!foldable(value) || !isConstantTree(value) {
			return false
		}
		col, found := arrowFixedColumn(leaf.meta, ref)
		var fixed arrowFixedBinding
		if !found || !col.Type.Kind.isInteger() || !fixed.filter(term, leaf.meta, env) {
			return false
		}
		filters++
	}
	return decimal == 1 && edges == 1 && filters == 2
}

func joinedUnionPureInner(item *joinItem) bool {
	return item.base != nil && (item.kind == "" || item.kind == "INNER" || item.kind == "CROSS") &&
		item.on == nil && item.lateral == nil && !item.natural && !item.nullable && !item.isolated &&
		len(item.using) == 0 && len(item.scopeRels) == 0
}

func (e *executor) canDeferJoinedUnionSum(ctx context.Context, plan *selectPlan) bool {
	recordJoinedUnionAdmission(ctx, joinedUnionBindReached)
	leaves, ok := joinedUnionSumLeaves(plan, e.newEnv(ctx, nil, nil))
	if !ok {
		return false
	}
	recordJoinedUnionAdmission(ctx, joinedUnionLeavesBound)
	var measure ColType
	for _, item := range plan.items {
		if item.typ.Kind == KindDecimal {
			measure = item.typ
		}
	}
	for _, leaf := range leaves {
		if !e.boundedJoinedUnionSources(ctx, leaf.meta.join.items, measure) {
			return false
		}
	}
	recordJoinedUnionAdmission(ctx, joinedUnionSourcesBound)
	return true
}

func (e *executor) boundedJoinedUnionSources(ctx context.Context, items []*joinItem, measure ColType) bool {
	var rows, pages, size int64
	digits := int(measure.Precision)
	for _, item := range items {
		m := item.base
		if !e.scalarCohortSource(ctx, m) || m.SnapshotOverlay || len(m.SnapshotSegments) != 0 ||
			*m.SnapshotRows <= 0 || *m.SnapshotRows > arrowJoinedUnionRows-rows ||
			m.SnapshotArrow == nil || m.SnapshotArrow.Data != snapshotDataID(m.prefix()) {
			return false
		}
		all, err := m.SnapshotArrow.allPages(*m.SnapshotRows)
		if err != nil || int64(len(all)) > arrowJoinedUnionPages-pages {
			return false
		}
		rows += *m.SnapshotRows
		pages += int64(len(all))
		digits += len(strconv.FormatInt(*m.SnapshotRows, 10))
		for _, p := range all {
			bytes := int64(m.SnapshotArrow.Pages[p].IPCBytes)
			if bytes < 1 || bytes > arrowJoinedUnionBytes-size {
				return false
			}
			size += bytes
		}
	}
	// Even an unfiltered Cartesian product of the pinned inputs has a
	// coefficient whose SUM fits Decimal128 before inter-branch merging.
	return digits <= 38
}

func (e *executor) arrowJoinedUnionAggregate(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func,
	params []Value,
) ([]aggGroup, bool, error) {
	if os.Getenv("REDIS_ARROW_JOINED_UNION_SUM") != "1" || wp.none || wp.keys != nil ||
		len(params) != 0 || plan.meta == nil || plan.meta.join == nil || len(aggs) != 1 {
		return nil, false, nil
	}
	recordJoinedUnionAdmission(ctx, joinedUnionAggregateReached)
	branches, groups, typ, ok := e.bindJoinedUnionSum(ctx, plan, wp, aggs[0])
	if !ok {
		return nil, false, nil
	}
	recordJoinedUnionAdmission(ctx, joinedUnionBranchesBound)
	sums := make(map[string]*accumulator)
	var out []aggGroup
	var accumulators []*accumulator
	keys := make([]Value, len(groups))
	for i, arm := range branches {
		armCtx := context.WithValue(ctx, arrowJoinedUnionArmLimitKey{}, arm.plan)
		var trace *joinedUnionNativeTrace
		if i == 0 && os.Getenv(joinedUnionNativeTraceOption) == "1" {
			trace = &joinedUnionNativeTrace{}
			armCtx = context.WithValue(armCtx, joinedUnionNativeTraceKey{}, trace)
		}
		partial, used, err := e.arrowSegmentTableJoin(armCtx, arm.plan, wherePlan{residual: arm.plan.sel.Where}, []*Func{arm.sum}, nil)
		if trace != nil {
			trace.failed(err)
			if used && err == nil {
				trace.reached(joinedUnionNativeArmCompleted)
			}
			if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
				m.managedJoinedUnionFirstArmAdmission.Store(trace.milestones)
				m.managedJoinedUnionFirstArmFailure.Store(trace.failure)
			}
		}
		if err != nil || !used {
			return nil, false, cancelled(ctx)
		}
		recordJoinedUnionAdmission(ctx, joinedUnionNativeArmReturned)
		for i, group := range partial {
			if err := fixedJoinCheckpoint(ctx, i); err != nil {
				return nil, true, err
			}
			for k, col := range groups {
				v, ok := group.rep[col.Name]
				if !ok || v.T != col.Type {
					return nil, false, nil
				}
				keys[k] = v
			}
			v, ok := group.results[arm.sum]
			if !ok || v.T != typ || !v.Null && v.D == nil {
				return nil, false, nil
			}
			key := rowKey(keys)
			a := sums[key]
			if a == nil {
				if len(sums) >= arrowFixedGroupLimit {
					return nil, false, nil
				}
				a = newAccumulator(aggs[0])
				sums[key] = a
				accumulators = append(accumulators, a)
				out = append(out, aggGroup{rep: group.rep, results: make(map[*Func]Value, 1)})
			}
			a.add(v)
		}
	}
	env := e.newEnv(ctx, plan.meta.types(), nil)
	for i, group := range out {
		if err := fixedJoinCheckpoint(ctx, i); err != nil {
			return nil, true, err
		}
		value, err := accumulators[i].result(env, typ)
		if err != nil {
			return nil, false, cancelled(ctx)
		}
		group.results[aggs[0]] = value
	}
	recordJoinedUnionAdmission(ctx, joinedUnionPartialsMerged)
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.managedJoinedUnionArms.Add(int64(len(branches)))
	}
	return out, true, nil
}

func (e *executor) bindJoinedUnionSum(ctx context.Context, plan *selectPlan, wp wherePlan, sum *Func,
) ([]arrowJoinedUnionBranch, []columnMeta, ColType, bool) {
	jp := plan.meta.join
	if len(jp.items) != 3 || len(jp.merged) != 0 || len(jp.unseen) != 0 || plan.windowed() ||
		plan.distinct || plan.grouping != nil || plan.having != nil || len(plan.outerAggs) != 0 ||
		len(plan.extraNeed) != 0 || len(plan.sel.GroupBy) != 4 {
		return nil, nil, ColType{}, false
	}
	unionAt := -1
	var dimensions []*joinItem
	for i, item := range jp.items {
		if !joinedUnionPureInner(item) {
			return nil, nil, ColType{}, false
		}
		if l := item.base.lazy; l != nil && l.arrowJoinedUnion {
			if unionAt >= 0 {
				return nil, nil, ColType{}, false
			}
			unionAt = i
		} else {
			dimensions = append(dimensions, item)
		}
	}
	if unionAt < 0 {
		return nil, nil, ColType{}, false
	}
	recordJoinedUnionAdmission(ctx, joinedUnionLazyInputBound)
	union := jp.items[unionAt]
	root := union.base.lazy.sq.plan
	name, sumOK := exactJoinSum(sum)
	typ, err := inferType(sum, plan.meta.types(), nil)
	if !sumOK || err != nil || typ.Kind != KindDecimal || sum.WithinGroup || sum.Nulls != NullsUnspecified || sum.JSON != nil {
		return nil, nil, ColType{}, false
	}
	slots := make(map[string]int, len(union.base.Columns))
	for i, col := range union.view().Columns {
		slots[col.Name] = i
	}
	measure, found := slots[name]
	if !found || root.items[measure].typ.Kind != KindDecimal || root.items[measure].typ.Scale != typ.Scale {
		return nil, nil, ColType{}, false
	}
	recordJoinedUnionAdmission(ctx, joinedUnionSumBound)
	need := aggregateRepresentativeNeed(plan, []*Func{sum})
	groups := make([]columnMeta, 0, len(plan.sel.GroupBy))
	for _, ref := range plan.sel.GroupBy {
		col, ok := arrowFixedColumn(plan.meta, ref)
		owners, local := jp.itemsOf(ref)
		if !ok || !local || len(owners) != 1 || owners[0] == unionAt ||
			!col.Type.Kind.isInteger() && (col.Type.Kind != KindString || col.Type.Fixed || col.Type.Collation != "") {
			return nil, nil, ColType{}, false
		}
		groups = append(groups, col)
		delete(need, col.Name)
	}
	if len(need) != 0 {
		return nil, nil, ColType{}, false
	}
	recordJoinedUnionAdmission(ctx, joinedUnionGroupKeysBound)
	if !boundJoinedUnionPredicates(plan, wp, unionAt, e.newEnv(ctx, plan.meta.types(), nil)) {
		return nil, nil, ColType{}, false
	}
	recordJoinedUnionAdmission(ctx, joinedUnionPredicatesBound)
	leaves, ok := joinedUnionSumLeaves(root, e.newEnv(ctx, nil, nil))
	if !ok {
		return nil, nil, ColType{}, false
	}
	branches := make([]arrowJoinedUnionBranch, 0, len(leaves))
	for _, leaf := range leaves {
		joined := *leaf.meta.join
		joined.items = append(slices.Clone(joined.items), dimensions...)
		prefixes := make(map[string]bool, len(joined.items))
		for _, item := range joined.items {
			if prefixes[item.prefix] {
				return nil, nil, ColType{}, false
			}
			prefixes[item.prefix] = true
		}
		if !e.boundedJoinedUnionSources(ctx, joined.items, root.items[measure].typ) {
			return nil, nil, ColType{}, false
		}
		pushed, ok := pushableCopy(arrowWherePredicate(wp), func(ref *ColumnRef) (Expr, bool) {
			if ref.Outer != 0 {
				return nil, false
			}
			if i, replaced := slots[ref.Name]; replaced {
				return leaf.items[i].expr, true
			}
			copy := *ref
			return &copy, true
		})
		if !ok {
			return nil, nil, ColType{}, false
		}
		meta := *leaf.meta
		meta.join = &joined
		meta.Columns = slices.Clone(meta.Columns)
		// Match planJoin's logical columns so slots stay relation-qualified.
		// The native binder resolves and checks physical fields on each item view.
		for _, item := range dimensions {
			for _, col := range item.base.Columns {
				meta.Columns = append(meta.Columns, columnMeta{
					Name: item.prefix + col.Name, label: col.outputName(), Type: col.Type, Nullable: true,
				})
			}
		}
		branchSum := *sum
		branchSum.Args = []Expr{leaf.items[measure].expr}
		where := andAll([]Expr{leaf.sel.Where, pushed})
		branches = append(branches, arrowJoinedUnionBranch{
			plan: &selectPlan{meta: &meta, sel: &SelectStmt{GroupBy: plan.sel.GroupBy, Where: where}},
			sum:  &branchSum,
		})
	}
	return branches, groups, typ, true
}

func boundJoinedUnionPredicates(plan *selectPlan, wp wherePlan, union int, env *evalEnv) bool {
	jp := plan.meta.join
	edges, filters := map[int]bool{}, map[int]bool{}
	var text bool
	where := arrowWherePredicate(wp)
	if where == nil {
		return false
	}
	for _, term := range conjuncts(where, nil) {
		if edge, ok := snowflakeEdgeOf(jp, term); ok {
			side := edge.a
			if side == union {
				side = edge.b
			} else if edge.b != union {
				return false
			}
			ref, found := arrowFixedColumn(plan.meta, &ColumnRef{Name: edge.aCol})
			if edges[side] || !found || !ref.Type.Kind.isInteger() {
				return false
			}
			edges[side] = true
			continue
		}
		owners, local := jp.itemsOf(term)
		if !local || len(owners) != 1 || owners[0] == union || filters[owners[0]] {
			return false
		}
		if _, match, ok := bindArrowMultiJoinText(plan.meta, term, true); ok && match.Op == "in" &&
			len(match.Values) == 2 && !text {
			text = true
		} else {
			ref, op, value, ok := comparison(term)
			if !ok || op != "=" || !foldable(value) || !isConstantTree(value) {
				return false
			}
			col, found := arrowFixedColumn(plan.meta, ref)
			var fixed arrowFixedBinding
			if !found || !col.Type.Kind.isInteger() || !fixed.filter(term, plan.meta, env) {
				return false
			}
		}
		filters[owners[0]] = true
	}
	return len(edges) == 2 && len(filters) == 2 && text
}
