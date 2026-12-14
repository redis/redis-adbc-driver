// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"fmt"
	"os"
	"strings"
)

// Batched correlated scalar aggregates.
//
// A correlated scalar subquery runs once for each distinct set of outer
// values (subqueryRows memoizes each run). TPC-H Q20's
//
//	ps_availqty > (SELECT 0.5 * SUM(l_quantity) FROM lineitem
//	               WHERE l_partkey = ps_partkey AND l_suppkey = ps_suppkey AND …)
//
// ran 8,508 times at SF1, one indexed lookup each: about 50 ms apiece with
// Flex, 430 s in all. When the body aggregates one stored table and its only
// correlation is equalities between its columns and outer columns, a scalar
// probe answers many outer keys with one run of a grouped body
//
//	SELECT l_partkey, l_suppkey, 0.5 * SUM(l_quantity) FROM lineitem
//	WHERE … AND (l_partkey = v1 OR … OR l_partkey = v256)
//	GROUP BY l_partkey, l_suppkey
//
// and memoizes each outer key's row: its group's value or, for a key with no
// group, the body's value over no rows (SELECT 0.5 * SUM(l_quantity) FROM
// lineitem WHERE FALSE). Evaluation is unchanged. It reads the memo as
// before, and a key that no probe answered still runs its own body.
//
// The probe values are those of one probe column, an indexed inner column of
// an equality, so each batch is a Search union. They come from:
//   - the domain: an uncorrelated `outer IN (subquery)` conjunct of the same
//     residual bounds the outer column's values in every row the subquery is
//     evaluated for. Q20's partsupp rows qualify only for its 2,127 forest
//     parts, while a scanned page of 256 partsupp rows holds about three.
//     The whole domain is probed once, in batches on parallel workers;
//   - otherwise the page: the distinct values of a scanned page's rows that
//     pass the residual's other conjuncts.
//
// A group holds exactly the body's rows for its key. The batch's WHERE is the
// body's WHERE without the correlated equalities, and a disjunction that every
// row of each probed value satisfies, so every row with that key is read. For
// an inner join of stored relations, the disjunction also narrows the relevant
// input before the join. The
// equality columns are integers or dates, where grouping and `=` agree, and a
// key compares by eqKey as the semi-join does. The aggregates are those whose
// value does not depend on input order (COUNT, MIN, MAX, and SUM or AVG of
// integers or decimals), so a group gives the per-key run's value.

// scalarProbe is a correlated scalar subquery's batched plan.
type scalarProbe struct {
	// grouped is the body without its correlated equalities, grouped by
	// their inner columns: SELECT inner_1, …, inner_n, item … GROUP BY
	// inner_1, …, inner_n.
	grouped *selectPlan
	// empty is the body over no rows (WHERE FALSE): one row, the value for
	// an outer key no inner row matches.
	empty *selectPlan
	pairs []scalarProbePair
}

// scalarProbePair is one correlated equality `inner = outer` of the body.
type scalarProbePair struct {
	inner *ColumnRef
	outer string  // the outer column's name, an outerRef with up 0
	typ   ColType // the outer column's type
	col   columnMeta
	// probe is set when a union of the inner column's values is a Search
	// query (an indexed column with a plain field name).
	probe bool
}

// scalarProbeDomainMax bounds the domain values probed up front, as a large
// Flex fact's key demand is bounded (flexDemandTermsMax).
const scalarProbeDomainMax = flexDemandTermsMax

// scalarProbeGroupsMax bounds the groups one subquery's probes keep.
const scalarProbeGroupsMax = 1 << 20

