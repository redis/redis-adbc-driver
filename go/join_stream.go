// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"github.com/apache/arrow-adbc/go/adbc"
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
)

const starDimensionRows = 262144
const starOutputPage = 256

type starDimension struct {
	item              int
	factCols, dimCols []string
	// rows are the prepared dimension's retained rows by key (starDimRows);
	// nil before preparation and while the dimension is spilled.
	rows *starDimRows
	// branch pre-joins a snowflake branch rooted at item (planSnowflakeShape);
	// branchItems are its join items. A nil branch scans item alone.
	branch      *joinPlan
	branchItems []int
	// unfiltered proves the dimension retains every row of its stored tables
	// (starDimensionUnfiltered), so its key demand excludes only fact rows the
	// inner join drops anyway: with Flex it keeps maxUnionTerms
	// (starFactDimensionDemand). False when not proven.
	unfiltered bool
	// constrained is set when an item of the dimension has a filter of its
	// own or a condition lies within its items (starDimensionConstrained):
	// an unconstrained one reads sideways (snowflakeSidewaysPlan).
	constrained bool
	// demandLimit, when larger than the limit starFactDimensionDemand is
	// given, caps this dimension's fact key demand instead: a large fact's
	// demand with Flex (flexFactDemandLimit).
	demandLimit    int
	ramFactDemand  bool
	ramRangeDemand bool
	// keyTagLimits, parallel to factCols, raises the cap of a fact column
	// with a TAG key mirror (flexKeyTagDemandLimit; 0: none). A dimension
	// proven unfiltered keeps its cap.
	keyTagLimits []int
	// outer marks the NULL-supplying table of a LEFT JOIN, a leaf joined to
	// the fact by its own ON equalities (planSnowflakeShape): a fact row
	// without a match, or with a NULL key, continues without its columns.
	outer bool
	// factKeyed is set when the fact was read first and this dimension (its
	// root) is filtered by the fact rows' keys in short key demands only
	// (factKeyDemand), each one pushed union.
	factKeyed bool
	// A small prepared date branch supplied a native date bound for this scan.
	dateSidewaysIndex bool
}
type starShape struct {
	segmentMembership []*Subquery // positive integer membership folded into a projected join key
	fact              int
	dims              []starDimension
	need              map[string]bool
	filters           map[int][]Expr
	filtered          bool
	// Snowflake shapes check residual on every complete output row, with an
	// evaluator and statement cache per probing worker (newEnv, residualEnvs;
	// called before the workers start), and retain up to dimensionRows
	// dimension rows (0 means starDimensionRows).
	snowflake     bool
	residual      Expr
	dimensionRows int
	newEnv        func() *evalEnv
	// parallelDimensions counts dimensions read by scanParallelDimension.
	parallelDimensions int
	// outNeed are the columns output rows must keep (the consumer's and the
	// residual's); retained snowflake dimension rows are compacted to them.
	outNeed map[string]bool
	// dateGuards are a snowflake residual's date arithmetic operands, checked
	// before any dimension or fact row is read (streamJoinPages).
	dateGuards []snowflakeDateGuard
	// crossKeys are residual equalities between two inner dimensions, which
	// reduce each other's prepared rows (reduceSnowflakeCrossKeys).
	crossKeys []snowflakeCrossKey
	// Built only for the serial Arrow probe once a fact page is available.
	columnarCrossProbe *snowflakeCrossProbe
	// rangeDemands counts necessary integer bounds derived from other sources.
	rangeDemands    int
	dimensionBounds int
	// factPrefetch is the fact's complete Flex candidate read, started while
	// the last dimensions are prepared (startFactPrefetch), or nil.
	factPrefetch *factPrefetch
	// sink, when set, receives the output rows one at a time in a scratch
	// map instead of visit's pages of new maps (join_transient_rows.go). Its
	// error stops the join where visit's error for the page holding that row
	// would.
	sink starRowSink
}

// smallRowEntries is the most entries a Go map holds in its single first
// group of slots; a map created with a capacity hint up to it has one group.
const smallRowEntries = 8

// compactDimensionRow keeps only the output columns of a retained row. A
// fresh row (freshDimensionRows) of at most smallRowEntries entries occupies
// one map group, which a smaller copy would not shrink, so its other columns
// are deleted in place instead of copying the row (#652). Decoders create such
// rows with a capacity of one entry per decoded column (decodedRowCapacity,
// ownedFactRowCapacity) or grow them from empty (scanItem's in-memory copies).
func (s *starShape) compactDimensionRow(row map[string]Value, fresh bool) map[string]Value {
	if s.outNeed == nil {
		return row
	}
	kept := 0
	for k := range row {
		if s.outNeed[k] {
			kept++
		}
	}
	if kept == len(row) {
		return row
	}
	if fresh && len(row) <= smallRowEntries {
		for k := range row {
			if !s.outNeed[k] {
				delete(row, k)
			}
		}
		return row
	}
	out := make(map[string]Value, kept)
	for k, v := range row {
		if s.outNeed[k] {
			out[k] = v
		}
	}
	return out
}

// freshDimensionRows reports whether a streamed join's plain (non-branch)
// dimension reader passes newly decoded row maps that nothing else
// references: scans of a plain managed table, and the per-row copies scanItem
// makes of an in-memory relation. Views, lazy, grouped or joined relations and
// materialized reads may hand out rows they share.
func freshDimensionRows(base *tableMeta) bool {
	if base == nil || base.view != nil || base.lazy != nil || base.group != nil || base.join != nil || base.MaterializedSQL != "" || base.matviewRead != nil {
		return false
	}
	return base.isMem || managedRowIDTable(base)
}

// outerCount is the number of outer (NULL-extending) dimensions.
func (s *starShape) outerCount() int {
	n := 0
	for _, d := range s.dims {
		if d.outer {
			n++
		}
	}
	return n
}

func (s *starShape) hasOuter() bool { return s.outerCount() > 0 }

func (s *starShape) dimensionCap() int {
	if s.dimensionRows > 0 {
		return s.dimensionRows
	}
	return starDimensionRows
}

