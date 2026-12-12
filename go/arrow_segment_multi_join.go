// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"math"
	"slices"
)

const arrowMultiJoinPlanCommand = "ARROW.SEGMENT.TABLEJOIN.MULTIPLAN"

type arrowMultiJoinDimension struct {
	Keys  [][2]int `json:"keys"`
	Left  bool     `json:"left"`
	Pages int      `json:"pages"`
}

type arrowMultiJoinTextFilter struct {
	Field int    `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value"`
}

type arrowMultiJoinEdge struct {
	items   [2]int
	columns [2]columnMeta
}

type arrowMultiJoinChoice struct {
	order         []int
	steps         [][][2]columnMeta
	cost          float64
	estimatedRows []float64
}

func bindArrowMultiJoin(plan *selectPlan, wp wherePlan, aggs []*Func, env *evalEnv) (
	arrowFixedBinding, arrowTableJoinProgram, arrowMultiJoinChoice, bool,
) {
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
			if outer {
				return bound, program, choice, false
			}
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
	var textColumns []columnMeta
	var textValues, textOperators []string
	filters := make([][]Expr, size)
	type term struct {
		predicate Expr
		onItem    int
	}
	var terms []term
	if where := arrowWherePredicate(wp); where != nil {
		for _, predicate := range conjuncts(where, nil) {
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
			if leftOn {
				return bound, program, choice, false
			}
			op, comparable := arrowComputeOperator(b.Op)
			col, ok := l, lok
			value := b.R
			if !ok {
				col, ok, value = r, rok, b.L
				switch op {
				case "lt":
					op = "gt"
				case "le":
					op = "ge"
				case "gt":
					op = "lt"
				case "ge":
					op = "le"
				}
			}
			if literal, literalOK := value.(*Literal); ok && literalOK && col.Type.Kind == KindString && comparable &&
				!col.Type.Fixed && col.Type.Collation == "" && !literal.V.Null &&
				literal.V.T.Kind == KindString && len(literal.V.S) <= 128 {
				relation, _, related := side(col.Name)
				if !related || jp.items[relation].kind == "LEFT" {
					return bound, program, choice, false
				}
				textColumns = append(textColumns, col)
				textValues = append(textValues, literal.V.S)
				textOperators = append(textOperators, op)
				continue
			}
		}
		if leftOn {
			return bound, program, choice, false
		}
		numeric = append(numeric, expr)
	}
	if len(edges) < size-1 || len(textColumns) > 16 {
		return bound, program, choice, false
	}
	choice = chooseArrowMultiJoin(views, filters, edges, env, outer)
	if len(choice.order) == 0 {
		return bound, program, choice, false
	}
	bound, ok := bindArrowFixedPlanMode(plan, wherePlan{residual: andAll(numeric)}, aggs, env, true, false, true)
	if !ok {
		return bound, program, choice, false
	}
	for _, col := range bound.groups {
		if col.Type.Fixed || col.Type.Collation != "" {
			return bound, program, choice, false
		}
	}
	for i, col := range textColumns {
		program.TextFilters = append(program.TextFilters, arrowMultiJoinTextFilter{bound.slot(col), textOperators[i], textValues[i]})
	}
	order := make([]int, size)
	for i, relation := range choice.order {
		order[relation] = i
		if i == 0 {
			continue
		}
		dim := arrowMultiJoinDimension{Pages: len(jp.items[relation].base.SnapshotArrow.Pages),
			Left: jp.items[relation].kind == "LEFT"}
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
	bound.groupLimit = min(32*1024, 512*1024/max(1, len(aggs)))
	program.Aggregate = bound.spec
	return bound, program, choice, true
}

func chooseArrowMultiJoin(views []*tableMeta, filters [][]Expr, edges []arrowMultiJoinEdge, env *evalEnv, fixedOrder bool) arrowMultiJoinChoice {
	n := len(views)
	costing := arrowReadOptimizationEnabled("REDIS_ARROW_PLAN_COST")
	best := arrowMultiJoinChoice{cost: math.Inf(1)}
	var walk func([]int, [][][2]columnMeta, []float64, uint, float64, float64, int64, int)
	walk = func(order []int, steps [][][2]columnMeta, estimatedRows []float64, seen uint, rows, work float64, buildRows int64, buildPages int) {
		if len(order) == n {
			if work < best.cost {
				best = arrowMultiJoinChoice{slices.Clone(order), slices.Clone(steps), work, slices.Clone(estimatedRows)}
			}
			return
		}
		for next, view := range views {
			if seen&(1<<next) != 0 || fixedOrder && next != len(order) {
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
			fanout := max(1, cost.rows/max(1, cost.distinct))
			// Unknown filter distributions may guide ordering, never eligibility.
			selectivity := 1.0
			if costing {
				selectivity = multiJoinSelectivity(view, filters[next], physical, cost.rows)
			}
			out := rows * fanout * selectivity
			walk(append(order, next), append(steps, keys), append(estimatedRows, out), seen|1<<next, out,
				work+cost.bytes+cost.rows*16+rows*8+out*8, buildRows+physical, buildPages+pages)
		}
	}
	for probe, view := range views {
		if fixedOrder && probe > 0 {
			break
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
			estimated = float64(physical) * multiJoinSelectivity(view, filters[probe], physical, cost.rows)
		}
		walk([]int{probe}, nil, []float64{estimated}, 1<<probe, estimated, work, 0, 0)
	}
	return best
}

func multiJoinSelectivity(view *tableMeta, filters []Expr, rows int64, rowsInPages float64) float64 {
	total := max(1, float64(rows))
	selectivity := min(1, rowsInPages/total)
	seen := make(map[string]bool)
	for _, filter := range filters {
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
		if !ok || seen[col.field()] || !isConstant(other) {
			continue
		}
		seen[col.field()] = true
		if col.field() == view.SnapshotArrow.Filter && rowsInPages < total {
			continue
		}
		fraction := 0.25
		if stats, present := view.SnapshotArrow.Stats[col.field()]; present && stats.Distinct > 0 {
			if estimate, known := projectionEqualityRows(col, other, stats, rows); known {
				fraction = min(1, estimate/total)
			} else {
				mean := float64(rows-int64(stats.Nulls)) / float64(stats.Distinct)
				fraction = min(1, max(mean, float64(stats.MaxFrequency)/4)/total)
			}
		}
		selectivity *= fraction
	}
	return selectivity
}
