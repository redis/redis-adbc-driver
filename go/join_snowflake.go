// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	goredis "github.com/redis/go-redis/v9"
)

// Snowflake joins (TPC-H Q3/Q5/Q7/Q8/Q9) are inner equi-joins whose
// dimensions also join each other: customer through orders, nation through
// supplier. The eager join materializes every intermediate row, and its
// greedy order can join two dimensions on a low-cardinality key first
// (customer ⋈ supplier on nation), so a 10% TPC-H subset already needs GBs.
//
// planSnowflakeShape keeps the streamed fact of planStarShape and replaces
// each single-table dimension by a branch: the subtree of a spanning tree,
// rooted at the fact, over same-type column equalities. A branch is
// pre-joined on its own (the existing eager join over just its tables and
// conditions) and probed by its edge columns, like a star dimension.
// Remaining equalities and other pure multi-table conditions are a residual
// checked on every complete output row. Only shapes planStarShape rejects are
// planned here, so existing star plans keep their behavior.

// snowflakeBranchRows bounds all rows retained by one snowflake shape's
// branches. A larger total falls back to the eager join before any fact row
// is read, as an over-cap filtered star dimension does. Retained rows keep
// only output and residual columns; TPC-H SF1 Q9 retains about 2.3 million
// (all orders and partsupp, plus green parts and suppliers).
var snowflakeBranchRows = 4000000

// snowflakeMinFactRows is the smallest streamed fact a snowflake plans for.
// Smaller joins keep the eager plan and its row order. Tests lower it.
var snowflakeMinFactRows int64 = 65536

// snowflakeKeyType adds DATE to the exact star key types: equal dates are
// identical values, so keys and group representatives are unambiguous.
func snowflakeKeyType(t ColType) bool {
	return starKeyType(t) || t.Kind == KindDate
}

// Pure snowflake predicates compare columns and literals of one value class
// (numbers, strings, dates or booleans), so evaluating them before, after or
// without the eager join order can't raise a different error.
func snowflakePurePredicate(x Expr, types map[string]ColType) bool {
	return snowflakeGuardedPredicate(x, types, nil)
}

// snowflakeGuardedPredicate is snowflakePurePredicate, also admitting a
// compared date column plus or minus an integer literal when guard is set,
// as in TPC-DS Q72's d3.d_date > d1.d_date + 5. That can fail only for a date
// within its offset of the date32 range, so guard reports each operand: the
// streamed join first checks the operand's rows (streamJoinPages).
func snowflakeGuardedPredicate(x Expr, types map[string]ColType, guard func(col string, delta int64)) bool {
	switch v := x.(type) {
	case nil:
		return true
	case *Literal:
		return v.V.Null || v.V.T.Kind == KindBool
	case *Unary:
		return v.Op == "NOT" && snowflakeGuardedPredicate(v.X, types, guard)
	case *IsNull:
		// A column's [NOT] NULL test can't fail (TPC-DS Q78's anti-join on
		// the NULL-extended returns key).
		c, ok := v.X.(*ColumnRef)
		if !ok || v.field || c.Outer != 0 || c.whole != nil {
			return false
		}
		_, known := types[c.Name]
		return known
	case *Binary:
		switch v.Op {
		case "AND", "OR":
			return snowflakeGuardedPredicate(v.L, types, guard) && snowflakeGuardedPredicate(v.R, types, guard)
		case "=", "!=", "<>", "<", "<=", ">", ">=":
			l, lok := snowflakePredicateClass(v.L, types, guard)
			r, rok := snowflakePredicateClass(v.R, types, guard)
			return lok && rok && (l == r || l == 0 || r == 0)
		}
	}
	return false
}

func snowflakePredicateClass(x Expr, types map[string]ColType, guard func(col string, delta int64)) (int, bool) {
	class := func(t ColType) (int, bool) {
		switch {
		case t.Kind == KindBool:
			return 4, true
		case t.Kind == KindDate:
			return 3, true
		case t.Kind == KindString && t.Collation == "":
			return 2, true
		case t.Kind.isInteger() || t.Kind == KindDecimal:
			return 1, true
		}
		return 0, false
	}
	switch v := x.(type) {
	case *ColumnRef:
		t, ok := types[v.Name]
		if !ok || v.Outer != 0 || v.whole != nil {
			return 0, false
		}
		return class(t)
	case *Literal:
		if v.V.Null {
			return 0, true
		}
		if v.Unknown {
			// An untyped string literal stays text against a string column; any
			// other comparison would parse it, which can fail.
			if v.V.T.Kind == KindString {
				return 2, true
			}
			return 0, false
		}
		return class(v.V.T)
	case *Binary:
		col, delta, ok := snowflakeDateOperand(v, types)
		if guard == nil || !ok {
			return 0, false
		}
		guard(col.Name, delta)
		return 3, true
	}
	return 0, false
}

// snowflakeDateOperand recognizes DATE ± integer literal and integer + DATE.
func snowflakeDateOperand(expr *Binary, types map[string]ColType) (*ColumnRef, int64, bool) {
	if expr.Op != "+" && expr.Op != "-" {
		return nil, 0, false
	}
	c, lit := expr.L, expr.R
	if _, ok := c.(*Literal); ok && expr.Op == "+" {
		c, lit = lit, c
	}
	col, cok := arrowComputeColumn(c)
	n, nok := lit.(*Literal)
	if !cok || !nok || types[col.Name].Kind != KindDate || n.V.Null || n.Unknown || !n.V.T.Kind.isInteger() {
		return nil, 0, false
	}
	delta := n.V.I
	if expr.Op == "-" {
		if delta == math.MinInt64 {
			return nil, 0, false
		}
		delta = -delta
	}
	return col, delta, true
}

