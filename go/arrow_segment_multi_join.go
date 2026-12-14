// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"math"
	"slices"
)

const arrowMultiJoinPlanCommand = "ARROW.SEGMENT.TABLEJOIN.MULTIPLAN"
const arrowMultiJoinTextSetLimit = 16
const arrowPairCostStatsOption = "REDIS_ARROW_PAIR_COST_STATS"
const arrowSetCostStatsOption = "REDIS_ARROW_SET_COST_STATS"

type arrowMultiJoinDimension struct {
	Keys  [][2]int `json:"keys"`
	Left  bool     `json:"left"`
	Anti  bool     `json:"anti,omitempty"`
	Pages int      `json:"pages"`
}

type arrowMultiJoinTextFilter struct {
	Field  int      `json:"field"`
	Op     string   `json:"op"`
	Value  *string  `json:"value,omitempty"`
	Values []string `json:"values,omitempty"`
}

type arrowMultiJoinEdge struct {
	items   [2]int
	columns [2]columnMeta
}

type arrowMultiJoinChoice struct {
	order                             []int
	steps                             [][][2]columnMeta
	cost                              float64
	estimatedRows                     []float64
	equalityPairs                     int
	rangeFilters, orFilters, setPairs int
	rollupFactProbe                   bool
}

func bindArrowMultiJoin(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, supportsTextSets bool) (
	arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool,
) {
	return bindArrowMultiJoinOptions(plan, wp, aggs, env, supportsTextSets, false, false)
}

func bindArrowMultiJoinOptions(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, supportsTextSets, supportsProjection, supportsComparisons bool) (
	arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool,
) {
	return bindArrowMultiJoinOptionsAny(plan, wp, aggs, env, supportsTextSets, supportsProjection, false, supportsComparisons)
}

func bindArrowMultiJoinOptionsAny(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, supportsTextSets, supportsProjection, supportsTextAny, supportsComparisons bool) (
	arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool,
) {
	return bindArrowMultiJoinCapabilities(plan, wp, aggs, env, supportsTextSets, supportsProjection, supportsTextAny, supportsComparisons, false)
}

func bindArrowMultiJoinCapabilities(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv, supportsTextSets, supportsProjection, supportsTextAny, supportsComparisons, supportsAnti bool) (
	arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool,
) {
	return bindArrowMultiJoinLocalIntegerOR(plan, wp, aggs, env, supportsTextSets, supportsProjection,
		supportsTextAny, supportsComparisons, supportsAnti, false)
}

func bindArrowMultiJoinLocalIntegerOR(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv,
	supportsTextSets, supportsProjection, supportsTextAny, supportsComparisons, supportsAnti, supportsLocalIntegerOR bool,
) (
	arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool,
) {
	return bindArrowMultiJoinMixedWhere(plan, wp, aggs, env, supportsTextSets, supportsProjection, supportsTextAny,
		supportsComparisons, supportsAnti, supportsLocalIntegerOR, false)
}

func bindArrowMultiJoinMixedWhere(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv,
	supportsTextSets, supportsProjection, supportsTextAny, supportsComparisons, supportsAnti, supportsLocalIntegerOR, supportsMixedWhere bool,
) (
	arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool,
) {
	return bindArrowMultiJoinAllCapabilities(plan, wp, aggs, env, supportsTextSets, supportsProjection,
		supportsTextAny, supportsComparisons, supportsAnti, supportsLocalIntegerOR, supportsMixedWhere, false, false, false)
}

func bindArrowMultiJoinRanges(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv,
	supportsTextSets, supportsProjection, supportsTextAny, supportsComparisons, supportsAnti, intRanges bool,
) (arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool) {
	return bindArrowMultiJoinAllCapabilities(plan, wp, aggs, env, supportsTextSets, supportsProjection,
		supportsTextAny, supportsComparisons, supportsAnti, false, false, intRanges, false, false)
}

func bindArrowMultiJoinDateCapabilities(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv,
	supportsTextSets, supportsProjection, supportsTextAny, supportsComparisons, supportsAnti, supportsDates bool,
) (arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool) {
	return bindArrowMultiJoinDateRanges(plan, wp, aggs, env, supportsTextSets, supportsProjection, supportsTextAny,
		supportsComparisons, supportsAnti, supportsDates, false)
}