// Reordering input is allowed only for exact, order-insensitive reduction.
// In particular ordered/distinct aggregates, floating group representatives,
// subqueries, volatile functions and checked integer arithmetic stay eager.
func streamingStarAggregate(plan *selectPlan, aggs []*Func) bool {
	if plan.meta.join == nil || len(plan.sel.GroupBy) == 0 || len(plan.outerAggs) > 0 {
		return false
	}
	safe := true
	check := func(x Expr) {
		walkExpr(x, func(n Expr) {
			switch v := n.(type) {
			case *Subquery:
				safe = false
			case *Func:
				if volatileFuncs[v.Name] {
					safe = false
				}
			}
		})
	}
	for _, it := range plan.items {
		check(it.expr)
	}
	check(plan.having)
	check(plan.qualify)
	for _, o := range plan.order {
		check(o.expr)
	}
	if !safe {
		return false
	}
	types := plan.meta.types()
	for _, g := range plan.sel.GroupBy {
		c, ok := g.(*ColumnRef)
		// Equal dates are identical, so a date group's representative is too.
		if !ok || c.Outer != 0 || c.whole != nil || !snowflakeKeyType(types[c.Name]) || types[c.Name].Fixed {
			return false
		}
	}
	if len(aggs) == 0 {
		return false
	}
	for _, f := range aggs {
		if f.Distinct || f.Filter != nil || len(f.OrderBy) > 0 || f.WithinGroup {
			return false
		}
		switch f.Name {
		case "COUNT", "SUM", "AVG", "MIN", "MAX":
		default:
			return false
		}
		if f.Star {
			if f.Name != "COUNT" {
				return false
			}
			continue
		}
		if len(f.Args) != 1 || !starAggregateInput(f.Args[0], types) {
			return false
		}
	}
	return true
}
func starKeyType(t ColType) bool {
	return t.Kind.isInteger() || t.Kind == KindDecimal || t.Kind == KindString && t.Collation == ""
}
func starAggregateInput(x Expr, types map[string]ColType) bool {
	switch v := x.(type) {
	case *ColumnRef:
		return v.Outer == 0 && v.whole == nil && starKeyType(types[v.Name]) && !types[v.Name].Fixed
	case *Literal:
		return v.V.Null || v.V.T.Kind.isInteger() || v.V.T.Kind == KindDecimal
	case *Case:
		if v.Operand != nil {
			return false
		}
		t, err := inferType(v, types, nil)
		if err != nil || !starKeyType(t) || t.Fixed {
			return false
		}
		for _, w := range v.Whens {
			if !starPurePredicate(w.When, types) || !starAggregateInput(w.Then, types) {
				return false
			}
		}
		return v.Else == nil || starAggregateInput(v.Else, types)
	case *Binary:
		if !starAggregateInput(v.L, types) || !starAggregateInput(v.R, types) {
			return false
		}
		t, err := inferType(x, types, nil)
		if err != nil || t.Kind != KindDecimal {
			return false
		}
		switch v.Op {
		case "+", "-", "*":
			return true
		case "/":
			l, ok := v.R.(*Literal)
			if !ok || l.V.Null {
				return false
			}
			if l.V.T.Kind.isInteger() {
				return l.V.I != 0
			}
			return l.V.T.Kind == KindDecimal && l.V.D.Sign() != 0
		}
	}
	return false
}
func starRows(m *tableMeta) (int64, bool) {
	if m.view != nil || m.lazy != nil || m.group != nil || m.join != nil || m.Live || m.Unmanaged || len(m.PendingCleanup) > 0 {
		return 0, false
	}
	if m.isMem {
		return int64(m.memLen()), true
	}
	if m.SnapshotRows == nil {
		return 0, false
	}
	var n int64
	for _, s := range m.snapshotSegments() {
		if s.Rows < 0 || n > int64(^uint64(0)>>1)-s.Rows {
			return 0, false
		}
		n += s.Rows
	}
	return n, true
}

// Only column equalities are admitted. Their same-type keys are exactly the
// existing joinKey contract, with no casts, temporal normalization or errors.
func (e *executor) planStarShape(ctx context.Context, jp *joinPlan, need map[string]bool, residual Expr) (*starShape, bool) {
	return e.planPreparedStarShape(ctx, jp, need, residual, nil, false)
}