type snowflakeEdge struct {
	a, b       int // items
	aCol, bCol string
	expr       Expr
}

// snowflakeEdgeOf returns the items and columns of `a.x = b.y` between two
// items, for columns of one exact key type.
func snowflakeEdgeOf(jp *joinPlan, x Expr) (snowflakeEdge, bool) {
	b, ok := x.(*Binary)
	if !ok || b.Op != "=" {
		return snowflakeEdge{}, false
	}
	l, lok := b.L.(*ColumnRef)
	r, rok := b.R.(*ColumnRef)
	if !lok || !rok || l.Outer != 0 || r.Outer != 0 || l.whole != nil || r.whole != nil {
		return snowflakeEdge{}, false
	}
	li, ri := -1, -1
	var lt, rt ColType
	for i, it := range jp.items {
		if c, ok := it.view().column(l.Name); ok {
			li, lt = i, c.Type
		}
		if c, ok := it.view().column(r.Name); ok {
			ri, rt = i, c.Type
		}
	}
	if li < 0 || ri < 0 || li == ri || lt != rt || !snowflakeKeyType(lt) {
		return snowflakeEdge{}, false
	}
	return snowflakeEdge{a: li, b: ri, aCol: l.Name, bCol: r.Name, expr: x}, true
}

// snowflakeCrossRows is the most rows of an in-memory relation that no
// equality joins and that a streamed snowflake joins to every fact row
// (planSnowflakeShape).
const snowflakeCrossRows = 64

// snowflakeCrossKey is a residual equality between column aCol of inner
// dimension a's rows and bCol of dimension b's (planSnowflakeShape).
type snowflakeCrossKey struct {
	a, b         int // indexes in starShape.dims
	aItem, bItem int // the items holding aCol and bCol
	aCol, bCol   string
}

// snowflakeSideways reads dimension dst after src, through src's values:
// only dst rows whose dstCol value src's rows have (a cross key).
type snowflakeSideways struct {
	src, dst       int // indexes in starShape.dims
	dstItem        int
	srcCol, dstCol string
	dateOp         string
	dateShift      int64
}

// snowflakeSidewaysPlan picks the cross keys whose one dimension has no
// filter or condition of its own and the other has (starDimensionConstrained):
// the unconstrained one reads sideways, after the other, as TPC-DS Q72's d2
// (or the inventory branch holding it) then reads only d1's weeks. Either
// choice is exact; this one reads the fewer rows. A dimension read sideways
// is not also a source. order prepares every sideways target last.
func snowflakeSidewaysPlan(shape *starShape, dateWays []snowflakeSideways) (ways []snowflakeSideways, order []int) {
	target := map[int]bool{}
	for _, k := range shape.crossKeys {
		a, b := shape.dims[k.a], shape.dims[k.b]
		switch {
		case !a.constrained && b.constrained:
			ways = append(ways, snowflakeSideways{src: k.b, dst: k.a, dstItem: k.aItem, srcCol: k.bCol, dstCol: k.aCol})
			target[k.a] = true
		case !b.constrained && a.constrained:
			ways = append(ways, snowflakeSideways{src: k.a, dst: k.b, dstItem: k.bItem, srcCol: k.aCol, dstCol: k.bCol})
			target[k.b] = true
		}
	}
	for _, w := range dateWays {
		ways = append(ways, w)
		target[w.dst] = true
	}
	ways = slices.DeleteFunc(ways, func(w snowflakeSideways) bool { return target[w.src] })
	for d := range shape.dims {
		if !target[d] {
			order = append(order, d)
		}
	}
	for d := range shape.dims {
		if target[d] {
			order = append(order, d)
		}
	}
	return ways, order
}

// snowflakeSidewaysFilter is dstCol's membership in the values of a
// prepared dimension's srcCol (keyDemandExpr), ignoring NULLs: a dst row
// with another value, or a NULL, joins no src row and so no complete row.
// ok is false for a spilled source, a value without an exact key, or more
// than limit values.
func snowflakeSidewaysFilter(ctx context.Context, src *starDimension, srcCol, dstCol string, limit int) (Expr, bool, error) {
	if src.rows == nil {
		return nil, false, nil
	}
	values := map[string]Value{}
	col := src.rows.column(srcCol)
	ok := true
	var err error
	src.rows.each(func(r int) bool {
		if err = cancelled(ctx); err != nil {
			return false
		}
		var v Value
		present := false
		if col != nil {
			v, present = col.value(r)
		}
		if !present {
			ok = false
			return false
		}
		if v.Null {
			return true
		}
		key, exact := joinKey(v)
		if !exact {
			ok = false
			return false
		}
		values[key] = v
		if len(values) > limit {
			ok = false
			return false
		}
		return true
	})
	if err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, nil
	}
	return keyDemandExpr(dstCol, values), true, nil
}

