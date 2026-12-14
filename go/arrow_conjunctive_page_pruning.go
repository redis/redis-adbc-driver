// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "slices"

const arrowConjunctivePagePruningOption = "REDIS_ARROW_LOCAL_INTEGER_CONJUNCTIVE_PRUNING"

type arrowMultiJoinOrderBinder func(wherePlan, []int) (arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool)

type arrowConjunctivePageInventory struct {
	order      []int
	buildPages [][]int // indexed by the original FROM item
}

// Reuse the existing disjoint branch planner and manifest pruning. A
// common leading integer edge lets Redis's exact filtered build keys
// prove the union of the separate probe page selections. Limiting
// the graph to independent fact edges prevents build-to-build pruning
// from changing that key domain between arms.
func proveArrowConjunctivePageInventory(plan *selectPlan, wp wherePlan, env *evalEnv, program arrowTableJoinProgram,
	bind arrowMultiJoinOrderBinder) (arrowConjunctivePageInventory, bool) {
	var inventory arrowConjunctivePageInventory
	if program.conjunctiveArms != 1 {
		return inventory, false
	}
	jp := plan.meta.join
	owner, local := jp.itemsOf(program.conjunctiveTerm)
	if !local || len(owner) != 1 {
		return inventory, false
	}
	branches := bindArrowDisjointGroupBranchesFor(plan, wp, env, program.conjunctiveTerm)
	if len(branches) < 2 {
		return inventory, false
	}
	inventory.buildPages = make([][]int, len(jp.items))
	var probeKey, firstBuildKey string
	for _, branch := range branches {
		_, arm, choice, ok := bind(branch, nil)
		if !ok || len(choice.order) != len(jp.items) || choice.order[1] != owner[0] ||
			!arrowConjunctiveInventoryStar(arm) {
			return inventory, false
		}
		key := arm.Dimensions[0].Keys[0]
		probe, build := arm.Fields[key[0]].Name, arm.Fields[key[1]].Name
		if probe != jp.items[choice.order[0]].base.SnapshotArrow.Filter {
			return inventory, false
		}
		if inventory.order == nil {
			inventory.order, probeKey, firstBuildKey = choice.order, probe, build
		} else if choice.order[0] != inventory.order[0] || probe != probeKey || build != firstBuildKey {
			return inventory, false
		}
		for d, item := range choice.order[1:] {
			table := jp.items[item].base
			pages, err := table.SnapshotArrow.allPages(*table.SnapshotRows)
			if err != nil || len(pages) == 0 {
				return inventory, false
			}
			pages = tableJoinBuildPages(arm, d, table.SnapshotArrow, pages)
			inventory.buildPages[item] = append(inventory.buildPages[item], pages...)
		}
	}
	for _, item := range inventory.order[1:] {
		pages := inventory.buildPages[item]
		slices.Sort(pages)
		inventory.buildPages[item] = slices.Compact(pages)
	}
	return inventory, true
}

func arrowConjunctiveInventoryStar(program arrowTableJoinProgram) bool {
	if len(program.Dimensions) < 2 || len(program.WhereArms) != 0 {
		return false
	}
	for d, dimension := range program.Dimensions {
		if dimension.Left || dimension.Anti || len(dimension.Keys) != 1 {
			return false
		}
		key := dimension.Keys[0]
		if program.Fields[key[0]].Relation != 0 || program.Fields[key[1]].Relation != d+1 {
			return false
		}
	}
	return true
}