func (e *executor) planPreparedStarShape(ctx context.Context, jp *joinPlan, need map[string]bool, residual Expr, segmentEnv *evalEnv, segmentOnly bool) (*starShape, bool) {
	if len(jp.items) < 2 || len(jp.merged) > 0 {
		return nil, false
	}
	s := &starShape{need: map[string]bool{}, filters: map[int][]Expr{}}
	types := map[string]ColType{}
	for _, it := range jp.items {
		for k, t := range it.view().types() {
			types[k] = t
		}
	}
	for k := range need {
		s.need[k] = true
	}
	var maxRows int64 = -1
	projectedFact := -1
	sourceRows := make([]int64, len(jp.items))
	for i, it := range jp.items {
		if it.kind != "" && it.kind != "INNER" && it.kind != "CROSS" || it.lateral != nil || it.isolated || it.tag != "" && need[it.tag] || len(it.scopeRels) > 0 || it.natural || len(it.using) > 0 {
			return nil, false
		}
		// Private owned directories can change while staged work proceeds; their
		// declared row counts are not immutable published admission bounds.
		if !it.base.isMem {
			for _, seg := range it.base.snapshotSegments() {
				if snapshotOwns(ctx, seg.Prefix) {
					return nil, false
				}
			}
		}
		n, ok := starRows(it.base)
		if it.base.view != nil {
			n, ok = e.deferredUnionRowBound(ctx, it.base)
		}
		if !ok || n == 0 {
			return nil, false
		}
		sourceRows[i] = n
		if segmentOnly && it.base.SnapshotArrow != nil {
			if projectedFact >= 0 {
				return nil, false
			}
			projectedFact = i
		}
		if n > maxRows {
			maxRows = n
			s.fact = i
		}
	}
	if segmentOnly {
		if projectedFact < 0 {
			return nil, false
		}
		s.fact = projectedFact
	}
	var conds []Expr
	for _, it := range jp.items {
		if it.on != nil {
			conds = append(conds, conjuncts(it.on, nil)...)
		}
		conds = append(conds, it.extra...)
		conds = append(conds, it.pushed...)
	}
	if residual != nil {
		conds = append(conds, conjuncts(residual, nil)...)
	}
	originalFact := s.fact
	if !segmentOnly && segmentEnv != nil && arrowReadOptimizationEnabled("REDIS_ARROW_PLAN_COST") {
		s.fact = costArrowStarPair(jp, sourceRows, conds, need, segmentEnv, s.fact)
	}
	var dimRows, physicalDimRows int64
	for i, it := range jp.items {
		if i != s.fact {
			// Only the streamed fact may be deferred; every retained dimension
			// still satisfies the established direct-source admission proof.
			if it.base.view != nil {
				return nil, false
			}
			n := sourceRows[i]
			physicalDimRows = min(int64(starDimensionRows+1), physicalDimRows+min(n, int64(starDimensionRows+1)))
			if len(it.pushed) == 0 {
				dimRows += n
			}
			if dimRows > starDimensionRows {
				return nil, false
			}
			s.dims = append(s.dims, starDimension{item: i})
		}
	}
	s.filtered = physicalDimRows > starDimensionRows
	if segmentEnv != nil && jp.items[s.fact].base.SnapshotArrow == nil {
		segmentEnv = nil
	}
	seen := map[*Binary]bool{}
	for _, x := range conds {
		idx, movable := jp.itemsOf(x)
		if segmentEnv != nil && movable && len(idx) == 1 {
			if sq, ok := x.(*Subquery); ok && segmentStarMembership(sq, types) {
				if !slices.Contains(s.segmentMembership, sq) {
					s.segmentMembership = append(s.segmentMembership, sq)
				}
				continue
			}
			x = segmentStarConstant(x, segmentEnv)
		}
		if movable && len(idx) == 1 {
			relation := idx[0]
			pure := starPurePredicate(x, types)
			if !pure && ctx.Value(streamedDistinctAntiKey{}) != nil {
				_, _, _, pure = bindArrowSegmentLike(jp.items[relation].view(), x)
			}
			if pure {
				s.filters[relation] = append(s.filters[relation], x)
				columnRefs(x, s.need)
				continue
			}
		}
		b, ok := x.(*Binary)
		if !ok || b.Op != "=" {
			return nil, false
		}
		if seen[b] {
			continue
		}
		seen[b] = true
		l, lok := b.L.(*ColumnRef)
		r, rok := b.R.(*ColumnRef)
		if !lok || !rok || l.Outer != 0 || r.Outer != 0 || l.whole != nil || r.whole != nil {
			return nil, false
		}
		li, ri := -1, -1
		var lt, rt ColType
		for i, it := range jp.items {
			if c, ok := it.view().column(l.Name); ok {
				li = i
				lt = c.Type
			}
			if c, ok := it.view().column(r.Name); ok {
				ri = i
				rt = c.Type
			}
		}
		if li == ri || li < 0 || ri < 0 || lt != rt || !starKeyType(lt) {
			return nil, false
		}
		if ri == s.fact {
			li, ri = ri, li
			l, r = r, l
		}
		if li != s.fact {
			return nil, false
		}
		s.need[l.Name] = true
		s.need[r.Name] = true
		for i := range s.dims {
			if s.dims[i].item == ri {
				s.dims[i].factCols = append(s.dims[i].factCols, l.Name)
				s.dims[i].dimCols = append(s.dims[i].dimCols, r.Name)
			}
		}
	}
	for i, d := range s.dims {
		if len(d.dimCols) == 0 {
			return nil, false
		}
		s.dims[i].unfiltered = starDimensionUnfiltered(jp, s.filters, []int{d.item}, nil)
		s.dims[i].constrained = len(s.filters[d.item]) != 0
	}
	if s.fact != originalFact {
		if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
			metrics.costReoriented.Add(1)
		}
	}
	return s, true
}

// starDimensionUnfiltered reports whether a dimension's items (the dimension,
// or every table of its snowflake branch) are stored tables whose rows it
// retains in full: none has a filter of its own, or is an in-memory relation
// (a CTE or derived table, whose definition may have filtered its rows), and
// no other condition (conds) lies within the items. Only the branch's tree
// edges join them.
func starDimensionUnfiltered(jp *joinPlan, filters map[int][]Expr, items []int, conds []Expr) bool {
	for _, i := range items {
		if base := jp.items[i].base; base.isMem || base.view != nil {
			return false
		}
	}
	return !starDimensionConstrained(jp, filters, items, conds)
}

// starDimensionConstrained reports whether one of a dimension's items has a
// filter of its own, or a condition (conds) lies within the items.
func starDimensionConstrained(jp *joinPlan, filters map[int][]Expr, items []int, conds []Expr) bool {
	member := map[int]bool{}
	for _, i := range items {
		if len(filters[i]) > 0 {
			return true
		}
		member[i] = true
	}
	for _, x := range conds {
		idx, _ := jp.itemsOf(x)
		inside := len(idx) > 0
		for _, i := range idx {
			inside = inside && member[i]
		}
		if inside {
			return true
		}
	}
	return false
}
func starRowKey(row map[string]Value, cols []string) (string, bool) {
	var b strings.Builder
	for _, c := range cols {
		v, ok := row[c]
		if !ok {
			return "", false
		}
		k, ok := joinKey(v)
		if !ok {
			return "", false
		}
		b.WriteString(strconv.Itoa(len(k)))
		b.WriteByte(':')
		b.WriteString(k)
	}
	return b.String(), true
}

// The callback never sees more than starOutputPage rows. Only small dimensions
// are retained; each complete fact page is released before fetching the next.
func (e *executor) scanStarJoinPages(ctx context.Context, req scanRequest, params []Value, visit func([]map[string]Value) error) (bool, error) {
	return e.streamJoinPages(ctx, req.meta.join, req.need, req.where.residual, params, true, visit)
}

// snowflakeJoinRows is the materialized join of scanMem through a streamed
// snowflake shape, when one applies. Its WHERE residual is re-checked by the
// caller on the returned rows, as for runJoin.
func (e *executor) snowflakeJoinRows(ctx context.Context, jp *joinPlan, need map[string]bool, params []Value) ([]map[string]Value, bool, error) {
	var rows []map[string]Value
	handled, err := e.streamJoinPages(ctx, jp, need, nil, params, false, func(page []map[string]Value) error {
		if err := retainedAllocate(ctx, int64(len(page)), 256); err != nil {
			return err
		}
		rows = append(rows, page...)
		return nil
	})
	return rows, handled, err
}