// reduceSnowflakeCrossKeys drops each prepared dimension row whose crossKeys
// value no row of the other dimension has, or that is NULL: every complete
// row holds one row of each inner dimension and must pass the equality, so
// such a row joins nothing. The fact's key demand then reads only the kept
// rows, as TPC-DS Q72's inventory dates follow d1's year through d2's week.
// The residual still checks every complete row. A spilled dimension, or a
// value without an exact key, is left as it is. It returns the rows dropped.
func reduceSnowflakeCrossKeys(ctx context.Context, shape *starShape) (int, error) {
	dropped := 0
	for _, k := range shape.crossKeys {
		for _, pair := range [][2]int{{k.a, k.b}, {k.b, k.a}} {
			from, to := &shape.dims[pair[0]], &shape.dims[pair[1]]
			fromCol, toCol := k.aCol, k.bCol
			if pair[0] == k.b {
				fromCol, toCol = k.bCol, k.aCol
			}
			if from.rows == nil || to.rows == nil {
				continue
			}
			keys, ok := map[string]bool{}, true
			var err error
			fromValues := from.rows.column(fromCol)
			from.rows.each(func(r int) bool {
				if err = cancelled(ctx); err != nil {
					return false
				}
				var v Value
				present := false
				if fromValues != nil {
					v, present = fromValues.value(r)
				}
				if !present {
					ok = false
					return false
				}
				if v.Null {
					return true
				}
				key, exact := joinKey(v)
				if !exact {
					ok = false
					return false
				}
				keys[key] = true
				return true
			})
			if err != nil {
				return dropped, err
			}
			if !ok {
				continue
			}
			toValues := to.rows.column(toCol)
			n := to.rows.drop(func(r int) bool {
				if err == nil {
					err = cancelled(ctx)
				}
				var v Value
				present := false
				if toValues != nil {
					v, present = toValues.value(r)
				}
				key, exact := joinKey(v)
				return !(!present || !v.Null && (!exact || keys[key]))
			})
			if err != nil {
				return dropped, err
			}
			if n > 0 {
				dropped += n
				to.unfiltered = false
			}
		}
	}
	return dropped, nil
}

// snowflakeDateGuard is a residual's date arithmetic operand: item's date
// column col plus delta days (snowflakeGuardedPredicate). It can fail only
// for a date within delta of the date32 range, which streamJoinPages
// rules out before a streamed join reads its fact.
type snowflakeDateGuard struct {
	item  int
	col   string
	delta int64
}