func bindArrowMultiJoinDateRanges(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv,
	supportsTextSets, supportsProjection, supportsTextAny, supportsComparisons, supportsAnti, supportsDates, intRanges bool,
) (arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool) {
	return bindArrowMultiJoinAllCapabilities(plan, wp, aggs, env, supportsTextSets, supportsProjection, supportsTextAny,
		supportsComparisons, supportsAnti, false, false, intRanges, supportsDates, false)
}

func bindArrowMultiJoinAllCapabilities(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv,
	supportsTextSets, supportsProjection, supportsTextAny, supportsComparisons, supportsAnti, supportsLocalIntegerOR, supportsMixedWhere, intRanges, supportsDates, supportsMixedWherePrefix bool,
) (
	arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool,
) {
	return bindArrowMultiJoinWithOrder(plan, wp, aggs, env, supportsTextSets, supportsProjection, supportsTextAny,
		supportsComparisons, supportsAnti, supportsLocalIntegerOR, supportsMixedWhere, intRanges, supportsDates, supportsMixedWherePrefix, nil)
}

func bindArrowMultiJoinWithOrder(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv,
	supportsTextSets, supportsProjection, supportsTextAny, supportsComparisons, supportsAnti, supportsLocalIntegerOR, supportsMixedWhere, intRanges, supportsDates, supportsMixedWherePrefix bool,
	orderConstraint []int,
) (arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool) {
	var bound arrowFixedBinding
	var program arrowTableJoinProgram
	var choice arrowMultiJoinChoice
	jp := plan.meta.join
	size := len(jp.items)
	views := make([]*tableMeta, size)
	outer := false
	for i, item := range jp.items {
		switch item.kind {
		case "LEFT":
			outer = true
		case "", "INNER", "CROSS":
		default:
			return bound, program, choice, false
		}
		views[i] = item.view()
	}
	side := func(name string) (int, columnMeta, bool) {
		for i, view := range views {
			if col, ok := view.column(name); ok {
				return i, col, true
			}
		}
		return 0, columnMeta{}, false
	}
	var edges []arrowMultiJoinEdge
	var numeric []Expr
	var textColumns, dateColumns []columnMeta
	var textFilters []arrowMultiJoinTextFilter
	var comparisonColumns [][2]columnMeta
	var integerAnyColumns [][]columnMeta
	var integerAny [][]arrowLocalIntegerPredicate
	integerAnyLeaves := 0
	var anyColumns [][]columnMeta
	var anyFilters [][]arrowMultiJoinTextFilter
	anti := make([]bool, size)
	filters := make([][]Expr, size)
	type term struct {
		predicate Expr
		onItem    int
	}
	var terms []term
	var mixedGroups [][][]arrowMixedWhereLeaf
	mixedLeaves := 0
	factProbe := false
	if !outer && size == 3 && env.ctx != nil {
		capture, _ := env.ctx.Value(projectedRollupStatesKey{}).(*projectedRollupStates)
		factProbe = capture != nil && capture.plan == plan && capture.factProbe
	}
	if where := arrowWherePredicate(wp); where != nil {
		for _, predicate := range conjuncts(where, nil) {
			if supportsMixedWherePrefix && !outer {
				if group, ok := bindArrowMixedWherePrefixGroup(plan.meta, predicate, env); ok {
					mixedLeaves += len(group)
					if len(mixedGroups) == arrowMixedWhereGroups || mixedLeaves > arrowMixedWhereLeaves {
						return bound, program, choice, false
					}
					program.mixedWherePrefix = true
					mixedGroups = append(mixedGroups, group)
					continue
				}
			}
			if supportsMixedWhere && !outer {
				if group, common, ok := bindArrowMixedWhereGroup(plan.meta, predicate, env); ok {
					for _, arm := range group {
						mixedLeaves += len(arm)
					}
					if len(mixedGroups) == arrowMixedWhereGroups || mixedLeaves > arrowMixedWhereLeaves {
						return bound, program, choice, false
					}
					mixedGroups = append(mixedGroups, group)
					for _, atom := range common {
						terms = append(terms, term{atom, -1})
					}
					continue
				}
			}
			terms = append(terms, term{predicate, -1})
		}
	}
	for i, item := range jp.items {
		if item.on != nil {
			for _, predicate := range conjuncts(item.on, nil) {
				terms = append(terms, term{predicate, i})
			}
		}
	}
	for _, condition := range terms {
		expr := condition.predicate
		leftOn := condition.onItem >= 0 && jp.items[condition.onItem].kind == "LEFT"
		if supportsAnti && condition.onItem < 0 {
			if nullTest, ok := expr.(*IsNull); ok && !nullTest.Not && !nullTest.field {
				col, found := arrowFixedColumn(plan.meta, nullTest.X)
				if relation, _, ok := side(col.Name); found && ok && jp.items[relation].kind == "LEFT" &&
					arrowMultiJoinAntiKey(plan.meta, jp.items[relation].on, col) {
					anti[relation] = true
					continue
				}
			}
		}
		ref, local := jp.itemsOf(expr)
		if len(ref) == 1 && local {
			filters[ref[0]] = append(filters[ref[0]], expr)
		}
		if b, ok := expr.(*Binary); ok && !b.nested {
			l, lok := arrowFixedColumn(plan.meta, b.L)
			r, rok := arrowFixedColumn(plan.meta, b.R)
			if b.Op == "=" && (!outer || condition.onItem >= 0) && lok && rok &&
				l.Type == r.Type && l.Type.Kind.isInteger() {
				x, _, xok := side(l.Name)
				y, _, yok := side(r.Name)
				if xok && yok && x != y && (!leftOn || max(x, y) == condition.onItem) {
					edge := arrowMultiJoinEdge{[2]int{x, y}, [2]columnMeta{l, r}}
					if !slices.Contains(edges, edge) {
						edges = append(edges, edge)
					}
					continue
				}
			}
		}
		if leftOn {
			return bound, program, choice, false
		}
		// The only cross-relation terms in the scoped rollup must be
		// the verified equality edges above. Side-local predicates
		// still require the ordinary native binder below.
		factProbe = factProbe && local && len(ref) == 1 && condition.onItem < 0
		if supportsComparisons && len(ref) == 1 && local && jp.items[ref[0]].kind != "LEFT" {
			if l, r, op, ok := bindArrowJoinComparison(plan.meta, expr); ok {
				if len(comparisonColumns) == 16 {
					return bound, program, choice, false
				}
				comparisonColumns = append(comparisonColumns, [2]columnMeta{l, r})
				program.Comparisons = append(program.Comparisons, arrowJoinComparison{Op: op})
				continue
			}
		}
		col, predicate, text := bindArrowMultiJoinText(plan.meta, expr, supportsTextSets)
		if !text && supportsProjection {
			col, predicate, text = bindArrowMultiJoinLike(plan.meta, expr)
		}
		if text {
			relation, _, related := side(col.Name)
			if !related || jp.items[relation].kind == "LEFT" {
				return bound, program, choice, false
			}
			textColumns = append(textColumns, col)
			textFilters = append(textFilters, predicate)
			continue
		}
		if supportsTextAny {
			if columns, predicates, ok := bindArrowMultiJoinTextAny(plan.meta, expr); ok {
				relation, _, related := side(columns[0].Name)
				if !related || jp.items[relation].kind == "LEFT" {
					return bound, program, choice, false
				}
				for _, column := range columns[1:] {
					other, _, found := side(column.Name)
					if !found || other != relation {
						return bound, program, choice, false
					}
				}
				anyColumns = append(anyColumns, columns)
				anyFilters = append(anyFilters, predicates)
				continue
			}
		}
		if supportsDates && !outer && len(ref) == 1 && local {
			if col, values, ok := bindArrowTableJoinDateSet(plan.meta, expr); ok {
				if len(dateColumns) == arrowNativeDateMembershipSets {
					return bound, program, choice, false
				}
				dateColumns = append(dateColumns, col)
				program.DateSets = append(program.DateSets, arrowTableJoinDateSet{Values: values})
				continue
			}
		}
		if lo, hi, ok := arrowContiguousIntegerBounds(plan.meta, expr, env); ok {
			numeric = append(numeric, lo, hi)
			continue
		}
		if condition.onItem < 0 && local && len(ref) == 1 && jp.items[ref[0]].kind != "LEFT" {
			if common, lo, hi, ok := arrowMultiJoinFactoredIntegerBounds(plan.meta, expr, env); ok {
				relation := ref[0]
				filters[relation] = append(filters[relation][:len(filters[relation])-1], common, lo, hi)
				numeric = append(numeric, common, lo, hi)
				continue
			}
		}
		if supportsLocalIntegerOR && !outer && condition.onItem < 0 && local && len(ref) == 1 {
			if columns, predicates, ok := bindArrowLocalIntegerOR(plan.meta, expr, env); ok {
				if len(integerAny) == arrowLocalIntegerORGroups ||
					integerAnyLeaves+len(predicates) > arrowLocalIntegerORLeaves {
					return bound, program, choice, false
				}
				integerAnyLeaves += len(predicates)
				integerAnyColumns = append(integerAnyColumns, columns)
				integerAny = append(integerAny, predicates)
				continue
			}
		}
		numeric = append(numeric, expr)
	}
	nullable := false
	for i, item := range jp.items {
		if item.kind == "LEFT" {
			nullable = nullable || !anti[i]
		} else if nullable {
			return bound, program, choice, false
		}
	}
	totalTextLeaves := len(textColumns)
	for _, group := range anyColumns {
		totalTextLeaves += len(group)
	}
	if len(edges) < size-1 || totalTextLeaves > 16 {
		return bound, program, choice, false
	}
	if orderConstraint != nil && (outer || len(orderConstraint) != size) {
		return bound, program, choice, false
	}
	if outer {
		orderConstraint = arrowMultiJoinOuterOrder(jp, edges, anti)
	}
	if env.ctx != nil {
		if filtered, _ := env.ctx.Value(filteredTailCountKey{}).(*filteredTailCount); filtered != nil && filtered.native == plan {
			orderConstraint = filtered.order[:]
		}
	}
	onlyProbe := -1
	if factProbe && len(mixedGroups) == 0 {
		onlyProbe = repeatedRollupStarFactProbe(jp, views, edges, aggs)
	}
	choice = chooseArrowMultiJoin(views, filters, edges, env, orderConstraint, onlyProbe)
	if onlyProbe >= 0 {
		if len(choice.order) == 0 {
			choice = chooseArrowMultiJoin(views, filters, edges, env, orderConstraint, -1)
		} else {
			choice.rollupFactProbe = true
		}
	}
	if len(choice.order) == 0 {
		return bound, program, choice, false
	}
	bound, ok := bindArrowFixedPlanRanges(plan, wherePlan{residual: andAll(numeric)}, aggs, env,
		true, false, true, supportsProjection, false, false, intRanges)
	if !ok {
		return bound, program, choice, false
	}
	for _, col := range bound.groups {
		if col.Type.Fixed || col.Type.Collation != "" {
			return bound, program, choice, false
		}
	}
	for i, col := range textColumns {
		textFilters[i].Field = bound.slot(col)
	}
	program.TextFilters = textFilters
	for i, col := range dateColumns {
		program.DateSets[i].Field = bound.slot(col)
	}
	for i, cols := range comparisonColumns {
		program.Comparisons[i].Left = bound.slot(cols[0])
		program.Comparisons[i].Right = bound.slot(cols[1])
	}
	for group, columns := range anyColumns {
		for leaf, column := range columns {
			anyFilters[group][leaf].Field = bound.slot(column)
		}
	}
	program.TextAny = anyFilters
	for group, columns := range integerAnyColumns {
		for leaf, column := range columns {
			integerAny[group][leaf].Field = bound.slot(column)
		}
	}
	program.IntegerAny = integerAny
	for _, group := range mixedGroups {
		arms := make([][]arrowMixedWhereAtom, 0, len(group))
		for _, arm := range group {
			atoms := make([]arrowMixedWhereAtom, 0, len(arm))
			for _, leaf := range arm {
				leaf.atom.Field = bound.slot(leaf.column)
				atoms = append(atoms, leaf.atom)
			}
			arms = append(arms, atoms)
		}
		program.WhereArms = append(program.WhereArms, arms)
	}
	order := make([]int, size)
	for i, relation := range choice.order {
		order[relation] = i
		if i == 0 {
			continue
		}
		dim := arrowMultiJoinDimension{Pages: len(jp.items[relation].base.SnapshotArrow.Pages),
			Left: jp.items[relation].kind == "LEFT", Anti: anti[relation]}
		for _, key := range choice.steps[i-1] {
			dim.Keys = append(dim.Keys, [2]int{bound.slot(key[0]), bound.slot(key[1])})
		}
		program.Dimensions = append(program.Dimensions, dim)
	}
	if len(bound.fields) > 32 {
		return bound, program, choice, false
	}
	for i, name := range bound.fields {
		relation, col, found := side(name)
		if !found || col.MissingThrough != 0 || col.Type.Alias != "" || col.Encoding != "" {
			return bound, program, choice, false
		}
		p := views[relation].SnapshotArrow
		field := col.field()
		if scale := bound.spec.Scales[i]; scale != nil {
			got, present := p.columnScale(field)
			if !present || got != *scale {
				return bound, program, choice, false
			}
		} else if !p.Strings[field] {
			return bound, program, choice, false
		}
		program.Fields = append(program.Fields, arrowTableJoinField{Name: field, Relation: order[relation]})
	}
	// The merged groups can span many small module replies. Bound retained
	// groups and accumulator slots independently of page and wire budgets.
	maxGroups := 32 * 1024
	if slices.Contains(anti, true) && !slices.ContainsFunc(bound.groups, func(column columnMeta) bool {
		return !column.Type.Kind.isInteger() && column.Type.Kind != KindDate
	}) {
		// Exact anti joins commonly retain one group per surviving fact
		// key. Give fixed-width groups more room without increasing the
		// accumulator budget or admitting unbounded text keys.
		maxGroups *= 2
	}
	bound.groupLimit = min(maxGroups, 512*1024/max(1, len(aggs)))
	program.Aggregate = bound.spec
	return bound, program, choice, true
}

