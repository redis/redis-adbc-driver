// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"math"
	"slices"
	"strings"
)

const arrowCandidateKeyCountLimit = 4096
const arrowCandidateBranchRows = 32 * 1024

type arrowCandidateKeyCountJoin struct {
	candidate *selectPlan
	where     wherePlan
	key       string
	tails     [2]*tableMeta
	fields    [2]columnMeta
}

func (e *executor) arrowCandidateKeyCountRows(ctx context.Context, plan *selectPlan, wp wherePlan, params []Value) ([]map[string]Value, bool, error) {
	if plan.meta == nil || plan.meta.join == nil || !arrowProfileOptimization(ctx, "REDIS_ARROW_CANDIDATE_KEY_COUNT_JOIN") ||
		wp.none || wp.keys != nil || len(params) != 0 || e.outer != nil ||
		!e.managedSegmentStarAvailable(ctx) || !e.store.client.(*directRedisClient).segmentRangeCount {
		return nil, false, nil
	}
	bound, ok := bindArrowCandidateKeyCountJoin(plan, e.newEnv(ctx, plan.meta.types(), nil))
	if !ok {
		return nil, false, nil
	}
	var branchRows int64
	for _, item := range bound.candidate.meta.join.items {
		if !e.scalarCohortSource(ctx, item.base) || *item.base.SnapshotRows <= 0 ||
			*item.base.SnapshotRows > arrowCandidateBranchRows-branchRows {
			return nil, false, nil
		}
		branchRows += *item.base.SnapshotRows
	}
	for i, tail := range bound.tails {
		if !e.scalarCohortSource(ctx, tail) || tail.SnapshotOverlay || len(tail.SnapshotSegments) != 0 ||
			*tail.SnapshotRows <= 0 || *tail.SnapshotRows > arrowSegmentKeysetRows || tail.SnapshotArrow == nil ||
			tail.SnapshotArrow.Data != snapshotDataID(tail.prefix()) {
			return nil, false, nil
		}
		scale, projected := tail.SnapshotArrow.columnScale(bound.fields[i].field())
		if !projected || scale != 0 {
			return nil, false, nil
		}
	}

	count := &Func{Name: "COUNT", Star: true}
	groups, used, err := e.arrowSegmentTableJoin(ctx, bound.candidate, bound.where, []*Func{count}, nil)
	if err != nil || !used {
		return nil, used, err
	}
	if len(groups) > arrowCandidateKeyCountLimit {
		return nil, false, nil
	}
	keys := make([]int64, 0, len(groups))
	for _, group := range groups {
		key, exists := group.rep[bound.key]
		if !exists || !key.T.Kind.isInteger() || !key.Null && key.I == math.MaxInt64 {
			return nil, false, nil
		}
		if !key.Null {
			keys = append(keys, key.I)
		}
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)

	var counts [2]map[int64]int64
	if len(keys) != 0 {
		// Reusing one field in all four RANGECOUNT roles with quantity
		// < key+1 counts precisely the non-NULL duplicates of each key.
		probes := make([]arrowRangeProbe, len(keys))
		for i, key := range keys {
			probes[i] = arrowRangeProbe{key: key, bucket: key, threshold: key + 1}
		}
		for i, tail := range bound.tails {
			field := bound.fields[i].field()
			spec := arrowRangeCountPlan{Key: field, Bucket: field, Quantity: field, Group: field}
			matches, used, err := e.readArrowRangeCounts(ctx, tail, spec, probes, nil)
			if err != nil || !used {
				return nil, used, err
			}
			counts[i] = make(map[int64]int64, len(matches))
			for match, n := range matches {
				if match.probe < 0 || match.probe >= len(keys) || match.group != keys[match.probe] {
					return nil, false, nil
				}
				counts[i][match.group] = n
			}
		}
	}
	rows, ok := expandArrowCandidateKeyCountGroups(groups, count, bound.key, counts)
	if !ok {
		return nil, false, nil
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.managedCandidateKeyCountJoins.Add(1)
		metrics.managedCandidateKeyCountKeys.Add(int64(len(keys)))
	}
	return rows, true, nil
}