func (e *executor) planSnowflakeShape(ctx context.Context, jp *joinPlan, need map[string]bool, residual Expr) (*starShape, bool) {
	if len(jp.items) < 2 || len(jp.merged) > 0 {
		return nil, false
	}
	s := &starShape{need: map[string]bool{}, filters: map[int][]Expr{}, filtered: true, dimensionRows: snowflakeBranchRows, snowflake: true, outNeed: map[string]bool{}}
	maps.Copy(s.need, need)
	maps.Copy(s.outNeed, need)
	types := map[string]ColType{}
	sourceRows := make([]int64, len(jp.items))
	s.fact = -1
	// outer holds the NULL-supplying items of LEFT JOINs (TPC-DS Q40/Q75/
	// Q78/Q80's returns tables). One is admitted only as a leaf that its own
	// ON joins to one other item by equalities. Joined to the fact, its
	// dimension NULL-extends a fact row it does not match (starDimension.
	// outer). Joined to another table of a branch (TPC-DS Q72's promotion and
	// catalog_returns, off catalog_sales), the branch's own join keeps it a
	// LEFT JOIN (snowflakeBranchPlan): its ON reads only that table, so the
	// inner joins around it reassociate. Its ON conjuncts on it alone build
	// it; any other condition on it is a residual, checked on complete rows
	// after the extension. No RIGHT or FULL join is admitted.
	outer := map[int]bool{}
	for i, it := range jp.items {
		left := it.kind == "LEFT" && it.nullable && it.on != nil
		if it.kind != "" && it.kind != "INNER" && it.kind != "CROSS" && !left || it.nullable && !left || it.lateral != nil || it.isolated ||
			it.tag != "" && need[it.tag] || len(it.scopeRels) > 0 || it.natural || len(it.using) > 0 || it.base.view != nil {
			return nil, false
		}
		if left {
			outer[i] = true
		}
		if !it.base.isMem {
			for _, seg := range it.base.snapshotSegments() {
				if snapshotOwns(ctx, seg.Prefix) {
					return nil, false
				}
			}
		}
		n, ok := starRows(it.base)
		if !ok || n == 0 {
			return nil, false
		}
		sourceRows[i] = n
		maps.Copy(types, it.view().types())
	}

	// Classify every condition: an item's own filter, an equality edge, or a
	// residual over several items. Pushed conjuncts already run in the eager
	// scans, so they stay filters whatever they compute.
	pushed := map[Expr]bool{}
	var conds []Expr
	for _, it := range jp.items {
		for _, x := range it.pushed {
			pushed[x] = true
		}
		if it.on != nil {
			conds = append(conds, conjuncts(it.on, nil)...)
		}
		conds = append(conds, it.extra...)
		conds = append(conds, it.pushed...)
	}
	if residual != nil {
		conds = append(conds, conjuncts(residual, nil)...)
	}
	onOf := map[Expr]int{} // an outer item's ON conjuncts
	for i := range outer {
		for _, x := range conjuncts(jp.items[i].on, nil) {
			onOf[x] = i
		}
	}
	var edges, outerEdges []snowflakeEdge
	var outerOwner []int // the outer item whose ON holds outerEdges[k]
	// guard records a residual's date arithmetic operand (snowflakeDateGuard).
	guard := func(col string, delta int64) {
		for i, it := range jp.items {
			if _, ok := it.view().column(col); ok && strings.HasPrefix(col, it.prefix) {
				s.dateGuards = append(s.dateGuards, snowflakeDateGuard{item: i, col: col, delta: delta})
				return
			}
		}
		s.dateGuards = append(s.dateGuards, snowflakeDateGuard{item: -1})
	}
	var cross []Expr
	seen := map[Expr]bool{}
	for _, x := range conds {
		if seen[x] {
			continue
		}
		seen[x] = true
		idx, movable := jp.itemsOf(x)
		if !movable || len(idx) == 0 {
			return nil, false
		}
		if r, on := onOf[x]; on {
			// The outer item's own filter, or an equality to one other item
			// (checked once the fact is chosen). A condition on the
			// preserved side alone, or any other one, decides which rows are
			// NULL-extended rather than which are kept: never streamed.
			if len(idx) == 1 && idx[0] == r {
				if !pushed[x] && !snowflakePurePredicate(x, types) {
					return nil, false
				}
				s.filters[r] = append(s.filters[r], x)
				columnRefs(x, s.need)
				continue
			}
			edge, ok := snowflakeEdgeOf(jp, x)
			if len(idx) != 2 || !ok || edge.a != r && edge.b != r {
				return nil, false
			}
			edges = append(edges, edge)
			outerEdges, outerOwner = append(outerEdges, edge), append(outerOwner, r)
			continue
		}
		onOuter := false
		for _, i := range idx {
			onOuter = onOuter || outer[i]
		}
		if onOuter {
			// WHERE (or a later inner join's ON) applies to the joined rows,
			// after NULL-extension: a residual, never a filter or an edge.
			if !snowflakeGuardedPredicate(x, types, guard) {
				return nil, false
			}
			cross = append(cross, x)
			continue
		}
		if len(idx) == 1 {
			if !pushed[x] && !snowflakePurePredicate(x, types) {
				return nil, false
			}
			s.filters[idx[0]] = append(s.filters[idx[0]], x)
			columnRefs(x, s.need)
			continue
		}
		if len(idx) == 2 {
			if edge, ok := snowflakeEdgeOf(jp, x); ok {
				edges = append(edges, edge)
				continue
			}
		}
		if !snowflakeGuardedPredicate(x, types, guard) {
			return nil, false
		}
		cross = append(cross, x)
	}

	// The streamed fact is the hub among the large tables: of those with at
	// least half the largest table's rows, the one joined to the most other
	// tables (then the largest). Every other neighbour then becomes an
	// independent branch, as lineitem's part, supplier, partsupp and orders do
	// in TPC-H Q9, instead of one branch eagerly joining a second large table.
	// A referenced table with a quarter of its fact's rows (orders against
	// lineitem) never displaces the fact, however many tables it joins.
	largest := int64(0)
	for _, n := range sourceRows {
		largest = max(largest, n)
	}
	neighbours := make([]map[int]bool, len(jp.items))
	for i := range neighbours {
		neighbours[i] = map[int]bool{}
	}
	for _, edge := range edges {
		neighbours[edge.a][edge.b], neighbours[edge.b][edge.a] = true, true
	}
	for i, n := range sourceRows {
		if n*2 < largest {
			continue
		}
		if s.fact < 0 || len(neighbours[i]) > len(neighbours[s.fact]) ||
			len(neighbours[i]) == len(neighbours[s.fact]) && n > sourceRows[s.fact] {
			s.fact = i
		}
	}
	if sourceRows[s.fact] < snowflakeMinFactRows {
		return nil, false
	}
	// A guarded operand is read once more before the join, through its own
	// pushed filters: never the streamed fact, which that would read twice.
	for _, g := range s.dateGuards {
		if g.item < 0 || g.item == s.fact {
			return nil, false
		}
	}
	// The fact is the preserved side. An outer item's ON joins it to one
	// partner: the fact, which probes it as a leaf branch by fact columns
	// alone, or an inner table that no other item joins it to, so that it is
	// a leaf of that table's branch.
	if outer[s.fact] {
		return nil, false
	}
	partner := map[int]int{}
	for k, edge := range outerEdges {
		r, p := outerOwner[k], edge.a
		if p == r {
			p = edge.b
		}
		if q, ok := partner[r]; ok && q != p {
			return nil, false
		}
		partner[r] = p
	}
	for r, p := range partner {
		if p != s.fact && (outer[p] || len(neighbours[r]) != 1) {
			return nil, false
		}
	}

	// Spanning tree by layers from the fact. A table reachable from several
	// tables of the previous layer joins the one with the most rows: for
	// foreign keys that is the referencing side, so customer hangs off orders
	// (one row each) rather than off supplier by nation (a cross product).
	parent := make([]int, len(jp.items))
	for i := range parent {
		parent[i] = -2
	}
	parent[s.fact] = -1
	layer := []int{s.fact}
	for len(layer) > 0 {
		inLayer := map[int]bool{}
		for _, u := range layer {
			inLayer[u] = true
		}
		best := map[int]int{}
		for _, edge := range edges {
			for _, pair := range [][2]int{{edge.a, edge.b}, {edge.b, edge.a}} {
				u, v := pair[0], pair[1]
				if !inLayer[u] || parent[v] != -2 {
					continue
				}
				if p, ok := best[v]; !ok || sourceRows[u] > sourceRows[p] || sourceRows[u] == sourceRows[p] && u < p {
					best[v] = u
				}
			}
		}
		// A large table (at least half the largest's rows) that another
		// table of this layer also joins hangs off that table, one layer
		// later, instead: its branch then reads it by that table's keys
		// (starFactDimensionDemand), where a dimension of this layer reads
		// it whole. TPC-DS Q85 joins its second customer_demographics to the
		// first by OR-common status equalities, and to web_returns by key.
		for v := range best {
			if sourceRows[v]*2 < largest {
				continue
			}
			for w := range best {
				if w != v && neighbours[v][w] && sourceRows[w]*2 < largest {
					delete(best, v)
					break
				}
			}
		}
		var next []int
		for v, u := range best {
			parent[v] = u
			next = append(next, v)
		}
		sort.Ints(next)
		layer = next
	}
	// An item no equality joins is a cross product, never streamed, unless it
	// is a small in-memory relation that no condition relates to another
	// item, in a shape without outer joins: a dimension that every fact row
	// matches, as TPC-DS Q23's best_ss_customer joins store_sales and
	// customer with the one row of max_store_sales, read only by its HAVING.
	related := map[int]bool{}
	for _, x := range cross {
		idx, _ := jp.itemsOf(x)
		for _, i := range idx {
			related[i] = true
		}
	}
	crossDims := map[int]bool{}
	for i, p := range parent {
		if p != -2 {
			continue
		}
		it := jp.items[i]
		if !it.base.isMem || it.base.memLen() > snowflakeCrossRows || len(neighbours[i]) > 0 || related[i] || len(outer) > 0 {
			return nil, false // a cross product, never streamed
		}
		parent[i], crossDims[i] = s.fact, true
	}
	isTree := func(edge snowflakeEdge) bool { return parent[edge.b] == edge.a || parent[edge.a] == edge.b }
	for _, edge := range edges {
		if !isTree(edge) {
			cross = append(cross, edge.expr)
		}
	}
	for _, expr := range cross {
		e.projectedSnowflakeRanges(ctx, jp, s, expr, outer)
	}
	sidewaysSourceFilters := e.projectedSnowflakeDimensionBounds(ctx, jp, s, parent, edges, outer)
	if sidewaysSourceFilters == nil {
		sidewaysSourceFilters = s.filters
	}
	// branchOf is the fact's child whose subtree holds an item.
	branchOf := func(i int) int {
		for parent[i] != s.fact && parent[i] >= 0 {
			i = parent[i]
		}
		return i
	}

	for root := range jp.items {
		if parent[root] != s.fact {
			continue
		}
		var members []int
		for i := range jp.items {
			if i != s.fact && branchOf(i) == root {
				members = append(members, i)
			}
		}
		dim := starDimension{item: root, outer: outer[root]}
		for _, edge := range edges {
			switch {
			case edge.a == s.fact && edge.b == root:
				dim.factCols, dim.dimCols = append(dim.factCols, edge.aCol), append(dim.dimCols, edge.bCol)
			case edge.b == s.fact && edge.a == root:
				dim.factCols, dim.dimCols = append(dim.factCols, edge.bCol), append(dim.dimCols, edge.aCol)
			default:
				continue
			}
			s.need[edge.aCol], s.need[edge.bCol] = true, true
		}
		for _, c := range dim.dimCols {
			s.outNeed[c] = true // bucket keys also derive fact demand
		}
		if len(dim.dimCols) == 0 && !crossDims[root] {
			return nil, false
		}
		if len(members) > 1 {
			dim.branch, dim.branchItems = snowflakeBranchPlan(jp, members, root, s.filters, edges, cross, isTree, outer)
		}
		// cross holds every condition but the tree edges (and filters).
		dim.unfiltered = starDimensionUnfiltered(jp, s.filters, members, cross)
		// A bound inferred from an equality narrows physical reads without
		// making that child a source of new independent sideways constraints.
		dim.constrained = starDimensionConstrained(jp, sidewaysSourceFilters, members, cross)
		s.dims = append(s.dims, dim)
	}
	// A residual equality between two inner branches (TPC-DS Q72's
	// d1.d_week_seq = d2.d_week_seq) also reduces their rows once both are
	// prepared (reduceSnowflakeCrossKeys).
	dimOf := map[int]int{}
	for d, dim := range s.dims {
		dimOf[dim.item] = d
	}
	for _, edge := range edges {
		if isTree(edge) || edge.a == s.fact || edge.b == s.fact || outer[edge.a] || outer[edge.b] {
			continue
		}
		if ra, rb := branchOf(edge.a), branchOf(edge.b); ra != rb {
			s.crossKeys = append(s.crossKeys, snowflakeCrossKey{a: dimOf[ra], b: dimOf[rb], aItem: edge.a, bItem: edge.b, aCol: edge.aCol, bCol: edge.bCol})
		}
	}
	// Conditions inside one branch are joined there; the rest span branches.
	var rest []Expr
	for _, x := range cross {
		idx, _ := jp.itemsOf(x)
		roots := map[int]bool{}
		for _, i := range idx {
			if i == s.fact {
				roots[-1] = true
			} else {
				roots[branchOf(i)] = true
			}
		}
		// A condition on a branch's outer item applies after its
		// NULL-extension: never inside the branch's join (snowflakeBranchPlan).
		inBranch := false
		if len(roots) == 1 && !slices.ContainsFunc(idx, func(i int) bool { return outer[i] }) {
			for r := range roots {
				inBranch = r >= 0 && snowflakeBranchHasPlan(s.dims, r)
			}
		}
		if !inBranch {
			rest = append(rest, x)
			columnRefs(x, s.need)
			columnRefs(x, s.outNeed)
		}
	}
	s.residual = andAll(rest)
	return s, true
}