// A match on a strict equality has a non-NULL right key. Testing that
// same key for NULL after the LEFT JOIN therefore selects unmatched rows.
// The main binder still checks every ON term and fixes the outer join order.
func arrowMultiJoinAntiKey(meta *tableMeta, on Expr, key columnMeta) bool {
	if !key.Type.Kind.isInteger() {
		return false
	}
	for _, term := range conjuncts(on, nil) {
		equality, ok := term.(*Binary)
		if !ok || equality.nested || equality.Op != "=" {
			continue
		}
		left, lok := arrowFixedColumn(meta, equality.L)
		right, rok := arrowFixedColumn(meta, equality.R)
		if lok && rok && left.Type == right.Type && (left.Name == key.Name || right.Name == key.Name) {
			return true
		}
	}
	return false
}

func arrowMultiJoinOuterOrder(join *joinPlan, edges []arrowMultiJoinEdge, anti []bool) []int {
	sqlOrder := make([]int, len(join.items))
	for i := range sqlOrder {
		sqlOrder[i] = i
	}
	if !anti[1] || !arrowReadOptimizationEnabled("REDIS_ARROW_SEGMENT_JOIN_ANTI_ORDER") {
		return sqlOrder
	}
	for i, item := range join.items {
		if item.kind == "LEFT" && !anti[i] {
			return sqlOrder
		}
	}
	for _, edge := range edges {
		if edge.items[0] != 0 && edge.items[1] != 0 {
			return sqlOrder
		}
	}
	// All membership lookups depend exclusively on the same fact row.
	// An anti match removes that fact regardless of any independent
	// inner match or its multiplicity. Keep the fact as probe, preserve
	// order within each kind, and give inner lookups the first chance
	// to supply exact page bounds.
	slices.SortStableFunc(sqlOrder[1:], func(a, b int) int {
		switch {
		case anti[a] && !anti[b]:
			return 1
		case !anti[a] && anti[b]:
			return -1
		default:
			return 0
		}
	})
	return sqlOrder
}