// planScalarProbe sets sq.scalar when sq (planned and correlated) can run as
// a scalar probe: a scalar subquery with one aggregate item over stored
// tables, no GROUP BY, HAVING, ORDER BY, LIMIT, OFFSET, DISTINCT, window or
// volatile function, whose only outer references are the outer sides of
// top-level `inner = outer` conjuncts of its WHERE, on integer or date
// columns, at least one of them indexed.
func (e *executor) planScalarProbe(ctx context.Context, sq *Subquery) {
	sel, plan := sq.Select, sq.plan
	if !sq.correlated || sq.Kind != SubqueryScalar || sq.Width != 0 || sq.rowCompare || sq.semi != nil || plan == nil || plan.meta == nil ||
		sel.SetOp != nil || !plan.aggregate || len(sel.GroupBy) > 0 || len(sel.GroupingSets) > 0 || sel.Having != nil ||
		sel.Limit != nil || sel.LimitExpr != nil || sel.Offset != nil || sel.OffsetExpr != nil || len(sel.OrderBy) > 0 ||
		sel.Where == nil || plan.windowed() || len(sel.Windows) > 0 || sel.Qualify != nil || sel.Distinct || len(sel.DistinctOn) > 0 ||
		plan.distinct || plan.grouping != nil || len(plan.outerAggs) > 0 || plan.noRows || plan.recursive != nil ||
		len(sel.Items) != 1 || len(plan.items) != 1 || sel.Items[0].Star || len(sel.Values) > 0 || sel.FromFunc != nil {
		return
	}
	m := plan.meta
	if m.view != nil || m.lazy != nil || sel.From == nil || sel.FromSelect != nil || len(sel.FromGroup) > 0 {
		return
	}
	if m.join != nil {
		if !arrowReadOptimizationEnabled("REDIS_JOINED_SCALAR_PROBE") {
			return
		}
		for _, item := range m.join.items {
			if item.kind != "" && item.kind != "INNER" && item.kind != "CROSS" ||
				item.nullable || item.natural || len(item.using) != 0 || len(item.scopeRels) != 0 ||
				item.isolated || item.lateral != nil || item.base.isMem || item.base.view != nil ||
				item.base.lazy != nil || hasVolatile(item.on) || containsSubquery(item.on) {
				return
			}
		}
	} else if m.isMem || len(sel.Joins) != 0 {
		return
	}
	item := sel.Items[0].Expr
	if hasVolatile(sel.Where) || hasVolatile(item) || !orderFreeAggregates(item, m, e.paramTypes) {
		return
	}
	var pairs []scalarProbePair
	var rest []Expr
	for _, c := range conjuncts(sel.Where, nil) {
		if p, ok := scalarProbeEquality(c, m); ok {
			pairs = append(pairs, p)
			continue
		}
		rest = append(rest, c)
	}
	// Each pair holds one outer reference; any other (in the rest of the
	// WHERE, the item or a nested subquery) keeps the per-row path.
	if len(pairs) == 0 || sq.outerUses != len(pairs) || containsSubquery(andAll(rest)) {
		return
	}
	probe := false
	for _, p := range pairs {
		probe = probe || p.probe
	}
	for _, ref := range sq.outerRefs {
		if ref.up != 0 {
			return
		}
	}
	if !probe {
		return
	}
	from := e.scalarProbeBoundSource(ctx, sq, pairs, rest)
	gsel := &SelectStmt{With: sel.With, From: sel.From, FromAlias: sel.FromAlias, Joins: sel.Joins, Where: andAll(rest)}
	for _, p := range pairs {
		gsel.Items = append(gsel.Items, SelectItem{Expr: p.inner})
		gsel.GroupBy = append(gsel.GroupBy, p.inner)
	}
	gsel.Items = append(gsel.Items, sel.Items[0])
	esel := &SelectStmt{With: sel.With, From: sel.From, FromAlias: sel.FromAlias, Joins: sel.Joins,
		Where: &Literal{V: boolValue(false)}, Items: []SelectItem{sel.Items[0]}}
	// Plan them with no enclosing scopes: they read nothing from the outer row.
	savedScopes, savedSq := e.scopes, e.pendingSq
	e.scopes, e.pendingSq = nil, nil
	grouped, err := e.planSelectFrom(ctx, gsel, e.paramTypes, from)
	var empty *selectPlan
	if err == nil {
		empty, err = e.planSelectFrom(ctx, esel, e.paramTypes, from)
	}
	e.scopes, e.pendingSq = savedScopes, savedSq
	if err != nil || len(grouped.items) != len(pairs)+1 || len(empty.items) != 1 ||
		grouped.items[len(pairs)].typ != plan.items[0].typ || empty.items[0].typ != plan.items[0].typ {
		return
	}
	for i, p := range pairs {
		if !sameEqClass(grouped.items[i].typ, p.typ) {
			return
		}
	}
	sq.scalar = &scalarProbe{grouped: grouped, empty: empty, pairs: pairs}
	if from != nil {
		if m, _ := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); m != nil {
			m.scalarProbeBoundSources.Add(1)
		}
	}
}