// snowflakeParallelPredicate is parallelPredicate, also admitting constant
// operands that hold no subquery, such as TPC-H's CAST('1995-03-15' AS date):
// every worker evaluates them identically, and none can run a subquery once
// per worker (parallel workers own fresh executor caches).
func snowflakeParallelPredicate(x Expr) bool {
	ok, _ := snowflakeParallelCheck(x)
	return ok
}

// snowflakeParallelCheck returns snowflakeParallelPredicate(x) and whether x
// is a constant that holds no subquery. walkExpr visits only the operands of
// a Unary or Binary node, and neither node kind makes an expression
// non-constant, so both answers are combined from their operands. A key
// demand's left-deep OR of 10,664 equalities (TPC-H Q9) is then walked once:
// checking each level's constness with its own walk took about a second.
// Other nodes are checked with walks, as before.
func snowflakeParallelCheck(x Expr) (ok, constant bool) {
	switch v := x.(type) {
	case nil:
		return true, true
	case *Unary:
		ok, constant := snowflakeParallelCheck(v.X)
		if constant {
			return true, true
		}
		return v.Op == "NOT" && ok, false
	case *Binary:
		okL, constL := snowflakeParallelCheck(v.L)
		okR, constR := snowflakeParallelCheck(v.R)
		if constL && constR {
			return true, true
		}
		switch v.Op {
		case "AND", "OR", "=", "!=", "<>", "<", "<=", ">", ">=":
			return okL && okR, false
		}
		return parallelPredicate(x), false
	}
	if isConstant(x) && !exprContains(x, func(n Expr) bool { _, ok := n.(*Subquery); return ok }) {
		return true, true
	}
	if v, ok := x.(*Func); ok && (v.Name == "LIKE" || v.Name == "ILIKE") {
		for _, a := range v.Args {
			if !snowflakeParallelPredicate(a) {
				return false, false
			}
		}
		return true, false
	}
	return parallelPredicate(x), false
}