// streamJoinPages streams an admitted star (when star is set) or snowflake
// shape. A shape whose dimensions exceed their cap falls back before visit.
func (e *executor) streamJoinPages(ctx context.Context, jp *joinPlan, reqNeed map[string]bool, residual Expr, params []Value, star bool, visit func([]map[string]Value) error) (bool, error) {
	return e.streamJoin(ctx, jp, reqNeed, residual, params, star, visit, nil)
}

// streamJoin is streamJoinPages, with the output rows going to sink instead
// of visit when sink is set. A shape that falls back does so before either.
func (e *executor) streamJoin(ctx context.Context, jp *joinPlan, reqNeed map[string]bool, residual Expr, params []Value, star bool, visit func([]map[string]Value) error, sink starRowSink) (bool, error) {
	return e.streamJoinPrepared(ctx, jp, reqNeed, residual, params, star, visit, sink, nil, false, nil)
}

func (e *executor) streamJoinPrepared(ctx context.Context, jp *joinPlan, reqNeed map[string]bool, residual Expr, params []Value, star bool,
	visit func([]map[string]Value) error, sink starRowSink, segmentEnv *evalEnv, segmentOnly bool, prepared func(*starShape, Expr) (bool, error)) (bool, error) {

	traceOuterLeaf := os.Getenv("REDIS_ARROW_OUTER_LEAF_DEMAND") == "1"
	if traceOuterLeaf {
		recordOuterLeafAdmission(ctx, outerLeafStreamEntered)
		if prepared != nil {
			recordOuterLeafAdmission(ctx, outerLeafPreparedCall)
		}
	}
	if ctx.Value(retainedAllocationKey{}) != nil {
		if traceOuterLeaf {
			recordOuterLeafAdmission(ctx, outerLeafRetainedContext)
		}
		return false, nil
	}
	var shape *starShape
	ok := false
	if star {
		shape, ok = e.planPreparedStarShape(ctx, jp, reqNeed, residual, segmentEnv, segmentOnly)
	}
	if !ok && prepared == nil {
		shape, ok = e.planSnowflakeShape(ctx, jp, reqNeed, residual)
	} else if !ok && segmentEnv != nil && e.advancedSegmentStarAvailable() {
		shape, ok = e.planSnowflakeShape(ctx, jp, reqNeed, residual)
		if ok {
			fact := jp.items[shape.fact].view()
			ok = segmentStarCanReadFact(fact, shape.need) &&
				supportsSegmentStarComparisons(shape.residual, segmentEnv.types)
		}
	}
	if !ok {
		return false, nil
	}
	if traceOuterLeaf {
		recordOuterLeafAdmission(ctx, outerLeafShapeBound)
	}
	if prepared != nil && os.Getenv("REDIS_ARROW_PREFLIGHT_COMPOSITE_STAR_KEYS") == "1" &&
		slices.ContainsFunc(shape.dims, func(dim starDimension) bool { return len(dim.factCols) > arrowStarMaxKeyColumns }) {
		// The prepared star protocol cannot represent this key. Preserve
		// the normal streaming join without preparing its dimensions twice.
		if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
			m.preparedStarCompositeKeySkips.Add(1)
		}
		return false, nil
	}
	if prepared != nil && shape.snowflake && arrowReadOptimizationEnabled("REDIS_ARROW_PREPARED_SNOWFLAKE_CAP_PROOF") {
		rows, err := e.preparedSnowflakeOversizedLeaf(ctx, jp, shape)
		if err != nil {
			return false, err
		}
		if rows > arrowFilterKeys {
			if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
				m.preparedSnowflakeCapSkips.Add(1)
			}
			e.diagnostics.setPlan(map[string]any{"kind": "prepared_snowflake_cap_skip", "dimension_rows": rows, "dimension_cap": arrowFilterKeys})
			return false, nil
		}
	}
	shape.sink = sink
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.snowflakeDimensionBounds.Add(int64(shape.dimensionBounds))
	}
	kind := "streaming_star_join"
	if shape.snowflake {
		kind = "streaming_snowflake_join"
	}
	e.diagnostics.setPhase(kind)
	marker := map[string]any{"kind": kind, "dimension_count": len(shape.dims), "output_page_rows": starOutputPage}
	if sink != nil {
		marker["transient_rows"] = true
	}
	e.diagnostics.setPlan(marker)
	if shape.residual != nil {
		types := map[string]ColType{}
		for _, it := range jp.items {
			for k, t := range it.view().types() {
				types[k] = t
			}
		}
		shape.newEnv = e.residualEnvs(ctx, types, params)
	}
	// scanItemWhere reads item i's need columns through filters. Every
	// consumer copies the rows it keeps and changes none (a dimension's
	// starDimRows, the date guards, the serial probe's merges, the spill
	// files and the fact rows read first by readFactFirst), so a stored
	// table's pages may reuse their row maps (rowPool).
	scanItemWhere := func(i int, filters []Expr, need map[string]bool, consume func([]map[string]Value) error) error {
		it := jp.items[i]
		view := it.view()
		wp, err := e.planWhere(ctx, andAll(filters), view, params)
		if err != nil {
			return err
		}
		if wp.none {
			return nil
		}
		sub := scanRequest{meta: view, where: wp, need: need, rowPool: &scanRowPool{}}
		if it.base.view != nil || !it.base.isMem {
			return e.scanPages(ctx, sub, params, consume)
		}
		// Unit/in-memory sources also qualify one page at a time, without touching
		// a shared CTE cache or retaining a second complete fact relation.
		env := e.newEnv(ctx, view.types(), params)
		source := it.base.memRows()
		for start := 0; start < len(source); start += starOutputPage {
			if err := cancelled(ctx); err != nil {
				return err
			}
			rows := make([]map[string]Value, 0, starOutputPage)
			for _, r := range source[start:min(start+starOutputPage, len(source))] {
				m := map[string]Value{}
				for k, v := range r {
					if need[it.prefix+k] {
						m[it.prefix+k] = v
					}
				}
				if wp.residual != nil {
					env.row = m
					v, err := env.eval(wp.residual)
					if err != nil {
						return invalidArg(err)
					}
					if yes, ok := truthy(v); !ok || !yes {
						continue
					}
				}
				rows = append(rows, m)
			}
			if err := consume(rows); err != nil {
				return err
			}
		}
		return nil
	}
	scanItem := func(i int, consume func([]map[string]Value) error) error {
		need := map[string]bool{}
		for c := range shape.need {
			if strings.HasPrefix(c, jp.items[i].prefix) {
				need[c] = true
			}
		}
		return scanItemWhere(i, shape.filters[i], need, consume)
	}
	// A residual's date arithmetic fails only for an operand date within its
	// offset of the date32 range. Every plan reads an operand's item through
	// at least the filters the eager join pushes into its scan, so when none
	// of those rows is that close, no plan's evaluation fails. Otherwise the
	// eager join runs instead, with its own evaluation order and errors.
	for _, g := range shape.dateGuards {
		safe := true
		err := scanItemWhere(g.item, jp.items[g.item].pushed, map[string]bool{g.col: true}, func(rows []map[string]Value) error {
			for _, row := range rows {
				if v, ok := row[g.col]; ok && !v.Null && !snowflakeDateShiftFits(v.I, g.delta) {
					safe = false
					return errSnowflakeDateGuard
				}
			}
			return nil
		})
		if !safe {
			e.diagnostics.setPhase("serial_aggregate")
			e.diagnostics.setPlan(map[string]any{"kind": "eager_join_fallback", "reason": "date_arithmetic_range", "snowflake": shape.snowflake})
			return false, nil
		}
		if err != nil {
			return true, err
		}
	}
	// A small keyed fact is read first, and its keys filter the dimensions
	// (join_fact_first.go). Without fact rows there is no output.
	var facts []map[string]Value
	var factFirst bool
	if prepared == nil {
		var err error
		facts, factFirst, err = e.readFactFirst(ctx, shape, jp, params, scanItem)
		if err != nil {
			return true, err
		}
	}
	factKeyed := 0
	if factFirst {
		if traceOuterLeaf {
			recordOuterLeafAdmission(ctx, outerLeafLegacyFactFirst)
		}
		var err error
		if len(facts) == 0 {
			plan := map[string]any{"kind": kind, "fact": shape.fact, "fact_first_rows": 0, "output_page_rows": starOutputPage}
			if sink != nil {
				plan["transient_rows"] = true
			}
			e.diagnostics.setPlan(plan)
			return true, nil
		}
		if factKeyed, err = e.factKeyDemand(ctx, shape, jp, facts); err != nil {
			return true, err
		}
	}
	observed := 0
	branchRows := make([]int, len(shape.dims))
	retained := make([]int, len(shape.dims)) // rows of each dimension counted in observed
	// A snowflake dimension that takes the retained rows past the cap spills
	// to partition files instead (join_spill.go); spill.remove runs on every exit.
	var spill *joinSpill
	defer func() { spill.remove() }()
	// The spilled join (joinSpilledFacts) keeps only facts that match their
	// partition, so a shape with an outer dimension falls back over the cap.
	spillable := prepared == nil && shape.snowflake && !testNoJoinSpill && !shape.hasOuter()
	// A dimension read sideways (snowflakeSidewaysPlan) is prepared after its
	// sources, through their values: an exact filter on its own rows, which
	// also bounds the key demand it then derives for its branch or the fact.
	ways, order := snowflakeSidewaysPlan(shape, e.snowflakeDateSideways(ctx, shape, jp))
	var firstPair [2]int
	checkPair := false
	if prepared == nil && !factFirst {
		firstPair, checkPair = e.earlyJoinFactPair(ctx, shape, jp, order, ways)
		if checkPair {
			if traceOuterLeaf {
				recordOuterLeafAdmission(ctx, outerLeafEarlyPair)
			}
			order = append(firstPair[:], slices.DeleteFunc(order, func(d int) bool {
				return d == firstPair[0] || d == firstPair[1]
			})...)
		}
	}
	outerLeaf := -1
	if prepared == nil && !factFirst && !checkPair {
		outerLeaf = e.outerLeafDemandIndex(ctx, shape, jp, ways)
		if outerLeaf >= 0 {
			recordOuterLeafAdmission(ctx, outerLeafDeferred)
			order = append(slices.DeleteFunc(order, func(d int) bool { return d == outerLeaf }), outerLeaf)
		}
	}
	outerLeafApplied := false
	sideways := 0
	// A large fact's demand limits depend only on stored row counts, so the
	// fact's candidate read may start before the last dimensions are read.
	if e.largeFactDemand() {
		fact := jp.items[shape.fact]
		if factRows, ok := starRows(fact.base); ok {
			for i := range shape.dims {
				dim := &shape.dims[i]
				if dimRows, ok := starRows(jp.items[dim.item].base); ok {
					dim.demandLimit = flexFactDemandLimit(factRows, dimRows)
					limits, err := e.keyTagDemandLimits(ctx, fact.view(), fact.base, dim, factRows, dimRows)
					if err != nil {
						return true, err
					}
					dim.keyTagLimits = limits
				}
			}
		}
	}
	if !factFirst && e.ramFactDemand(jp.items[shape.fact].view()) {
		factRows, _ := starRows(jp.items[shape.fact].base)
		for i := range shape.dims {
			dim := &shape.dims[i]
			if dim.outer || dim.unfiltered {
				continue
			}
			if rows, ok := starRows(jp.items[dim.item].base); ok && rows > 0 {
				dim.demandLimit = min(ramDemandTerms, flexFactDemandLimit(factRows, rows))
				dim.ramFactDemand = dim.demandLimit > maxUnionTerms
			}
		}
	}
	// Every exit waits for a started prefetch; it is never cancelled.
	defer func() { shape.factPrefetch.wait() }()
	for pos, d := range order {
		if (!checkPair || pos >= len(firstPair)) && prepared == nil && shape.factPrefetch == nil &&
			spill == nil && !factFirst && factPrefetchReady(shape, jp, order, pos) {
			if shape.factPrefetch = e.startFactPrefetch(ctx, shape, jp, params); shape.factPrefetch != nil {
				shape.factPrefetch.after = pos
			}
		}
		dim := &shape.dims[d]
		for _, w := range ways {
			if w.dst != d {
				continue
			}
			filter, err := w.filter(ctx, &shape.dims[w.src], e.demandTermLimit())
			if err != nil {
				return true, err
			}
			if filter == nil {
				continue
			}
			if w.dateOp != "" {
				selective, err := e.snowflakeDateDemandSelective(ctx, jp.items[dim.item].view(), filter)
				if err != nil {
					return true, err
				}
				if !selective {
					continue
				}
				dim.dateSidewaysIndex, dim.constrained = true, true
				if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
					m.snowflakeDateSidewaysDemands.Add(1)
				}
			}
			if dim.branch == nil {
				shape.filters[dim.item] = append(slices.Clone(shape.filters[dim.item]), filter)
			} else {
				for k, i := range dim.branchItems {
					if i == w.dstItem {
						it := dim.branch.items[k]
						it.pushed = append(slices.Clone(it.pushed), filter)
					}
				}
			}
			dim.unfiltered = false
			sideways++
		}
		dim.rows = newStarDimRows()
		fresh := dim.branch == nil && freshDimensionRows(jp.items[dim.item].base)
		keep := func(rows []map[string]Value) error {
			if prepared != nil && shape.snowflake && branchRows[d]+len(rows) > arrowFilterKeys {
				return errStarDimensionCap
			}
			for _, row := range rows {
				branchRows[d]++
				if spill != nil && spill.dim == d {
					if err := cancelled(ctx); err != nil {
						return err
					}
					if k, ok := starRowKey(row, dim.dimCols); ok {
						if err := spill.write(k, shape.compactDimensionRow(row, fresh)); err != nil {
							return err
						}
					}
					continue
				}
				observed++
				retained[d]++
				if observed > shape.dimensionCap() {
					if spill != nil || !spillable {
						if shape.filtered {
							return errStarDimensionCap
						}
						return errorf(adbc.StatusIO, "streamed join dimension exceeds admitted row bound")
					}
					// Spill this dimension: move its retained rows to partitions.
					var err error
					if spill, err = e.newJoinSpill(d); err != nil {
						return err
					}
					held := dim.rows
					if err := held.eachKey(func(k starKey, head int32) error {
						key := k.text()
						for r := head; r >= 0; r = held.next[r] {
							if err := spill.write(key, held.rowMap(int(r))); err != nil {
								return err
							}
						}
						return nil
					}); err != nil {
						return err
					}
					dim.rows = nil
					observed -= retained[d]
					retained[d] = 0
					if k, ok := starRowKey(row, dim.dimCols); ok {
						if err := spill.write(k, shape.compactDimensionRow(row, fresh)); err != nil {
							return err
						}
					}
					continue
				}
				if err := cancelled(ctx); err != nil {
					return err
				}
				dim.rows.add(row, dim.dimCols, shape.outNeed)
			}
			return nil
		}
		if d == outerLeaf {
			buffered, request, err := e.readOuterLeafDemand(ctx, shape, jp, dim, params)
			if err != nil {
				return true, err
			}
			if request != nil {
				err = e.scanPages(ctx, *request, params, keep)
				if err == errStarDimensionCap {
					return false, nil
				}
				if err != nil {
					return true, err
				}
				recordOuterLeafAdmission(ctx, outerLeafBuildRead)
				facts, factFirst, outerLeafApplied, factKeyed = buffered, true, true, 1
				if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
					m.outerLeafDemands.Add(1)
					m.outerLeafFactRows.Add(int64(len(facts)))
					m.outerLeafCandidateRows.Add(int64(branchRows[d]))
				}
				continue
			}
		}
		var err error
		if dim.branch != nil {
			// The branch's own eager join, over just its tables and conditions.
			need := map[string]bool{}
			for c := range shape.need {
				for _, i := range dim.branchItems {
					if strings.HasPrefix(c, jp.items[i].prefix) {
						need[c] = true
					}
				}
			}
			// A large branch is itself a snowflake: its largest table streams
			// through the parallel readers and its children are dimensions
			// (orders⋈customer in TPC-H Q3/Q5/Q7/Q8, which Flex must otherwise
			// read whole and serially). Small branches keep the eager join.
			if prepared == nil {
				rows, streamed, branchErr := e.snowflakeJoinRows(ctx, dim.branch, need, params)
				if err = branchErr; err == nil && !streamed {
					rows, err = e.runJoin(ctx, dim.branch, need, params)
				}
				if err == nil {
					err = keep(rows)
				}
			} else {
				var streamed bool
				streamed, err = e.streamJoinPages(ctx, dim.branch, need, nil, params, false, keep)
				if err == nil && !streamed {
					var rows []map[string]Value
					rows, err = e.runJoin(ctx, dim.branch, need, params)
					if err == nil {
						err = keep(rows)
					}
				}
			}
		} else {
			// The parallel reader's chunks arrive as column stores (copies of
			// transient rows): appended whole while under the cap, row by row
			// through keep, with its spill and cap handling, otherwise.
			keepStore := func(st *colStore) error {
				if prepared != nil && shape.snowflake && branchRows[d]+st.n > arrowFilterKeys {
					return errStarDimensionCap
				}
				if spill != nil || observed+st.n > shape.dimensionCap() {
					rows := make([]map[string]Value, 0, min(st.n, starOutputPage))
					for r := range st.n {
						rows = append(rows, st.rowMap(r))
						if len(rows) == starOutputPage || r == st.n-1 {
							if err := keep(rows); err != nil {
								return err
							}
							rows = rows[:0]
						}
					}
					return nil
				}
				branchRows[d] += st.n
				observed += st.n
				retained[d] += st.n
				return dim.rows.addStore(st, dim.dimCols, shape.outNeed, func(r int) error {
					if r%starOutputPage == 0 {
						return cancelled(ctx)
					}
					return nil
				})
			}
			projected, projectErr := e.scanProjectedSnowflakeKeyCounts(ctx, shape, jp.items[dim.item], dim, keepStore)
			var parallel bool
			if projected || projectErr != nil {
				err = projectErr
			} else if parallel, err = e.scanParallelDimension(ctx, shape, jp, dim.item, params, keepStore); !parallel {
				var columnar bool
				columnar, err = e.scanArrowJoinDimension(ctx, shape, jp.items[dim.item], dim.item, params, keepStore)
				if !columnar && err == nil {
					err = scanItem(dim.item, keep)
				}
			} else if err == errStarDimensionCap && spill == nil && spillable {
				// The parallel reader holds a whole dimension before keep sees it
				// and stopped at the cap: read it again a page at a time, spilling.
				dim.rows = newStarDimRows()
				observed -= retained[d]
				retained[d], branchRows[d] = 0, 0
				err = scanItem(dim.item, keep)
			} else {
				shape.parallelDimensions++
			}
		}
		if err != nil {
			if err == errStarDimensionCap {
				if prepared != nil && shape.snowflake {
					if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
						m.preparedSnowflakeCapHits.Add(1)
					}
				}
				e.diagnostics.setPhase("serial_aggregate")
				e.diagnostics.setPlan(map[string]any{"kind": "eager_join_fallback", "reason": "filtered_dimension_cap", "snowflake": shape.snowflake})
				return false, nil
			}
			return true, err
		}
		if checkPair && pos == len(firstPair)-1 && spill == nil &&
			disjointJoinFactKeys(shape.dims[firstPair[0]].rows, dim.rows) {
			if err := snapshotOf(ctx).pin.valid(ctx); err != nil {
				return true, err
			}
			if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
				metrics.emptyFactKeyIntersections.Add(1)
			}
			marker["empty_fact_key_intersection"], marker["prepared_dimensions"] = true, len(firstPair)
			e.diagnostics.setPlan(marker)
			return true, nil
		}
	}
	var spillDimRows []int64
	if spill != nil {
		var err error
		if spillDimRows, err = spill.close(); err != nil {
			return true, err
		}
		// Each partition is joined with the other dimensions in memory.
		if slices.Max(spillDimRows)+int64(observed) > int64(shape.dimensionCap()) {
			e.diagnostics.setPhase("serial_aggregate")
			e.diagnostics.setPlan(map[string]any{"kind": "eager_join_fallback", "reason": "spilled_partition_cap", "snowflake": shape.snowflake})
			return false, nil
		}
		for _, n := range spillDimRows {
			joinSpillStats.dimRows.Add(n)
		}
	}
	crossDropped, err := reduceSnowflakeCrossKeys(ctx, shape)
	if err != nil {
		return true, err
	}
	if spill == nil && !factFirst && prepared == nil {
		filters, err := e.preparedSnowflakeRanges(ctx, shape, jp.items[shape.fact].view())
		if err != nil {
			return true, err
		}
		shape.rangeDemands += len(filters)
		shape.filters[shape.fact] = append(shape.filters[shape.fact], filters...)
	}
	if metrics, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); metrics != nil {
		metrics.snowflakeRangeDemands.Add(int64(shape.rangeDemands))
	}
	if shape.snowflake {
		e.diagnostics.setPhase(kind)
		plan := map[string]any{"kind": kind, "fact": shape.fact, "dimension_rows": branchRows, "cross_key_dropped": crossDropped, "sideways_filters": sideways,
			"dimension_cap": shape.dimensionCap(), "residual": shape.residual != nil, "output_page_rows": starOutputPage,
			"range_demands":       shape.rangeDemands,
			"parallel_dimensions": shape.parallelDimensions, "outer_dimensions": shape.outerCount()}
		if spill != nil {
			plan["spilled_dimension"], plan["spill_partitions"] = spill.dim, len(spillDimRows)
		}
		if shape.factPrefetch != nil {
			plan["fact_prefetch_after_dimensions"] = shape.factPrefetch.after
		}
		if factFirst {
			plan["fact_first_rows"], plan["fact_keyed_dimensions"] = len(facts), factKeyed
		}
		if outerLeafApplied {
			plan["outer_leaf_demand"] = true
		}
		if sink != nil {
			plan["transient_rows"] = true
		}
		e.diagnostics.setPlan(plan)
	} else if factFirst {
		plan := map[string]any{"kind": kind, "fact": shape.fact, "dimension_count": len(shape.dims), "dimension_rows": branchRows,
			"fact_first_rows": len(facts), "fact_keyed_dimensions": factKeyed, "output_page_rows": starOutputPage}
		if sink != nil {
			plan["transient_rows"] = true
		}
		e.diagnostics.setPlan(plan)
	}
	originalFact := andAll(shape.filters[shape.fact])
	// A fact read first is probed as it was read; a spilled join reads it
	// again by partition (joinSpilledFacts).
	if !factFirst || spill != nil {
		fact := jp.items[shape.fact].view()
		e.enableStarRangeDemand(ctx, fact, shape.dims)
		demand, err := starFactDimensionDemand(ctx, fact, shape.dims, e.demandTermLimit())
		if err != nil {
			return true, err
		}
		if demand != nil {
			shape.filters[shape.fact] = append(shape.filters[shape.fact], demand)
		}
	}

	if prepared != nil {
		return prepared(shape, originalFact)
	}
	if spill == nil && !factFirst {
		ctx = e.arrowFactFilters(ctx, shape, jp.items[shape.fact].view())
		if handled, err := e.scanParallelStarFacts(ctx, shape, jp, params, visit); handled {
			return true, err
		}
	}
	var pending error
	out := make([]map[string]Value, 0, starOutputPage)
	// A sink sees the rows visit's pages would hold, one at a time. Its
	// first error (sinkErr) takes effect where visit's would: at the end of
	// the starOutputPage rows it falls in (sunk counts them). The rest of
	// that page is still probed, so their errors still come first.
	var sinkErr error
	sunk := 0
	flush := func() {
		if len(out) > 0 && pending == nil {
			pending = visit(out)
		}
		out = make([]map[string]Value, 0, starOutputPage)
		if sunk > 0 && pending == nil {
			pending = sinkErr
		}
		sunk = 0
	}
	var env *evalEnv
	if shape.residual != nil {
		env = shape.newEnv()
	}
	// A transient consumer's rows are row with the dimension rows selected
	// (outerMiss for none), written into one scratch map.
	var scratch starScratch
	selected := make([]int32, len(shape.dims))
	emitSink := func(row map[string]Value) error {
		if env != nil {
			if ok, err := starResidualPasses(env, shape.residual, row); err != nil || !ok {
				return err
			}
		}
		if sinkErr == nil {
			sinkErr = sink(row)
		}
		if sunk++; sunk == starOutputPage {
			pending, sunk = sinkErr, 0
		}
		return nil
	}
	// probe joins row with dims d…; merged says row is a fresh map (some
	// dimension was merged into a copy), not the scanned fact row itself.
	var probe func(int, map[string]Value, bool) error
	probe = func(d int, row map[string]Value, merged bool) error {
		if err := cancelled(ctx); err != nil {
			return err
		}
		if pending != nil {
			return nil
		}
		if d == len(shape.dims) && sink != nil {
			return emitSink(scratch.fillMap(row, shape.dims, selected))
		}
		if d == len(shape.dims) {
			if !merged {
				// Only outer dimensions, none matched: emit a copy, as a merge would.
				row = maps.Clone(row)
			}
			if env != nil {
				if ok, err := starResidualPasses(env, shape.residual, row); err != nil || !ok {
					return err
				}
			}
			out = append(out, row)
			if len(out) == starOutputPage {
				flush()
			}
			return nil
		}
		dim := &shape.dims[d]
		head := dim.rows.lookup(row, dim.factCols)
		if head < 0 && dim.outer {
			// NULL-extended: the row goes on without the dimension's columns.
			selected[d] = outerMiss
			return probe(d+1, row, merged)
		}
		for r := head; r >= 0; r = dim.rows.next[r] {
			if sink != nil {
				selected[d] = r
				if err := probe(d+1, row, true); err != nil {
					return err
				}
				continue
			}
			if err := probe(d+1, mergeDimRow(row, dim.rows, int(r)), true); err != nil {
				return err
			}
		}
		return nil
	}
	switch {
	case spill == nil && factFirst:
		for _, r := range facts {
			if err = probe(0, r, false); err != nil {
				break
			}
		}
	case spill == nil:
		if arrowReadOptimizationEnabled("REDIS_ARROW_COLUMNAR_PROBE") {
			var handled, boundCross bool
			handled, err = e.scanArrowJoinColumns(ctx, shape, jp.items[shape.fact], shape.fact, params, true, func(page *colStore) error {
				if !boundCross {
					boundCross = true
					if err := shape.bindSnowflakeCrossProbe(ctx); err != nil {
						return err
					}
				}
				names := make([]string, len(page.cols))
				for i := range names {
					names[i] = page.cols[i].name
				}
				scratch.layout(names, shape.dims)
				return probeArrowJoinColumns(ctx, shape, page, selected, func(page *colStore, row int) error {
					joined := scratch.fillStore(page, row, selected)
					if sink != nil {
						return emitSink(joined)
					}
					if env != nil {
						if ok, err := starResidualPasses(env, shape.residual, joined); err != nil || !ok {
							return err
						}
					}
					out = append(out, maps.Clone(joined))
					if len(out) == starOutputPage {
						flush()
					}
					return nil
				}, func() bool { return pending != nil })
			})
			if handled || err != nil {
				break
			}
		}
		err = scanItem(shape.fact, func(rows []map[string]Value) error {
			for _, r := range rows {
				if err := probe(0, r, false); err != nil {
					return err
				}
			}
			return nil
		})
	default:
		// Never with an outer dimension (spillable).
		err = e.joinSpilledFacts(ctx, shape, spill, scanItem, func(d int, row map[string]Value) error { return probe(d, row, false) },
			func() bool { return pending != nil })
	}
	if err != nil {
		return true, err
	}
	flush()
	if err := cancelled(ctx); err != nil {
		return true, err
	}
	return true, pending
}

