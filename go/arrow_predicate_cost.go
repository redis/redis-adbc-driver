// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import "strconv"

const arrowRangeCostStatsOption = "REDIS_ARROW_RANGE_COST_STATS"
const arrowOrCostStatsOption = "REDIS_ARROW_OR_COST_STATS"
const arrowSetPairCostStatsOption = "REDIS_ARROW_SET_PAIR_COST_STATS"

type projectionCostFactors struct {
	fraction          float64
	filters           map[int]bool
	ranges, ors, sets int
}

// The new estimates use only complete immutable distributions. They select
// plans, never rows. Unsupported/overlapping predicates retain the old cost.
func projectionPredicateCostFactors(view *tableMeta, filters []Expr, rows int64, rowsInPages float64, pairCosting bool) projectionCostFactors {
	result := projectionCostFactors{fraction: 1}
	if rows <= 0 || view.SnapshotArrow == nil || len(filters) == 0 || len(view.SnapshotArrow.Stats) == 0 {
		return result
	}
	possibleRange, possibleOR := false, false
	for _, filter := range filters {
		r, o := projectionCostShape(filter)
		possibleRange = possibleRange || r
		possibleOR = possibleOR || o
	}
	if !possibleRange && !possibleOR {
		return result
	}
	rangeEnabled := possibleRange && arrowReadOptimizationEnabled(arrowRangeCostStatsOption)
	orEnabled := possibleOR && pairCosting && len(view.SnapshotArrow.PairStats) != 0 && arrowReadOptimizationEnabled(arrowOrCostStatsOption)
	setPairEnabled := possibleOR && pairCosting && len(view.SnapshotArrow.PairStats) != 0 && arrowReadOptimizationEnabled(arrowSetCostStatsOption) && arrowReadOptimizationEnabled(arrowSetPairCostStatsOption)
	if !(rangeEnabled && possibleRange || (orEnabled || setPairEnabled) && possibleOR) {
		return result
	}
	result.filters = map[int]bool{}
	refs := make([]map[string]bool, len(filters))
	for i, filter := range filters {
		refs[i] = map[string]bool{}
		names := map[string]bool{}
		columnRefs(filter, names)
		for name := range names {
			if col, ok := arrowFixedColumn(view, &ColumnRef{Name: name}); ok {
				refs[i][col.field()] = true
			}
		}
	}
	claimed := map[string]bool{}
	accept := func(fields []string, indices map[int]bool, count int64) bool {
		for _, field := range fields {
			if claimed[field] || field == view.SnapshotArrow.Filter && rowsInPages < float64(rows) {
				return false
			}
			for i := range filters {
				if refs[i][field] && !indices[i] {
					return false
				}
			}
		}
		if count < 0 || count > rows {
			return false
		}
		result.fraction *= float64(count) / float64(rows)
		for _, field := range fields {
			claimed[field] = true
		}
		for index := range indices {
			result.filters[index] = true
		}
		return true
	}
	// Joint sets are considered before individual predicates. A claimed field
	// cannot subsequently be priced by a marginal, OR, range or scalar pair.
	if setPairEnabled {
		for _, pair := range view.SnapshotArrow.PairStats {
			left, li, leftSet, lok := projectionFieldAlternatives(view, filters, refs, pair.Fields[0])
			right, ri, rightSet, rok := projectionFieldAlternatives(view, filters, refs, pair.Fields[1])
			if !lok || !rok || !leftSet && !rightSet {
				continue
			}
			joint, ok := completeProjectionPair(view.SnapshotArrow, pair, rows)
			if !ok {
				continue
			}
			var selected int64
			for keys, count := range joint {
				if left[keys[0]] && right[keys[1]] {
					selected += count
				}
			}
			for index := range ri {
				li[index] = true
			}
			if accept(pair.Fields[:], li, selected) {
				result.sets++
			}
		}
	}
	if orEnabled {
		for i, filter := range filters {
			root, ok := filter.(*Binary)
			if !ok || root.nested || root.Op != "OR" {
				continue
			}
			lc, lk, leftSet, lok := projectionLiteralAlternatives(view, root.L)
			rc, rk, rightSet, rok := projectionLiteralAlternatives(view, root.R)
			if !lok || !rok || leftSet || rightSet || lc.field() == rc.field() || len(lk) > 1 || len(rk) > 1 {
				continue
			}
			left, lok := completeProjectionDistribution(view.SnapshotArrow.Stats[lc.field()], rows)
			right, rok := completeProjectionDistribution(view.SnapshotArrow.Stats[rc.field()], rows)
			if !lok || !rok {
				continue
			}
			for _, pair := range view.SnapshotArrow.PairStats {
				reverse := pair.Fields == [2]string{rc.field(), lc.field()}
				if !reverse && pair.Fields != [2]string{lc.field(), rc.field()} {
					continue
				}
				joint, ok := completeProjectionPair(view.SnapshotArrow, pair, rows)
				if !ok {
					continue
				}
				var leftMatches, rightMatches, overlap int64
				for key := range lk {
					leftMatches += left[key]
				}
				for key := range rk {
					rightMatches += right[key]
				}
				for keys, count := range joint {
					a, b := keys[0], keys[1]
					if reverse {
						a, b = b, a
					}
					if lk[a] && rk[b] {
						overlap += count
					}
				}
				// Subtract before adding, so even a valid MaxInt64-row
				// population cannot overflow its intermediate union count.
				if overlap > leftMatches || overlap > rightMatches || rightMatches > rows-(leftMatches-overlap) {
					continue
				}
				selected := leftMatches - overlap + rightMatches
				if accept([]string{lc.field(), rc.field()}, map[int]bool{i: true}, selected) {
					result.ors++
				}
				break
			}
		}
	}
	if rangeEnabled {
		seen := map[string]bool{}
		for i := range filters {
			for field := range refs[i] {
				if seen[field] {
					continue
				}
				seen[field] = true
				var bounds projectionCostRange
				indices := map[int]bool{}
				valid := true
				for j, expr := range filters {
					if !refs[j][field] {
						continue
					}
					if len(refs[j]) != 1 || !bounds.add(view, expr, field) {
						valid = false
						break
					}
					indices[j] = true
				}
				if !valid || !bounds.hasRange {
					continue
				}
				distribution, ok := completeProjectionDistribution(view.SnapshotArrow.Stats[field], rows)
				if !ok {
					continue
				}
				var selected int64
				for key, count := range distribution {
					value, err := strconv.ParseInt(key, 10, 64)
					if err != nil || strconv.FormatInt(value, 10) != key {
						valid = false
						break
					}
					if bounds.matches(value) {
						selected += count
					}
				}
				if valid && accept([]string{field}, indices, selected) {
					result.ranges++
				}
			}
		}
	}
	return result
}