// snowflakeBroadFactShare: a filtered snowflake fact matching at least
// 1/snowflakeBroadFactShare of its row sequence is scanned in parallel.
const snowflakeBroadFactShare = 8

// snowflakeCandidateEstimate counts index matches using the same proof as
// join ordering. The result only chooses how workers read their ranges.
func (e *executor) snowflakeCandidateEstimate(ctx context.Context, base, view *tableMeta, query string) (matches, rows int64, err error) {
	last, err := e.store.rowSequence(ctx, base)
	if err != nil || last <= 0 {
		return 0, 0, cancelled(ctx)
	}
	var n int64
	if base.SnapshotOverlay {
		if !e.snapshotIndexable(ctx, base) {
			return 0, 0, cancelled(ctx)
		}
		n, err = e.store.countSnapshotCandidates(ctx, base, query)
	} else {
		n, err = e.store.countMatches(ctx, view.index(), query)
	}
	if err != nil {
		return 0, 0, cancelled(ctx)
	}
	return n, last, nil
}

func parallelSnowflakeMatches(matches, rows int64) bool {
	return rows > 0 && matches >= 1+(rows-1)/snowflakeBroadFactShare
}

// A moderately selective RAM filter saves enough HASH reads to justify
// querying Search in each worker range. Dense and unproven filters retain
// directory scans, and sparse filters retain the established serial path.
// Reusing the pure-predicate proof prevents Search from skipping a row
// whose SQL predicate evaluation would raise an error.
func (e *executor) parallelSnowflakeIndexRanges(ctx context.Context, meta *tableMeta, predicate Expr, matches, rows int64) bool {
	return arrowReadOptimizationEnabled("REDIS_ARROW_PARALLEL_SNOWFLAKE_INDEX_RANGES") && e.arrowIndexCandidatesAvailable(ctx) &&
		!e.store.flexEnabled() && e.outer == nil && rows < exactDoubleLimit &&
		len(meta.SnapshotSegments) == 0 && meta.SnapshotRows != nil &&
		parallelSnowflakeMatches(matches, rows) && matches <= rows/2 &&
		snowflakePurePredicate(predicate, meta.types())
}

// snowflakeParallelDimensionRows is the smallest single-table branch read in
// parallel exact-directory chunks (TPC-H Q9 reads all orders and partsupp).
var snowflakeParallelDimensionRows int64 = 65536

// scanParallelDimension reads a large single-table snowflake branch with the
// fact's exact-directory chunk reader. Workers collect rows per chunk; keep
// then receives them in chunk (row-ID) order, as the serial scan delivers
// them, so bucket order and output order do not depend on worker timing.
//
// Each worker copies its chunk's rows, limited to the shape's output columns
// (which include the dimension's key columns), into a colStore as it reads
// them, so its row maps are reused (rowPool); keep receives the chunks'
// stores in chunk order.
func (e *executor) scanParallelDimension(ctx context.Context, shape *starShape, jp *joinPlan, item int, params []Value, keep func(*colStore) error) (handled bool, resultErr error) {
	it := jp.items[item]
	base := it.base
	if !shape.snowflake || !e.parallelTableEligible(ctx, base) {
		return false, nil
	}
	if n, ok := starRows(base); !ok || n < snowflakeParallelDimensionRows {
		return false, nil
	}
	// A dimension filtered by a small fact's keys (factKeyDemand) is one
	// Search union of at most demandTermLimit keys: read serially, without
	// the row-sequence read and candidate count of the chunked reader. A
	// longer demand (factKeysExpr) may not be pushed, so the count decides.
	// A date-sideways restriction likewise keeps its indexed serial scan.
	for _, dim := range shape.dims {
		if dim.item == item && (dim.factKeyed || dim.dateSidewaysIndex) {
			return false, nil
		}
	}
	view := it.view()
	need := map[string]bool{}
	for c := range shape.need {
		if strings.HasPrefix(c, it.prefix) {
			need[c] = true
		}
	}
	predicate := andAll(shape.filters[item])
	if !snowflakeParallelPredicate(predicate) {
		return false, nil
	}
	wp, err := e.planWhere(ctx, predicate, view, params)
	if err != nil {
		return true, err
	}
	if wp.none {
		return true, nil
	}
	if wp.keys != nil {
		return false, nil
	}
	return e.parallelTableRead(ctx, base, view, wp, predicate, need, params, int64(shape.dimensionCap()), nil, keep, shape.outNeed)
}

