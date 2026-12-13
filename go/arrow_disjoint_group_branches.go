// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"os"
	"slices"
)

// Split a disjunction only when each arm requires a different exact
// integer value of the same GROUP BY column. Each group then exists in
// at most one arm even if the input contains duplicate or NULL keys.
func bindArrowDisjointGroupBranches(plan *selectPlan, wp wherePlan, env *evalEnv) []wherePlan {
	if wp.none || wp.keys != nil || plan.meta.join == nil || len(plan.meta.join.items) < 3 ||
		plan.grouping != nil || len(plan.outerAggs) != 0 || arrowWherePredicate(wp) == nil {
		return nil
	}
	groups := make(map[string]bool)
	for _, expr := range plan.sel.GroupBy {
		if col, ok := arrowFixedColumn(plan.meta, expr); ok && col.Type.Kind.isInteger() {
			groups[col.Name] = true
		}
	}
	if len(groups) == 0 {
		return nil
	}
	terms := conjuncts(arrowWherePredicate(wp), nil)
	for at, term := range terms {
		arms := []Expr{term}
		for i := 0; i < len(arms) && len(arms) <= 4; {
			if or, ok := arms[i].(*Binary); ok && or.Op == "OR" && !or.nested {
				arms[i] = or.L
				arms = append(arms, or.R)
				continue
			}
			i++
		}
		if len(arms) < 2 || len(arms) > 4 {
			continue
		}
		values := make(map[int64]bool, len(arms))
		column := ""
		for _, arm := range arms {
			for _, leaf := range conjuncts(arm, nil) {
				if b, ok := leaf.(*Binary); !ok || b.nested {
					continue
				}
				ref, op, rhs, ok := comparison(leaf)
				if !ok || op != "=" || !groups[ref.Name] || (column != "" && column != ref.Name) || !isConstantTree(rhs) {
					continue
				}
				value, err := env.eval(rhs)
				if err != nil || value.Null || !value.T.Kind.isInteger() || values[value.I] {
					continue
				}
				column = ref.Name
				values[value.I] = true
				break
			}
		}
		if len(values) != len(arms) {
			continue
		}
		branchTerms := slices.Clone(terms)
		branches := make([]wherePlan, len(arms))
		for i, arm := range arms {
			branchTerms[at] = arm
			branches[i].residual = andAll(branchTerms)
		}
		return branches
	}
	return nil
}

func (e *executor) arrowDisjointGroupBranches(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, bool, error) {
	if os.Getenv("REDIS_ARROW_DISJOINT_GROUP_BRANCHES") != "1" || !e.managedSegmentStarAvailable(ctx) {
		return nil, false, nil
	}
	branches := bindArrowDisjointGroupBranches(plan, wp, e.newEnv(ctx, plan.meta.types(), params))
	if len(branches) == 0 {
		return nil, false, nil
	}
	var groups []aggGroup
	var used bool
	if e.canParallelArrowDisjointGroups(ctx, plan, branches, aggs, params) {
		var err error
		groups, used, err = e.parallelArrowDisjointGroups(ctx, branches, func(local *executor, branch wherePlan) ([]aggGroup, bool, error) {
			return local.arrowSegmentTableJoin(ctx, plan, branch, aggs, params)
		})
		if err != nil {
			return nil, used, err
		}
	}
	if !used {
		for _, branch := range branches {
			partial, used, err := e.arrowSegmentTableJoin(ctx, plan, branch, aggs, params)
			if err != nil || !used {
				return nil, used, err
			}
			if len(groups)+len(partial) > arrowExtendedJoinGroupLimit {
				return nil, false, nil
			}
			groups = append(groups, partial...)
		}
	}
	if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
		m.disjointGroupBranches.Add(int64(len(branches)))
	}
	return groups, true, nil
}
