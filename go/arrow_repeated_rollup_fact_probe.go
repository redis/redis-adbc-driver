// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

// Choose the measure's table only when two independently verified strict
// INNER edges connect it directly to both other immutable sources. An
// ordinary native build retains all dimension matches, including duplicate
// keys. Exact SUM depends on this joined bag, not the physical join order.
func repeatedRollupStarFactProbe(join *joinPlan, views []*tableMeta, edges []arrowMultiJoinEdge, aggs []*Func) int {
	if len(edges) != 2 || len(aggs) != 1 || len(join.merged) != 0 {
		return -1
	}
	measure, ok := exactJoinSum(aggs[0])
	if !ok {
		return -1
	}
	for i, item := range join.items {
		if item.nullable {
			return -1
		}
		for _, previous := range join.items[:i] {
			if sameSemiTable(item.base, previous.base) {
				return -1
			}
		}
	}
	for i, fact := range edges[0].items {
		for j, other := range edges[1].items {
			if fact != other || edges[0].items[1-i] == edges[1].items[1-j] {
				continue
			}
			col, present := views[fact].column(measure)
			if present && col.Encoding == "" {
				return fact
			}
		}
	}
	return -1
}
