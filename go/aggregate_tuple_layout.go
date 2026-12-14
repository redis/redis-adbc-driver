// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

// Source positions are invariant for every tuple produced by this plan.
// Prepare them once instead of rebuilding column-membership maps per row.
type aggregateTupleLayout struct {
	distinctSlots, suffixSlots []int
	groupSlots                 []int
	directGroups               bool
	reuseGroupKey              bool
}

func (p *tupleAggregatePlan) prepareTupleLayout() {
	p.preparedLayout = nil
	if !arrowReadOptimizationEnabled("REDIS_AGGREGATE_PREPARED_TUPLES") {
		return
	}
	layout := &aggregateTupleLayout{reuseGroupKey: true, directGroups: len(p.argExprs) == 0}
	position := func(name string) int {
		for i, col := range p.cols {
			if col.Name == name {
				return i
			}
		}
		return -1
	}
	prefix := map[string]bool{}
	for _, expr := range p.groupExprs {
		if col, ok := expr.(*ColumnRef); ok {
			prefix[col.Name] = true
			index := position(col.Name)
			if index < 0 || col.Outer != 0 || col.whole != nil || col.outerAgg != nil || col.item != "" {
				layout.directGroups = false
			}
			layout.groupSlots = append(layout.groupSlots, index)
		} else {
			layout.directGroups = false
		}
	}
	for _, col := range p.distinct {
		index := -1
		for i, source := range p.cols {
			if source.Name == col.Name {
				index = i
				break
			}
		}
		if index < 0 {
			return
		}
		layout.distinctSlots = append(layout.distinctSlots, index)
		prefix[col.Name] = true
	}
	if !p.countGroups && !p.partialGroups {
		for i, col := range p.cols {
			if !prefix[col.Name] {
				layout.suffixSlots = append(layout.suffixSlots, i)
			}
		}
	}
	for _, keep := range p.groupKeyMask {
		layout.reuseGroupKey = layout.reuseGroupKey && keep
	}
	layout.reuseGroupKey = layout.reuseGroupKey && len(layout.distinctSlots) == 0 && len(layout.suffixSlots) == 0
	p.preparedLayout = layout
}