// residualEnvs is a streamed shape's evaluator factory (starShape.newEnv).
// Each evaluator has a copy of e with a statement cache of its own, as the
// parallel fact readers do: a residual's literal IN lists are built in that
// cache on first use (inLists, and each list's inSet and type checks), and
// parallel probing workers sharing one cache wrote it concurrently (TPC-DS
// Q48's fatal "concurrent map read and map write"; a long list could also
// lose rows to a half-built set). A residual is a guarded pure predicate
// (snowflakeGuardedPredicate: typed date offsets at most), so it reads
// nothing else of the cache: no subquery, WITH query, table, CASE or untyped
// literal operand. Call it on the goroutine that owns e: the copy reads e's
// fields.
func (e *executor) residualEnvs(ctx context.Context, types map[string]ColType, params []Value) func() *evalEnv {
	return func() *evalEnv {
		local := *e
		local.cache = newExecCache()
		return local.newEnv(ctx, types, params)
	}
}

// starResidualPasses evaluates a snowflake residual on a complete output row.
func starResidualPasses(env *evalEnv, residual Expr, row map[string]Value) (bool, error) {
	env.row = row
	v, err := env.eval(residual)
	env.row = nil
	if err != nil {
		return false, invalidArg(err)
	}
	ok, valid := truthy(v)
	return valid && ok, nil
}