// Scalar equality costs already have a cheap path. Do not build maps or
// inspect distribution entries when no new predicate shape can apply.
func projectionCostShape(expr Expr) (ranges, ors bool) {
	binary, ok := expr.(*Binary)
	if !ok || binary.nested {
		return false, false
	}
	switch binary.Op {
	case "<", "<=", ">", ">=":
		return true, false
	case "OR":
		return false, true
	case "AND":
		a, b := projectionCostShape(binary.L)
		c, d := projectionCostShape(binary.R)
		return a || c, b || d
	}
	return false, false
}

func completeProjectionDistribution(stats arrowProjectionColumnStats, rows int64) (map[string]int64, bool) {
	if rows <= 0 || stats.Nulls < 0 || int64(stats.Nulls) > rows || stats.Distinct != len(stats.Common) || stats.Distinct > maxProjectionCommonValues {
		return nil, false
	}
	remaining := rows - int64(stats.Nulls)
	result := make(map[string]int64, len(stats.Common))
	for _, frequency := range stats.Common {
		if frequency.Rows <= 0 || int64(frequency.Rows) > remaining || result[frequency.Value] != 0 {
			return nil, false
		}
		remaining -= int64(frequency.Rows)
		result[frequency.Value] = int64(frequency.Rows)
	}
	return result, remaining == 0
}

func completeProjectionPair(p *arrowSegmentProjection, pair arrowProjectionPairStats, rows int64) (map[[2]string]int64, bool) {
	if pair.Fields[0] == pair.Fields[1] || pair.Frequencies == nil || pair.Distinct != len(pair.Frequencies) || pair.Distinct > maxProjectionPairValues {
		return nil, false
	}
	a, aOK := completeProjectionDistribution(p.Stats[pair.Fields[0]], rows)
	b, bOK := completeProjectionDistribution(p.Stats[pair.Fields[1]], rows)
	if !aOK || !bOK {
		return nil, false
	}
	left, right := p.Stats[pair.Fields[0]], p.Stats[pair.Fields[1]]
	remaining := rows
	result := map[[2]string]int64{}
	for _, frequency := range pair.Frequencies {
		indices := frequency.Common
		if indices[0] < 0 || indices[0] >= len(left.Common) || indices[1] < 0 || indices[1] >= len(right.Common) || frequency.Rows <= 0 || int64(frequency.Rows) > remaining {
			return nil, false
		}
		key := [2]string{left.Common[indices[0]].Value, right.Common[indices[1]].Value}
		count := int64(frequency.Rows)
		if result[key] != 0 || count > a[key[0]] || count > b[key[1]] {
			return nil, false
		}
		result[key] = count
		a[key[0]] -= count
		b[key[1]] -= count
		remaining -= count
	}
	joint := rows - remaining
	if joint < max(int64(0), rows-int64(left.Nulls)-int64(right.Nulls)) || joint > min(rows-int64(left.Nulls), rows-int64(right.Nulls)) {
		return nil, false
	}
	return result, true
}