// parallelTableEligible reports whether base can be read by the parallel
// exact-directory or shared-candidate chunk readers: a published, driver-
// owned managed table read under a statement pin, with no private segments.
func (e *executor) parallelTableEligible(ctx context.Context, base *tableMeta) bool {
	scope := snapshotOf(ctx)
	if e.workerBudget == nil || e.store == nil || !e.store.snapshots || scope == nil || scope.pin == nil ||
		base.isMem || base.view != nil || !managedRowIDTable(base) || snapshotDataID(base.prefix()) == "" || len(base.PendingCleanup) > 0 {
		return false
	}
	for _, seg := range base.snapshotSegments() {
		if snapshotOwns(ctx, seg.Prefix) {
			return false
		}
	}
	return true
}

// parallelTableRows reads one eligible table's rows matching predicate (wp is
// its plan) with parallel workers, and keep receives them in chunk (row-ID)
// order. With Flex, a filter's shared complete candidates are split across
// the workers (sharedFlexCandidates); otherwise workers read exact
// directories. The complete predicate is checked on every row. More than
// limit rows end the read with errStarDimensionCap. handled false means the
// table keeps its serial read.
func (e *executor) parallelTableRows(ctx context.Context, base, view *tableMeta, wp wherePlan, predicate Expr, need map[string]bool, params []Value, limit int64, keep func([]map[string]Value) error) (handled bool, err error) {
	return e.parallelTableRead(ctx, base, view, wp, predicate, need, params, limit, keep, nil, nil)
}

// parallelTableRead is parallelTableRows, or, with keepStore instead of
// keep, its copy into column stores: each worker reads its chunks with
// transient rows from a row pool of its own (scanRequest.rowPool) and copies
// them, limited to storeCols when it is not nil, into each chunk's colStore,
// which keepStore receives in chunk order.
func (e *executor) parallelTableRead(ctx context.Context, base, view *tableMeta, wp wherePlan, predicate Expr, need map[string]bool, params []Value, limit int64,
	keep func([]map[string]Value) error, keepStore func(*colStore) error, storeCols map[string]bool) (handled bool, err error) {
	scope := snapshotOf(ctx)
	var cands *snapshotCandidateScan
	var candBounds [][2]string
	var indexRanges bool
	if wp.query != "*" {
		if predicate == nil {
			return false, nil
		}
		var over bool
		if cands, candBounds, over, err = e.flexReaderPlan(ctx, view, wp.query); err != nil {
			return true, err
		}
		if cands == nil && !over {
			// Flex refusing the complete candidates proves a large set;
			// otherwise ask the same index count the join order uses.
			matches, rows, err := e.snowflakeCandidateEstimate(ctx, base, view, wp.query)
			if err != nil || !parallelSnowflakeMatches(matches, rows) {
				return err != nil, err
			}
			indexRanges = keepStore != nil && e.parallelSnowflakeIndexRanges(ctx, view, predicate, matches, rows)
		}
	}
	var grant, chunks int
	var last int64
	chunkRows := starChunkRows
	defer func() {
		if grant > 0 && e.workerGrant != nil {
			e.workerGrant.Store(int64(grant))
		}
	}()
	if cands != nil {
		if grant, err = e.workerBudget.acquireBounded(ctx, e.queryWorkers, min(len(candBounds), 32)); err != nil {
			return true, cancelled(ctx)
		}
		defer e.workerBudget.release(grant)
		chunks = len(candBounds)
		// The Search query only selected the candidates; every row is
		// checked against the complete predicate.
		wp.residual, wp.original = predicate, predicate
	} else {
		last, err = e.store.rowSequence(ctx, base)
		if err == goredis.Nil {
			return false, nil
		}
		if err != nil {
			return true, wrapRedis(err, "reading snowflake dimension row sequence failed")
		}
		if last < 2048 {
			return false, nil
		}
		if grant, err = e.workerBudget.acquireBounded(ctx, e.queryWorkers, int(min(last/1024, 32))); err != nil {
			return true, cancelled(ctx)
		}
		defer e.workerBudget.release(grant)
		if indexRanges {
			chunkRows = arrowFilterWindow
		}
		if chunks = starFactChunkCountFor(last, grant, chunkRows); chunks == 0 {
			return false, nil
		}
		// The full predicate is checked on every candidate from either source.
		copy := *view
		copy.SnapshotOverlay = true
		view = &copy
		wp.residual, wp.original = predicate, predicate
		if !indexRanges {
			wp.query = "*"
		}
	}
	capacity := ownedFactRowCapacity(len(need))
	results := make([][]map[string]Value, chunks)
	var stores []*colStore
	if keepStore != nil {
		stores = make([]*colStore, chunks)
	}
	var total, next atomic.Int64
	// capped stops the workers at the row limit. Cancelling their shared
	// context instead would interrupt in-flight commands and close the
	// execution's connections, which the caller's fallback (the eager join, or
	// a spilled re-read) still needs (#654).
	var capped atomic.Bool
	var wg sync.WaitGroup
	var panicMu sync.Mutex
	var panicValue any
	child, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	for w := 0; w < grant; w++ {
		local := *e
		local.cache = newExecCache()
		wg.Add(1)
		go func(local *executor) {
			defer wg.Done()
			defer func() {
				if r := recover(); r != nil {
					panicMu.Lock()
					if panicValue == nil {
						panicValue = r
					}
					panicMu.Unlock()
					cancel(errStarProbeStopped)
				}
			}()
			var pool *scanRowPool
			if stores != nil {
				pool = &scanRowPool{}
			}
			for {
				chunk := int(next.Add(1) - 1)
				if chunk >= chunks || child.Err() != nil || capped.Load() {
					return
				}
				req := scanRequest{meta: view, where: wp, need: need, rowCapacity: capacity, rowPool: pool}
				if cands != nil {
					req.flexCandidates = cands.split(candBounds[chunk][0], candBounds[chunk][1], nil)
				} else {
					bounds := starFactChunkRange(last, chunks, chunk)
					bounds.cap = chunkRows
					if indexRanges {
						bounds.hi = min(bounds.hi, last)
					}
					req.ranges, req.joinIndexRange = &bounds, indexRanges
				}
				err := local.scanPages(child, req, params, func(rows []map[string]Value) error {
					if capped.Load() || total.Add(int64(len(rows))) > limit {
						capped.Store(true)
						return errStarDimensionCap
					}
					if stores != nil {
						st := stores[chunk]
						if st == nil {
							st = &colStore{hint: max(len(rows), int(starChunkRows))}
							stores[chunk] = st
						}
						for _, row := range rows {
							st.add(row, storeCols)
						}
						return nil
					}
					results[chunk] = append(results[chunk], rows...)
					return nil
				})
				if err == errStarDimensionCap {
					return
				}
				if err != nil {
					cancel(err)
					return
				}
			}
		}(&local)
	}
	wg.Wait()
	if panicValue != nil {
		panic(panicValue)
	}
	if capped.Load() && child.Err() == nil {
		return true, errStarDimensionCap
	}
	if err := poolErr(ctx, child); err != nil {
		return true, err
	}
	if err := scope.pin.valid(ctx); err != nil {
		return true, err
	}
	for chunk := range results {
		if stores != nil {
			if stores[chunk] != nil {
				if err := keepStore(stores[chunk]); err != nil {
					return true, err
				}
			}
			stores[chunk] = nil
			continue
		}
		if err := keep(results[chunk]); err != nil {
			return true, err
		}
		results[chunk] = nil
	}
	return true, nil
}