// Pure local filters can run before an INNER join without side effects or
// expression errors. Keep casts, functions, subqueries and arithmetic eager.
func starPurePredicate(x Expr, types map[string]ColType) bool {
	switch v := x.(type) {
	case nil:
		return true
	case *Literal:
		return v.V.Null || v.V.T.Kind == KindBool
	case *IsNull:
		return !v.field && starPredicateValue(v.X, types)
	case *Unary:
		return v.Op == "NOT" && starPurePredicate(v.X, types)
	case *Binary:
		switch v.Op {
		case "AND", "OR":
			return starPurePredicate(v.L, types) && starPurePredicate(v.R, types)
		case "=", "!=", "<>", "<", "<=", ">", ">=":
			return starPredicateValue(v.L, types) && starPredicateValue(v.R, types)
		}
	}
	return false
}
func starPredicateValue(x Expr, types map[string]ColType) bool {
	switch v := x.(type) {
	case *ColumnRef:
		t, ok := types[v.Name]
		return ok && v.Outer == 0 && v.whole == nil && (starKeyType(t) || t.Kind == KindBool)
	case *Literal:
		return v.V.Null || starKeyType(v.V.T) || v.V.T.Kind == KindBool
	}
	return false
}

var errStarDimensionCap = errors.New("filtered streamed join dimension cap")

// errSnowflakeDateGuard stops a date guard's scan at its first unsafe date.
var errSnowflakeDateGuard = errors.New("streamed join date guard")

// snowflakeDateShiftFits reports whether days plus delta stays a date32.
func snowflakeDateShiftFits(days, delta int64) bool {
	if delta >= 0 {
		return days <= math.MaxInt32-delta
	}
	return days >= math.MinInt32-delta
}