const scalarProbeBoundSourceOption = "REDIS_SCALAR_PROBE_BOUND_SOURCE"

// Both derivatives use the physical relation resolved and checked for the
// original subquery under this statement's read pin.
func (e *executor) scalarProbeBoundSource(ctx context.Context, sq *Subquery, pairs []scalarProbePair, rest []Expr) *relation {
	if os.Getenv(scalarProbeBoundSourceOption) != "1" || e.planOnly || e.outer != nil ||
		e.dmlSnapshots != nil || e.liveSources != nil || e.arrowSearchTable != nil || len(pairs) != 1 || len(rest) != 0 {
		return nil
	}
	scope := snapshotOf(ctx)
	if scope == nil || scope.partition || e.store == nil || e.store.restrictedReader ||
		e.store.flexEnabled() || snapshotJoinValidationOf(ctx, e.store) != nil {
		return nil
	}
	sel, m := sq.Select, sq.plan.meta
	if len(sel.With) != 0 || sel.FromAlias != "" || sel.FromColumns != nil || sel.FromLateral ||
		sel.From.Catalog != "" || m.Name != sel.From.Name ||
		(sel.From.Schema != "" && sel.From.Schema != m.Schema) || m.SnapshotOverlay ||
		len(m.SnapshotSegments) != 0 || m.Adopted || m.Foreign || m.AppIndex || m.RekeyTo != "" ||
		containsSubquery(sel.Items[0].Expr) || !e.publishedJoinSource(ctx, m) {
		return nil
	}
	return &relation{meta: m, name: m.Name, schema: m.Schema}
}

// scalarProbeEquality reports whether c is `inner = outer` (either way
// round) with inner an integer or date column of m and outer a column of
// the enclosing query of the same equality class.
func scalarProbeEquality(c Expr, m *tableMeta) (scalarProbePair, bool) {
	b, ok := c.(*Binary)
	if !ok || b.Op != "=" {
		return scalarProbePair{}, false
	}
	inner, outer := b.L, b.R
	if l, ok := b.L.(*ColumnRef); ok && l.Outer == 1 {
		inner, outer = b.R, b.L
	}
	o, ok := outer.(*ColumnRef)
	if !ok || o.Outer != 1 {
		return scalarProbePair{}, false
	}
	in, ok := inner.(*ColumnRef)
	if !ok || in.Outer != 0 || in.whole != nil {
		return scalarProbePair{}, false
	}
	cm, ok := m.column(in.Name)
	if !ok || !(cm.Type.Kind.isInteger() || cm.Type.Kind == KindDate) || !sameEqClass(cm.Type, o.OuterType) {
		return scalarProbePair{}, false
	}
	// The joined output has synthetic columns without indexes. Use the
	// underlying column to decide whether to probe, retaining the qualified
	// reference for the GROUP BY and the exact predicate.
	if m.join != nil {
		for _, item := range m.join.items {
			if name, match := strings.CutPrefix(in.Name, item.prefix); match {
				if base, exists := item.base.column(name); exists {
					cm = base
					break
				}
			}
		}
	}
	return scalarProbePair{inner: in, outer: o.Name, typ: o.OuterType, col: cm, probe: cm.Indexed && simpleName(cm.field())}, true
}

// orderFreeAggregates reports whether item computes at least one aggregate
// and only aggregates whose value does not depend on the order of their
// input rows, with no ORDER BY or WITHIN GROUP: COUNT; SUM or AVG of an
// integer or decimal (a float SUM rounds in input order); and MIN or MAX of
// a type whose equal values print alike. Of equal values MIN and MAX return
// the last read, as in Postgres, so they are refused for floats (-0 and 0),
// intervals ('1 day' and '24 hours'), CHAR (trailing blanks), uuid (case),
// timestamps and decimal expressions (1.0 and 1.00). A decimal column with
// a declared precision holds every value at its scale.
func orderFreeAggregates(item Expr, m *tableMeta, params []ColType) bool {
	ok, found := true, false
	types := m.types()
	walkExpr(item, func(x Expr) {
		switch f := x.(type) {
		case *Subquery, *WindowFunc:
			ok = false
		case *Func:
			if !aggregateFuncs[f.Name] {
				return
			}
			found = true
			if len(f.OrderBy) > 0 || f.WithinGroup {
				ok = false
				return
			}
			switch f.Name {
			case "COUNT":
			case "MIN", "MAX":
				if len(f.Args) != 1 {
					ok = false
					return
				}
				t, err := inferType(f.Args[0], types, params)
				_, column := f.Args[0].(*ColumnRef)
				if err != nil || t.Alias != "" || !(t.Kind.isInteger() || t.Kind == KindBool || t.Kind == KindDate ||
					t.Kind == KindString && !t.isChar() || t.Kind == KindDecimal && column && t.Precision > 0) {
					ok = false
				}
			case "SUM", "AVG":
				if len(f.Args) != 1 {
					ok = false
					return
				}
				t, err := inferType(f.Args[0], types, params)
				if err != nil || !(t.Kind.isInteger() || t.Kind == KindDecimal) {
					ok = false
				}
			default:
				ok = false
			}
		}
	})
	return ok && found
}