func expandArrowCandidateKeyCountGroups(groups []aggGroup, count *Func, keyName string, counts [2]map[int64]int64) ([]map[string]Value, bool) {
	var rows []map[string]Value
	for _, group := range groups {
		key := group.rep[keyName]
		if key.Null {
			continue
		}
		first, second := counts[0][key.I], counts[1][key.I]
		if first == 0 || second == 0 {
			continue
		}
		n := group.results[count]
		if n.Null || n.T != typeInt64 || n.I < 1 {
			return nil, false
		}
		// A division before each product bounds both arithmetic and output.
		available := int64(arrowCandidateKeyCountLimit - len(rows))
		if first < 1 || second < 1 || first > available/second || n.I > available/(first*second) {
			return nil, false
		}
		for range n.I * first * second {
			rows = append(rows, group.rep)
		}
	}
	return rows, true
}

// Admit an integer tree with two independently filtered leaves at depths
// one and two, and one unfiltered depth-two chain. Only the chain whose two
// equalities share its intermediate key can be replaced by two duplicate
// counts. No uniqueness or foreign-key constraint is used.
func bindArrowCandidateKeyCountJoin(plan *selectPlan, env *evalEnv) (arrowCandidateKeyCountJoin, bool) {
	var bound arrowCandidateKeyCountJoin
	if plan.meta == nil || plan.meta.join == nil || plan.aggregate || plan.distinct || plan.windowed() ||
		plan.hasCorrelated() || len(plan.extraNeed) != 0 || plan.hasSetReturning() || plan.qualify != nil {
		return bound, false
	}
	jp := plan.meta.join
	if len(jp.items) != 6 || len(jp.merged) != 0 || len(jp.unseen) != 0 {
		return bound, false
	}
	var terms []Expr
	if plan.sel.Where != nil {
		terms = conjuncts(plan.sel.Where, nil)
	}
	for _, item := range jp.items {
		if item.base == nil || item.kind != "" && item.kind != "INNER" && item.kind != "CROSS" ||
			item.nullable || item.lateral != nil || item.natural || item.isolated ||
			len(item.using) != 0 || len(item.scopeRels) != 0 {
			return bound, false
		}
		if item.on != nil {
			terms = conjuncts(item.on, terms)
		}
	}
	var neighbors [6][]int
	var edges []snowflakeEdge
	var filters []Expr
	textLeaf, rangeLeaf := -1, -1
	hasLower, hasUpper := false, false
	var numeric arrowFixedBinding
	for _, term := range terms {
		if edge, ok := snowflakeEdgeOf(jp, term); ok {
			if !candidateIntegerColumns(plan.meta, term) ||
				slices.Contains(neighbors[edge.a], edge.b) {
				return bound, false
			}
			edges = append(edges, edge)
			neighbors[edge.a] = append(neighbors[edge.a], edge.b)
			neighbors[edge.b] = append(neighbors[edge.b], edge.a)
			continue
		}
		refs, movable := jp.itemsOf(term)
		if !movable || len(refs) != 1 {
			return bound, false
		}
		if _, op, _, ok := arrowMultiJoinTextComparison(plan.meta, term); ok && op == "eq" && textLeaf < 0 {
			textLeaf = refs[0]
		} else {
			ref, op, constant, ok := comparison(term)
			if !ok || !isConstantTree(constant) ||
				op != ">=" && op != "<=" || op == ">=" && hasLower || op == "<=" && hasUpper ||
				rangeLeaf >= 0 && rangeLeaf != refs[0] {
				return bound, false
			}
			col, found := arrowFixedColumn(plan.meta, ref)
			if !found || !col.Type.Kind.isInteger() || !numeric.filter(term, plan.meta, env) {
				return bound, false
			}
			rangeLeaf = refs[0]
			hasLower, hasUpper = hasLower || op == ">=", hasUpper || op == "<="
		}
		filters = append(filters, term)
	}
	if len(edges) != 5 || textLeaf < 0 || rangeLeaf < 0 || textLeaf == rangeLeaf || !hasLower || !hasUpper ||
		len(neighbors[textLeaf]) != 1 || len(neighbors[rangeLeaf]) != 1 {
		return bound, false
	}
	root, bridge := neighbors[textLeaf][0], neighbors[rangeLeaf][0]
	if root == rangeLeaf || bridge == root || bridge == textLeaf || len(neighbors[root]) != 3 ||
		len(neighbors[bridge]) != 2 || !slices.Contains(neighbors[bridge], root) {
		return bound, false
	}
	var middle, terminal = -1, -1
	for _, item := range neighbors[root] {
		if item != textLeaf && item != bridge {
			middle = item
		}
	}
	if middle < 0 || len(neighbors[middle]) != 2 {
		return bound, false
	}
	for _, item := range neighbors[middle] {
		if item != root {
			terminal = item
		}
	}
	if terminal < 0 || terminal == textLeaf || terminal == rangeLeaf || terminal == bridge ||
		len(neighbors[terminal]) != 1 {
		return bound, false
	}

	key, middleKey := candidateEdgeColumns(edges, root, middle)
	sharedKey, tailKey := candidateEdgeColumns(edges, middle, terminal)
	if key == "" || tailKey == "" || sharedKey != middleKey {
		return bound, false
	}
	for i, item := range [2]int{middle, terminal} {
		name := [2]string{middleKey, tailKey}[i]
		col, found := arrowFixedColumn(jp.items[item].view(), &ColumnRef{Name: name})
		if !found || !col.Type.Kind.isInteger() || col.Encoding != "" {
			return bound, false
		}
		bound.tails[i], bound.fields[i] = jp.items[item].base, col
	}

	need := aggregateRepresentativeNeed(plan, nil)
	need[key] = true
	for _, item := range plan.items {
		volatile := false
		walkExpr(item.expr, func(expr Expr) {
			if f, ok := expr.(*Func); ok && volatileFuncs[f.Name] {
				volatile = true
			}
		})
		if volatile {
			return bound, false
		}
	}
	for _, order := range plan.order {
		if _, ok := arrowComputeColumn(order.expr); !ok {
			return bound, false
		}
	}
	if len(need) > 8 {
		return bound, false
	}
	names := make([]string, 0, len(need))
	for name := range need {
		col, ok := arrowFixedColumn(plan.meta, &ColumnRef{Name: name})
		if !ok || !strings.HasPrefix(col.Name, jp.items[root].prefix) ||
			!col.Type.Kind.isInteger() && (col.Type.Kind != KindString || col.Type.Fixed || col.Type.Collation != "") {
			return bound, false
		}
		names = append(names, name)
	}
	slices.Sort(names)
	groupBy := make([]Expr, 0, len(names))
	for _, name := range names {
		groupBy = append(groupBy, &ColumnRef{Name: name})
	}
	for _, edge := range edges {
		if edge.a != middle && edge.b != middle && edge.a != terminal && edge.b != terminal {
			filters = append(filters, edge.expr)
		}
	}
	items := make([]*joinItem, 0, 4)
	for i, at := range [4]int{root, textLeaf, bridge, rangeLeaf} {
		item := *jp.items[at]
		item.kind, item.on, item.comma = "INNER", nil, false
		item.pushed, item.extra = nil, nil
		if i == 0 {
			item.kind = ""
		}
		items = append(items, &item)
	}
	meta, join := *plan.meta, *jp
	join.items, meta.join = items, &join
	bound.candidate = &selectPlan{meta: &meta, sel: &SelectStmt{GroupBy: groupBy}}
	bound.where, bound.key = wherePlan{residual: andAll(filters)}, key
	return bound, true
}

func candidateIntegerColumns(meta *tableMeta, expr Expr) bool {
	pair := expr.(*Binary) // snowflakeEdgeOf already checked this shape
	left, leftOK := arrowFixedColumn(meta, pair.L)
	right, rightOK := arrowFixedColumn(meta, pair.R)
	return leftOK && rightOK && !pair.nested && left.Type.Kind.isInteger() && left.Type == right.Type
}

func candidateEdgeColumns(edges []snowflakeEdge, from, to int) (string, string) {
	for _, edge := range edges {
		if edge.a == from && edge.b == to {
			return edge.aCol, edge.bCol
		}
		if edge.b == from && edge.a == to {
			return edge.bCol, edge.aCol
		}
	}
	return "", ""
}