func bindArrowMultiJoinLike(meta *tableMeta, expr Expr) (columnMeta, arrowMultiJoinTextFilter, bool) {
	col, op, pattern, ok := bindArrowSegmentLike(meta, expr)
	return col, arrowMultiJoinTextFilter{Op: op, Value: &pattern}, ok
}

func bindArrowMultiJoinText(meta *tableMeta, expr Expr, supportsTextSets bool) (columnMeta, arrowMultiJoinTextFilter, bool) {
	if root, ok := expr.(*Binary); supportsTextSets && ok && root.Op == "OR" && !root.nested {
		// SQL IN with literal values is parsed as the same disjunction.
		var terms [2*arrowMultiJoinTextSetLimit - 1]Expr
		terms[0] = expr
		termCount := 1
		var col columnMeta
		var values []string
		for i := 0; i < termCount; i++ {
			if term, ok := terms[i].(*Binary); ok && term.Op == "OR" && !term.nested {
				if termCount+2 > len(terms) {
					return columnMeta{}, arrowMultiJoinTextFilter{}, false
				}
				terms[termCount], terms[termCount+1] = term.L, term.R
				termCount += 2
				continue
			}
			field, op, value, ok := arrowMultiJoinTextComparison(meta, terms[i])
			if !ok || op != "eq" || len(values) > 0 && field != col {
				return columnMeta{}, arrowMultiJoinTextFilter{}, false
			}
			col = field
			values = append(values, value)
		}
		return col, arrowMultiJoinTextFilter{Op: "in", Values: values}, true
	}
	col, op, value, ok := arrowMultiJoinTextComparison(meta, expr)
	if !ok {
		return columnMeta{}, arrowMultiJoinTextFilter{}, false
	}
	return col, arrowMultiJoinTextFilter{Op: op, Value: &value}, true
}