func projectionLiteralAlternatives(view *tableMeta, expr Expr) (columnMeta, map[string]bool, bool, bool) {
	var column columnMeta
	keys := map[string]bool{}
	queue := []Expr{expr}
	set, leaves := false, 0
	for len(queue) != 0 {
		term := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		binary, ok := term.(*Binary)
		if !ok || binary.nested {
			return columnMeta{}, nil, false, false
		}
		if binary.Op == "OR" {
			set = true
			if len(queue)+leaves+2 > arrowMultiJoinTextSetLimit {
				return columnMeta{}, nil, false, false
			}
			queue = append(queue, binary.L, binary.R)
			continue
		}
		if binary.Op != "=" {
			return columnMeta{}, nil, false, false
		}
		col, ok := arrowFixedColumn(view, binary.L)
		other := binary.R
		if !ok {
			col, ok = arrowFixedColumn(view, binary.R)
			other = binary.L
		}
		literal, literalOK := other.(*Literal)
		if !ok || !literalOK || col.Type.Alias != "" || col.Type.Collation != "" || col.Type.Fixed || leaves > 0 && col != column || !col.Type.Kind.isInteger() && col.Type.Kind != KindDate && col.Type.Kind != KindString {
			return columnMeta{}, nil, false, false
		}
		column = col
		leaves++
		if literal.V.Null {
			continue
		}
		key, ok := projectionEqualityKey(col, other)
		if !ok {
			return columnMeta{}, nil, false, false
		}
		keys[key] = true
	}
	return column, keys, set, leaves > 0
}

func projectionFieldAlternatives(view *tableMeta, filters []Expr, refs []map[string]bool, field string) (map[string]bool, map[int]bool, bool, bool) {
	var selected map[string]bool
	indices := map[int]bool{}
	hasSet := false
	for i, expr := range filters {
		if !refs[i][field] {
			continue
		}
		column, keys, set, ok := projectionLiteralAlternatives(view, expr)
		if !ok || column.field() != field {
			return nil, nil, false, false
		}
		if selected == nil {
			selected = keys
		} else {
			for key := range selected {
				if !keys[key] {
					delete(selected, key)
				}
			}
		}
		hasSet = hasSet || set
		indices[i] = true
	}
	return selected, indices, hasSet, len(indices) != 0
}

type projectionCostRange struct {
	lower, upper                   int64
	lowerSet, upperSet             bool
	lowerInclusive, upperInclusive bool
	hasRange, empty                bool
	leaves                         int
}

func (r *projectionCostRange) add(view *tableMeta, expr Expr, field string) bool {
	binary, ok := expr.(*Binary)
	if !ok || binary.nested {
		return false
	}
	if binary.Op == "AND" {
		return r.add(view, binary.L, field) && r.add(view, binary.R, field)
	}
	ref, op, rhs, ok := comparison(expr)
	if !ok || ref == nil {
		return false
	}
	column, columnOK := arrowFixedColumn(view, ref)
	literal, literalOK := rhs.(*Literal)
	if !ok || !columnOK || column.field() != field || !literalOK || column.Type.Alias != "" || !column.Type.Kind.isInteger() && column.Type.Kind != KindDate {
		return false
	}
	r.leaves++
	if r.leaves > 16 {
		return false
	}
	switch op {
	case "<", "<=", ">", ">=":
		r.hasRange = true
	case "=":
	default:
		return false
	}
	if literal.V.Null {
		r.empty = true
		return true
	}
	if !(column.Type.Kind.isInteger() && literal.V.T.Kind.isInteger()) && !(column.Type.Kind == KindDate && literal.V.T.Kind == KindDate) {
		return false
	}
	v := literal.V.I
	if op == ">" || op == ">=" || op == "=" {
		inclusive := op != ">"
		if !r.lowerSet || v > r.lower || v == r.lower && !inclusive {
			r.lower, r.lowerSet, r.lowerInclusive = v, true, inclusive
		}
	}
	if op == "<" || op == "<=" || op == "=" {
		inclusive := op != "<"
		if !r.upperSet || v < r.upper || v == r.upper && !inclusive {
			r.upper, r.upperSet, r.upperInclusive = v, true, inclusive
		}
	}
	return true
}

func (r projectionCostRange) matches(v int64) bool {
	return !r.empty && (!r.lowerSet || v > r.lower || v == r.lower && r.lowerInclusive) && (!r.upperSet || v < r.upper || v == r.upper && r.upperInclusive)
}