// scalarProbeSite is a scalar probe in a scan's residual.
type scalarProbeSite struct {
	sq *Subquery
	// prefilter is the residual's conjuncts that read no correlated
	// subquery: only rows it holds for are probed.
	prefilter Expr
	// domains are the uncorrelated `outer IN (subquery)` conjuncts of the
	// residual, by pair.
	domains map[int]*Subquery
}

// scalarProbeSites returns the scalar probes of a scan's residual (walkExpr
// does not enter subquery bodies).
func scalarProbeSites(residual Expr) []*scalarProbeSite {
	if residual == nil {
		return nil
	}
	var plain []Expr
	var subs []*Subquery
	seen := map[*Subquery]bool{}
	for _, c := range conjuncts(residual, nil) {
		correlated := false
		walkExpr(c, func(x Expr) {
			sq, ok := x.(*Subquery)
			if !ok || !sq.correlated {
				return
			}
			correlated = true
			if sq.scalar != nil && !seen[sq] {
				seen[sq] = true
				subs = append(subs, sq)
			}
		})
		if !correlated {
			plain = append(plain, c)
		}
	}
	var sites []*scalarProbeSite
	for _, sq := range subs {
		s := &scalarProbeSite{sq: sq, prefilter: andAll(plain), domains: map[int]*Subquery{}}
		for _, c := range plain {
			in, ok := c.(*Subquery)
			if !ok || in.Kind != SubqueryIn || in.Not || in.correlated || in.plan == nil || len(in.plan.items) != 1 {
				continue
			}
			ref, ok := in.X.(*ColumnRef)
			if !ok || ref.Outer != 0 {
				continue
			}
			for i, p := range sq.scalar.pairs {
				if p.probe && p.outer == ref.Name && s.domains[i] == nil {
					s.domains[i] = in
				}
			}
		}
		sites = append(sites, s)
	}
	return sites
}

// scalarProbeState is a scalar probe's state in one executor.
type scalarProbeState struct {
	// failed stops probing; the per-row path then reports results and
	// errors as without probes.
	failed bool
	// at is the probed pair, -1 until the first probe chooses it.
	at int
	// probed holds the eqKeys of the probed values of pair at, groups the
	// item value of each probed group by key tuple.
	probed map[string]bool
	groups map[string]Value
	// empty is the body's rows over no input, once run.
	empty      [][]Value
	emptyReady bool
	domainDone bool
}

func (e *executor) scalarProbeState(sq *Subquery) *scalarProbeState {
	e.ensureCache()
	if e.cache.scalarProbes == nil {
		e.cache.scalarProbes = map[*Subquery]*scalarProbeState{}
	}
	st := e.cache.scalarProbes[sq]
	if st == nil {
		st = &scalarProbeState{at: -1, probed: map[string]bool{}, groups: map[string]Value{}}
		e.cache.scalarProbes[sq] = st
	}
	return st
}

// scalarProbePending is an outer key of a page with no memoized rows.
type scalarProbePending struct {
	memoKey, tuple string
	values         []Value // by pair
	null           bool    // an outer value is NULL: no inner row matches
}