func arrowMultiJoinTextComparison(meta *tableMeta, expr Expr) (columnMeta, string, string, bool) {
	b, ok := expr.(*Binary)
	if !ok || b.nested {
		return columnMeta{}, "", "", false
	}
	ref, op, other, ok := comparison(expr)
	if !ok {
		return columnMeta{}, "", "", false
	}
	col, ok := arrowFixedColumn(meta, ref)
	if !ok || col.Type.Kind != KindString || col.Type.Fixed || col.Type.Collation != "" {
		return columnMeta{}, "", "", false
	}
	op, comparable := arrowComputeOperator(op)
	literal, ok := other.(*Literal)
	if !comparable || !ok || literal.V.Null || literal.V.T.Kind != KindString || len(literal.V.S) > 128 {
		return columnMeta{}, "", "", false
	}
	return col, op, literal.V.S, true
}

// An OR of strict equalities on the same integer column covers exactly
// an inclusive range when its constant values have no gaps. The same
// shape is used for SQL IN lists. NULL inputs remain unknown.
func arrowContiguousIntegerBounds(meta *tableMeta, expr Expr, env *evalEnv) (Expr, Expr, bool) {
	root, ok := expr.(*Binary)
	if !ok || root.nested || root.Op != "OR" {
		return nil, nil, false
	}
	var terms [2*arrowMultiJoinTextSetLimit - 1]Expr
	var values [arrowMultiJoinTextSetLimit]int64
	var ref *ColumnRef
	var column columnMeta
	terms[0] = root
	termCount, valueCount := 1, 0
	for i := 0; i < termCount; i++ {
		term := terms[i]
		equality, ok := term.(*Binary)
		if !ok || equality.nested {
			return nil, nil, false
		}
		if equality.Op == "OR" {
			if termCount+2 > len(terms) {
				return nil, nil, false
			}
			terms[termCount], terms[termCount+1] = equality.L, equality.R
			termCount += 2
			continue
		}
		found, op, other, ok := comparison(term)
		if !ok || op != "=" || !isConstantTree(other) || valueCount == len(values) {
			return nil, nil, false
		}
		current, ok := arrowFixedColumn(meta, found)
		if !ok || !current.Type.Kind.isInteger() || (ref != nil && column != current) {
			return nil, nil, false
		}
		v, err := env.eval(other)
		if err != nil || v.Null || !v.T.Kind.isInteger() {
			return nil, nil, false
		}
		ref, column = found, current
		values[valueCount] = v.I
		valueCount++
	}
	sorted := values[:valueCount]
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	for i := 1; i < len(sorted); i++ {
		if sorted[i-1] != sorted[i]-1 {
			return nil, nil, false
		}
	}
	low := &Literal{V: intValue(typeInt64, sorted[0])}
	high := &Literal{V: intValue(typeInt64, sorted[len(sorted)-1])}
	return &Binary{Op: ">=", L: ref, R: low}, &Binary{Op: "<=", L: ref, R: high}, true
}