func snowflakeBranchHasPlan(dims []starDimension, root int) bool {
	for _, d := range dims {
		if d.item == root {
			return d.branch != nil
		}
	}
	return false
}

// snowflakeBranchPlan copies a branch's items into a join of their own: each
// item's filters stay pushed into its scan, and every tree edge and residual
// among the branch's inner items is a WHERE condition of that join. An outer
// member, a leaf whose ON joins only its parent (planSnowflakeShape), follows
// them as a LEFT JOIN on its tree edges and own filters; conditions on it
// stay residuals of the whole shape.
func snowflakeBranchPlan(jp *joinPlan, members []int, root int, filters map[int][]Expr, edges []snowflakeEdge, cross []Expr, isTree func(snowflakeEdge) bool, outer map[int]bool) (*joinPlan, []int) {
	order := []int{root}
	var outerMembers []int
	for _, i := range members {
		switch {
		case i == root:
		case outer[i]:
			outerMembers = append(outerMembers, i)
		default:
			order = append(order, i)
		}
	}
	inner := len(order)
	order = append(order, outerMembers...)
	member := map[int]bool{}
	for _, i := range order {
		member[i] = true
	}
	var conds []Expr
	on := map[int][]Expr{}
	for _, edge := range edges {
		if !member[edge.a] || !member[edge.b] || !isTree(edge) {
			continue
		}
		switch {
		case outer[edge.a]:
			on[edge.a] = append(on[edge.a], edge.expr)
		case outer[edge.b]:
			on[edge.b] = append(on[edge.b], edge.expr)
		default:
			conds = append(conds, edge.expr)
		}
	}
	for _, x := range cross {
		idx, _ := jp.itemsOf(x)
		inside := len(idx) > 0
		for _, i := range idx {
			inside = inside && member[i] && !outer[i]
		}
		if inside {
			conds = append(conds, x)
		}
	}
	sub := &joinPlan{}
	for k, i := range order {
		it := *jp.items[i]
		it.kind, it.comma, it.on, it.extra, it.isolated, it.nullable, it.tag = "INNER", false, nil, nil, false, false, ""
		if k == 0 {
			it.kind = ""
		}
		if k >= inner {
			it.kind, it.nullable = "LEFT", true
			it.on = andAll(append(append([]Expr(nil), on[i]...), filters[i]...))
		}
		it.pushed = append([]Expr(nil), filters[i]...)
		sub.items = append(sub.items, &it)
	}
	sub.items[inner-1].extra = conds
	return sub, order
}