// probeScalar memoizes the subquery rows of the page's outer keys that pass
// site's prefilter (see above). env evaluates the residual; its row is not
// changed.
func (e *executor) probeScalar(ctx context.Context, site *scalarProbeSite, rows []map[string]Value, env *evalEnv) {
	sq := site.sq
	sp := sq.scalar
	st := e.scalarProbeState(sq)
	if st.failed || len(rows) == 0 {
		return
	}
	memo := e.cache.memo[sq]
	if memo == nil {
		memo = map[string][][]Value{}
		e.cache.memo[sq] = memo
	}
	pe := *env
	var pending []scalarProbePending
	seen := map[string]bool{}
	for _, row := range rows {
		key, err := subqueryMemoKey(sq, func(ref outerRef) (Value, error) { return rowValue(row, env.types, ref.name) })
		if err != nil {
			st.failed = true
			return
		}
		if _, ok := memo[key]; ok || seen[key] {
			continue
		}
		if site.prefilter != nil {
			pe.row = row
			v, err := pe.eval(site.prefilter)
			if b, valid := truthy(v); err != nil || !valid || !b {
				continue // not evaluated for this row, or the evaluation reports it
			}
		}
		seen[key] = true
		p := scalarProbePending{memoKey: key, values: make([]Value, len(sp.pairs))}
		var buf []byte
		for i, pr := range sp.pairs {
			v, err := rowValue(row, env.types, pr.outer)
			if err != nil {
				st.failed = true
				return
			}
			if v.Null {
				p.null = true
				break
			}
			k, ok := semiKey(v, pr.typ)
			if !ok {
				st.failed = true
				return
			}
			buf = appendKey(buf, k)
			p.values[i] = v
		}
		p.tuple = string(buf)
		pending = append(pending, p)
	}
	if len(pending) == 0 {
		return
	}
	if st.at < 0 {
		st.at = e.chooseScalarProbe(ctx, site, st, pending, env)
		if st.failed || st.at < 0 {
			st.failed = true
			return
		}
	}
	pr := sp.pairs[st.at]
	var values []Value
	fresh := map[string]bool{}
	for _, p := range pending {
		if p.null {
			continue
		}
		v := p.values[st.at]
		k, _ := semiKey(v, pr.typ)
		if !st.probed[k] && !fresh[k] {
			fresh[k] = true
			values = append(values, v)
		}
	}
	if len(values) > 0 && !e.probeScalarValues(ctx, sq, st, values) {
		return
	}
	needEmpty := false
	for _, p := range pending {
		if p.null {
			needEmpty = true
			continue
		}
		if _, ok := st.groups[p.tuple]; !ok {
			needEmpty = true
		}
	}
	if needEmpty && !st.emptyReady {
		rows, err := e.isolatedChild().runSelect(ctx, sp.empty, e.params)
		if err != nil || len(rows) != 1 || len(rows[0]) != 1 {
			st.failed = true
			return
		}
		st.empty, st.emptyReady = rows, true
	}
	for _, p := range pending {
		if p.null {
			memo[p.memoKey] = st.empty
			continue
		}
		k, _ := semiKey(p.values[st.at], pr.typ)
		if !st.probed[k] {
			continue
		}
		if v, ok := st.groups[p.tuple]; ok {
			memo[p.memoKey] = [][]Value{{v}}
		} else {
			memo[p.memoKey] = st.empty
		}
	}
}

// chooseScalarProbe picks the probed pair: one with a domain, which it then
// probes whole, else the one with the most distinct values in pending (the
// first on a tie). A probe reads every inner row whose column matches one of
// its values, for all the other pairs' values too, so the column that best
// tells the page's keys apart reads about the page's own groups. A
// low-cardinality column would need fewer terms but could read most of the
// inner table for one page.
func (e *executor) chooseScalarProbe(ctx context.Context, site *scalarProbeSite, st *scalarProbeState, pending []scalarProbePending, env *evalEnv) int {
	sp := site.sq.scalar
	for i := range sp.pairs {
		dsq := site.domains[i]
		if dsq == nil {
			continue
		}
		rows, err := e.subqueryRows(ctx, dsq, env)
		if err != nil {
			continue // the evaluation reports it
		}
		var values []Value
		seen := map[string]bool{}
		usable := true
		for _, r := range rows {
			if len(r) != 1 {
				usable = false
				break
			}
			if r[0].Null {
				continue
			}
			k, ok := semiKey(r[0], sp.pairs[i].typ)
			if !ok {
				usable = false
				break
			}
			if !seen[k] {
				seen[k] = true
				values = append(values, r[0])
			}
		}
		if !usable || len(values) == 0 || len(values) > scalarProbeDomainMax {
			continue
		}
		st.at = i
		if !e.probeScalarValues(ctx, site.sq, st, values) {
			return -1
		}
		st.domainDone = true
		return i
	}
	best, bestN := -1, 0
	for i, pr := range sp.pairs {
		if !pr.probe {
			continue
		}
		distinct := map[string]bool{}
		for _, p := range pending {
			if !p.null {
				k, _ := semiKey(p.values[i], pr.typ)
				distinct[k] = true
			}
		}
		if best < 0 || len(distinct) > bestN {
			best, bestN = i, len(distinct)
		}
	}
	return best
}