func chooseArrowMultiJoin(views []*tableMeta, filters [][]Expr, edges []arrowMultiJoinEdge, env *evalEnv,
	fixedOrder []int, onlyProbe int,
) arrowMultiJoinChoice {
	n := len(views)
	costing := arrowReadOptimizationEnabled("REDIS_ARROW_PLAN_COST")
	pairCosting := costing && arrowReadOptimizationEnabled(arrowPairCostStatsOption)
	best := arrowMultiJoinChoice{cost: math.Inf(1)}
	// Every explored join order sees the same relation filters and page
	// bounds, so compute each selectivity once.
	selectivities := make([]float64, n)
	equalityPairs, rangeFilters, orFilters, setPairs := 0, 0, 0, 0
	for i := range selectivities {
		selectivities[i] = -1
	}
	selectivityFor := func(i int, physical int64, rowsInPages float64) float64 {
		if selectivities[i] < 0 {
			fraction, pairs, extra := multiJoinSelectivityDetailed(views[i], filters[i], physical, rowsInPages, pairCosting)
			selectivities[i] = fraction
			equalityPairs += pairs
			rangeFilters += extra.ranges
			orFilters += extra.ors
			setPairs += extra.sets
		}
		return selectivities[i]
	}
	var walk func([]int, [][][2]columnMeta, []float64, uint, float64, float64, int64, int)
	walk = func(order []int, steps [][][2]columnMeta, estimatedRows []float64, seen uint, rows, work float64, buildRows int64, buildPages int) {
		if len(order) == n {
			if work < best.cost {
				best = arrowMultiJoinChoice{
					order: slices.Clone(order), steps: slices.Clone(steps), cost: work, estimatedRows: slices.Clone(estimatedRows),
				}
			}
			return
		}
		for next, view := range views {
			if seen&(1<<next) != 0 || fixedOrder != nil && next != fixedOrder[len(order)] {
				continue
			}
			physical := *view.SnapshotRows
			pages := len(view.SnapshotArrow.Pages)
			if buildRows+physical > arrowTableJoinBuildRows || buildPages+pages > arrowTableJoinBuildPages {
				continue
			}
			var keys [][2]columnMeta
			for _, edge := range edges {
				for side, item := range edge.items {
					if item == next && seen&(1<<edge.items[1-side]) != 0 {
						key := [2]columnMeta{edge.columns[1-side], edge.columns[side]}
						if !slices.Contains(keys, key) {
							keys = append(keys, key)
						}
					}
				}
			}
			if len(keys) == 0 || len(keys) > 2 {
				continue
			}
			cost := estimateArrowRelation(view, physical, filters[next], keys[0][1].Name, env)
			if pairCosting && cost.projected && len(keys) == 2 {
				fields := [2]string{keys[0][1].field(), keys[1][1].field()}
				if distinct := projectionPairDistinct(view.SnapshotArrow, fields); distinct > 0 {
					cost.distinct = float64(distinct)
				}
			}
			fanout := max(1, cost.rows/max(1, cost.distinct))
			// Unknown filter distributions may guide ordering, never eligibility.
			selectivity := 1.0
			buildWork := cost.rows * 16
			if costing {
				selectivity = selectivityFor(next, physical, cost.rows)
				// A build decodes the projected input and retains match
				// links and hash buckets. Pricing only its input rows makes
				// a selective probe appear to justify materializing an
				// otherwise unfiltered fact table.
				kept := float64(physical) * selectivity
				buildWork = cost.rows*8 + kept*64
			}
			out := rows * fanout * selectivity
			walk(append(order, next), append(steps, keys), append(estimatedRows, out), seen|1<<next, out,
				work+cost.bytes+buildWork+rows*8+out*8, buildRows+physical, buildPages+pages)
		}
	}
	for probe, view := range views {
		if fixedOrder != nil && probe != fixedOrder[0] {
			continue
		}
		if onlyProbe >= 0 && probe != onlyProbe {
			continue
		}
		physical := *view.SnapshotRows
		cost := estimateArrowRelation(view, physical, filters[probe], "", env)
		// With the cost switch disabled, prefer the largest valid probe.
		work := cost.bytes + cost.rows*8
		if !costing {
			work = -float64(physical) * 1e9
		}
		estimated := cost.rows
		if costing {
			estimated = float64(physical) * selectivityFor(probe, physical, cost.rows)
		}
		walk([]int{probe}, nil, []float64{estimated}, 1<<probe, estimated, work, 0, 0)
	}
	best.equalityPairs = equalityPairs
	best.rangeFilters, best.orFilters, best.setPairs = rangeFilters, orFilters, setPairs
	return best
}

func multiJoinSelectivity(view *tableMeta, filters []Expr, rows int64, rowsInPages float64, pairCosting bool) (float64, int) {
	fraction, pairs, _ := multiJoinSelectivityDetailed(view, filters, rows, rowsInPages, pairCosting)
	return fraction, pairs
}

func multiJoinSelectivityDetailed(view *tableMeta, filters []Expr, rows int64, rowsInPages float64, pairCosting bool) (float64, int, projectionCostFactors) {
	total := max(1, float64(rows))
	selectivity := min(1, rowsInPages/total)
	extra := projectionPredicateCostFactors(view, filters, rows, rowsInPages, pairCosting)
	selectivity *= extra.fraction
	type equalityEstimate struct {
		key      string
		known    bool
		fraction float64
	}
	var estimates []equalityEstimate
	fields := make(map[string]int)
	for index, filter := range filters {
		if extra.filters[index] {
			continue
		}
		if arrowReadOptimizationEnabled(arrowSetCostStatsOption) {
			if col, fraction, known := projectionSetSelectivity(view, filter, rows); known {
				field := col.field()
				if _, seen := fields[field]; !seen && !(field == view.SnapshotArrow.Filter && rowsInPages < total) {
					// A set is not a scalar equality: retain its selectivity but
					// do not combine it with scalar pair-frequency estimates.
					fields[field] = len(estimates)
					estimates = append(estimates, equalityEstimate{fraction: fraction})
				}
				continue
			}
		}
		equality, ok := filter.(*Binary)
		if !ok || equality.Op != "=" {
			continue
		}
		col, ok := arrowFixedColumn(view, equality.L)
		other := equality.R
		if !ok {
			col, ok = arrowFixedColumn(view, equality.R)
			other = equality.L
		}
		if !ok || !isConstant(other) {
			continue
		}
		field := col.field()
		if _, seen := fields[field]; seen || field == view.SnapshotArrow.Filter && rowsInPages < total {
			continue
		}
		fields[field] = len(estimates)
		fraction := 0.25
		if stats, present := view.SnapshotArrow.Stats[col.field()]; present && stats.Distinct > 0 {
			if estimate, known := projectionEqualityRows(col, other, stats, rows); known {
				fraction = min(1, estimate/total)
			} else {
				mean := float64(rows-int64(stats.Nulls)) / float64(stats.Distinct)
				fraction = min(1, max(mean, float64(stats.MaxFrequency)/4)/total)
			}
		}
		key, known := projectionEqualityKey(col, other)
		estimates = append(estimates, equalityEstimate{key: key, known: known, fraction: fraction})
	}
	usedPairs := 0
	if pairCosting {
		// A joint rate replaces two overlapping marginal rates. Skip pairs
		// when the page bounds are already accounting for the leading field.
		for _, pair := range view.SnapshotArrow.PairStats {
			a, aOK := fields[pair.Fields[0]]
			b, bOK := fields[pair.Fields[1]]
			if !aOK || !bOK || a == b || !estimates[a].known || !estimates[b].known {
				continue
			}
			keys := [2]string{estimates[a].key, estimates[b].key}
			if joint, known := projectionPairEqualityRows(view.SnapshotArrow, pair, keys, rows); known {
				estimates[a].fraction = joint / total
				estimates[b].fraction = 1
				delete(fields, pair.Fields[0])
				delete(fields, pair.Fields[1])
				usedPairs++
			}
		}
	}
	for _, estimate := range estimates {
		selectivity *= estimate.fraction
	}
	return selectivity, usedPairs, extra
}

// Text OR remains bounded and local to one relation. NULL literals and other
// predicates retain fallback; NULL source values are handled by the module's
// WHERE truth rule (a leaf is accepted only when it is true).
func bindArrowMultiJoinTextAny(meta *tableMeta, expr Expr) ([]columnMeta, []arrowMultiJoinTextFilter, bool) {
	root, ok := expr.(*Binary)
	if !ok || root.Op != "OR" || root.nested {
		return nil, nil, false
	}
	pending := []Expr{expr}
	var columns []columnMeta
	var predicates []arrowMultiJoinTextFilter
	for len(pending) > 0 {
		term := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if binary, ok := term.(*Binary); ok && binary.Op == "OR" && !binary.nested {
			if len(pending)+len(columns)+2 > arrowMultiJoinTextSetLimit {
				return nil, nil, false
			}
			pending = append(pending, binary.R, binary.L)
			continue
		}
		column, op, value, ok := arrowMultiJoinTextComparison(meta, term)
		if !ok || op != "eq" {
			return nil, nil, false
		}
		columns = append(columns, column)
		valueCopy := value
		predicates = append(predicates, arrowMultiJoinTextFilter{Op: op, Value: &valueCopy})
	}
	return columns, predicates, len(columns) >= 2
}