// probeScalarValues reads the groups of values of the probed pair, in
// batches of at most semiProbeKeys, on parallel workers when the budget
// allows. It reports false, and stops probing, if a batch fails or a value
// cannot be probed exactly.
func (e *executor) probeScalarValues(ctx context.Context, sq *Subquery, st *scalarProbeState, values []Value) bool {
	sp := sq.scalar
	pr := sp.pairs[st.at]
	probeExpr := sp.grouped.items[st.at].expr
	var batches []*semiProbeBatch
	var chunks [][]Value
	for start := 0; start < len(values); start += semiProbeKeys {
		chunk := values[start:min(start+semiProbeKeys, len(values))]
		if pr.col.Type.Kind.isInteger() {
			// Search compares numbers as doubles; the per-row path remains
			// authoritative outside the exact range.
			for _, v := range chunk {
				if cv, err := coerceIn(v, pr.col.Type, e.zone()); err != nil || cv.Null || cv.I > exactDoubleLimit || cv.I < -exactDoubleLimit {
					st.failed = true
					return false
				}
			}
		}
		if q, ok := unionQuery(pr.col, chunk, e.zone()); !ok || q == "" {
			st.failed = true
			return false
		}
		var cond Expr
		for _, v := range chunk {
			eq := &Binary{Op: "=", L: probeExpr, R: &Literal{V: v}}
			if cond == nil {
				cond = eq
			} else {
				cond = &Binary{Op: "OR", L: cond, R: eq}
			}
		}
		plan := *sp.grouped
		sel := *plan.sel
		sel.Where = andAll([]Expr{sel.Where, cond})
		plan.sel = &sel
		if source := plan.meta.join; source != nil {
			// Recompute the input predicates on a private copy. Parallel
			// batches share their original plan and its immutable metadata.
			joined := *source
			joined.items = make([]*joinItem, len(source.items))
			for i, item := range source.items {
				clone := *item
				joined.items[i] = &clone
			}
			joined.planPushdown(sel.Where)
			meta := *plan.meta
			meta.join = &joined
			plan.meta = &meta
		}
		batches = append(batches, &semiProbeBatch{plan: &plan})
		chunks = append(chunks, chunk)
	}
	e.runSemiProbes(ctx, batches, &subqueryStats.scalarProbes)
	n := len(sp.pairs)
	for b, batch := range batches {
		if !batch.ran || batch.err != nil {
			st.failed = true
			return false
		}
		for _, row := range batch.rows {
			if len(row) != n+1 {
				st.failed = true
				return false
			}
			var buf []byte
			null := false
			for i := 0; i < n; i++ {
				if row[i].Null {
					null = true
					break
				}
				k, ok := semiKey(row[i], sp.pairs[i].typ)
				if !ok {
					st.failed = true
					return false
				}
				buf = appendKey(buf, k)
			}
			if null {
				continue // `inner = outer` never holds for a NULL inner value
			}
			if _, dup := st.groups[string(buf)]; dup || len(st.groups) >= scalarProbeGroupsMax {
				st.failed = true
				return false
			}
			st.groups[string(buf)] = row[n]
		}
		for _, v := range chunks[b] {
			k, _ := semiKey(v, pr.typ)
			st.probed[k] = true
		}
	}
	return true
}

// rowValue is the value of column name in row, NULL if row lacks it.
func rowValue(row map[string]Value, types map[string]ColType, name string) (Value, error) {
	if v, ok := row[name]; ok {
		return v, nil
	}
	if t, ok := types[name]; ok {
		return nullValue(t), nil
	}
	return Value{}, fmt.Errorf("unknown outer column %q", name)
}
