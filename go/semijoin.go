// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

// Hash sets for IN subqueries, and semi-joins for correlated subqueries.
//
//   - `x IN (SELECT …)` probes a hash set of the subquery's values instead of
//     comparing x with every value. The set gives exactly the answer of
//     comparing one by one with compareValues, including SQL's NULL rules and
//     cross-type equality (1 = 1.0 = 1.00); values and type pairs the hash
//     can't answer exactly are compared one by one.
//   - A correlated EXISTS / IN subquery whose only outer references are
//     top-level `inner = outer` conjuncts of its WHERE can run once as a
//     semi-join: without those conjuncts, projecting their inner sides (and,
//     for IN, its value), grouped by those keys in a hash table that each
//     outer row probes. NOT EXISTS and NOT IN are the negation and [NOT] IN's
//     own logic over the matching group. An EXISTS body may also compare
//     inner columns with outer columns of the same class (`l2.l_suppkey <>
//     l1.l_suppkey`, TPC-H Q21): its group keeps those inner values, and
//     some row of the group must make every such comparison TRUE. A small
//     inner side is read up front (and can then filter the outer table in
//     its index); a large one is probed a page of outer rows at a time, or
//     read once running per outer row has cost about as much, so that a few
//     outer rows don't pay for reading all of it. A body that joins tables
//     (TPC-DS Q35's fact and date_dim) is never probed: it is read up front
//     when estimated small, or once its per-row runs have taken about as long
//     as reading it is estimated to. Anything else (other correlation,
//     aggregates, LIMIT, keys of different types, …) runs per outer row,
//     memoised.

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// subqueryStats counts subquery work; tests read it to tell which path a
// query took.
var subqueryStats struct {
	runs      atomic.Int64 // subquery bodies run by subqueryRows
	semiJoins atomic.Int64 // semi-join bodies run
	inSets    atomic.Int64 // IN hash sets built
	inLists   atomic.Int64 // rows answered by a literal IN list's hash set
	// parallelProbes counts probe pages whose batches ran on concurrent
	// workers (runSemiProbes).
	parallelProbes atomic.Int64
	// costBuilds counts inner sides built once by wholeBuildByCost.
	costBuilds atomic.Int64
	// scalarProbes counts grouped bodies run by scalar probes
	// (scalar_probe.go).
	scalarProbes atomic.Int64
	// sharedSemiJoins counts semi-join bodies built from a sibling's scan
	// (semijoin_shared.go); semiJoins counts them too.
	sharedSemiJoins atomic.Int64
	// flexParallelReads counts whole reads of a Flex table visited from
	// parallel row-ID ranges (visitFlexParallelRows).
	flexParallelReads atomic.Int64
	// keyedSemiJoins counts semi-join bodies whose outer keys' groups a Flex
	// keyed build read (semijoin_flex_keyed.go); semiJoins counts them too.
	keyedSemiJoins atomic.Int64
}

// ---- equality keys ----

// eqClass groups the kinds that compareValues compares in one way.
type eqClass uint8

const (
	clsNone        eqClass = iota // no key: a kind not listed here
	clsNum                        // integers and decimals, compared exactly
	clsBool                       // compared with integers and decimals as 0/1
	clsFloat                      // floats (NaNs are equal)
	clsStr                        // strings and binary, compared bytewise
	clsInterval                   // compared by total length
	clsDate                       // compared by day
	clsTime                       // compared after converting units
	clsTimestamp                  // compared after converting units
	clsTimestampTZ                // compared after converting units; apart from TIMESTAMP (the session time zone)
	clsTimeTZ                     // compared by time and offset; apart from TIME (the session time zone)
	clsJSONB
	numClasses
)

func classOf(t ColType) eqClass {
	switch k := t.Kind; {
	case k == KindJSONB:
		return clsJSONB
	case k.isInteger() || k == KindDecimal:
		return clsNum
	case k == KindBool:
		return clsBool
	case k.isFloat():
		return clsFloat
	case k == KindString || k == KindBinary:
		return clsStr
	case k == KindInterval:
		return clsInterval
	case k == KindDate:
		return clsDate
	case k == KindTime:
		return clsTime
	case k == KindTimeTZ:
		return clsTimeTZ
	case k == KindTimestamp && t.TZ != "":
		return clsTimestampTZ
	case k == KindTimestamp:
		return clsTimestamp
	}
	return clsNone
}

// eqKey returns a non-NULL value's class and its key within the class: two
// values of a class compare equal exactly when their keys are equal
// (joinKey's normalization; integers, booleans and decimals share keys).
func eqKey(v Value) (eqClass, string) {
	c := classOf(v.T)
	if c == clsDate {
		return c, strconv.FormatInt(v.I, 10)
	}
	if c == clsNone {
		return c, ""
	}
	k, _ := joinKey(v)
	return c, k
}

// floatKey is the key of a number compared as a double (an integer or decimal
// compared with a float).
func floatKey(v Value) string {
	f, _ := v.asFloat()
	k, _ := joinKey(floatValue(typeFloat64, f))
	return k
}

// classTag is the prefix that keeps the keys of different classes apart in
// one map. Integers, decimals and booleans compare exactly with each other,
// so they share a tag.
var classTag = [numClasses]string{clsNum: "n", clsBool: "n", clsFloat: "f", clsStr: "s",
	clsInterval: "i", clsDate: "d", clsTime: "t", clsTimestamp: "p", clsTimestampTZ: "z", clsTimeTZ: "w"}

func exactNum(c eqClass) bool { return c == clsNum || c == clsBool }

// ---- IN hash sets ----

// inSetLinear is the size up to which an IN set compares values one by one
// rather than building a hash index.
const inSetLinear = 8

// inSet answers `x IN (values)` for the values in column col of rows, with
// the result of comparing x with each value by compareValues.
type inSet struct {
	rows [][]Value
	col  int
	// noIndex makes the set compare one by one (a result used only once).
	noIndex bool
	// zone is the session time zone values of different types compare in.
	zone tzZone

	built      bool
	sawNull    bool
	classes    uint16              // eqClass bits of the hashed values
	keys       map[string]struct{} // classTag + eqKey of each hashed value
	odd        []Value             // values without a key, compared one by one
	numAsFloat map[string]struct{} // floatKey of the clsNum values, on demand
	char       bool                // a value is CHAR: compare one by one
}

// eval applies [NOT] IN's three-valued logic: an empty set gives FALSE (TRUE
// for NOT IN) even for a NULL x; otherwise a NULL x, or no match when the set
// contains a NULL, gives NULL.
func (s *inSet) eval(x Value, not bool) Value {
	if len(s.rows) == 0 {
		return boolValue(not)
	}
	if x.Null {
		return nullValue(typeBool)
	}
	found, sawNull := s.contains(x)
	switch {
	case found:
		return boolValue(!not)
	case sawNull:
		return nullValue(typeBool)
	}
	return boolValue(not)
}

// linear compares x with every value.
func (s *inSet) linear(x Value) (found, sawNull bool) {
	for _, row := range s.rows {
		v := row[s.col]
		if v.Null {
			sawNull = true
			continue
		}
		if c, ok := compareIn(x, v, s.zone); ok && c == 0 {
			return true, sawNull
		}
	}
	return false, sawNull
}

func (s *inSet) build() {
	s.built = true
	s.keys = make(map[string]struct{}, len(s.rows))
	for _, row := range s.rows {
		v := row[s.col]
		if v.Null {
			s.sawNull = true
			continue
		}
		s.char = s.char || v.T.isChar()
		c, k := eqKey(v)
		if c == clsNone {
			s.odd = append(s.odd, v)
			continue
		}
		s.classes |= 1 << c
		s.keys[classTag[c]+k] = struct{}{}
	}
	subqueryStats.inSets.Add(1)
}

// contains reports whether x (not NULL) equals a value of the set, and
// whether the set contains a NULL.
func (s *inSet) contains(x Value) (found, sawNull bool) {
	if s.noIndex || len(s.rows) <= inSetLinear {
		return s.linear(x)
	}
	if !s.built {
		s.build()
	}
	cx, kx := eqKey(x)
	if cx == clsNone || s.char || x.T.isChar() {
		// CHAR values compare without trailing spaces (lengths.go).
		return s.linear(x)
	}
	slow := false
	for c := clsNum; c < numClasses; c++ {
		if s.classes&(1<<c) == 0 {
			continue
		}
		var key string
		switch {
		case exactNum(cx) && exactNum(c), cx == c:
			key = classTag[c] + kx
		case cx == clsNum && c == clsFloat:
			// An integer or decimal compared with a float: as doubles.
			key = classTag[c] + floatKey(x)
		case cx == clsFloat && c == clsNum:
			if s.numAsFloat == nil {
				s.numAsFloat = map[string]struct{}{}
				for _, row := range s.rows {
					if v := row[s.col]; !v.Null && classOf(v.T) == clsNum {
						s.numAsFloat[floatKey(v)] = struct{}{}
					}
				}
			}
			if _, ok := s.numAsFloat[kx]; ok {
				return true, s.sawNull
			}
			continue
		default:
			// Strings compared with other types are converted first, and
			// so are dates compared with timestamps: compare one by one.
			slow = true
			continue
		}
		if _, ok := s.keys[key]; ok {
			return true, s.sawNull
		}
	}
	if slow {
		return s.linear(x)
	}
	for _, v := range s.odd {
		if c, ok := compareIn(x, v, s.zone); ok && c == 0 {
			return true, s.sawNull
		}
	}
	return false, s.sawNull
}

// cachedInSet returns the hash set of an uncorrelated IN subquery's rows,
// built once per statement.
func (e *executor) cachedInSet(sq *Subquery, rows [][]Value) *inSet {
	if s, ok := e.cache.inSets[sq]; ok {
		return s
	}
	s := &inSet{rows: rows, zone: e.zone()}
	e.cache.inSets[sq] = s
	return s
}

// ---- semi-joins ----

// semiJoin is the decorrelated form of a correlated EXISTS / IN subquery.
type semiJoin struct {
	// plan is the subquery without its correlation conjuncts. Its first
	// len(outer) items are their inner sides; for IN, the subquery's value
	// (or values, for a row IN) follows; for EXISTS, the inner columns of
	// resid follow.
	plan *selectPlan
	// outer are the outer columns the keys are compared with, and types their
	// types. Keys and outer values must be of the same class (and time unit),
	// where comparing them never fails and equal keys mean equal values.
	outer []outerRef
	types []ColType
	// resid are an EXISTS body's other correlation conjuncts, each comparing
	// an inner column with an outer column (TPC-H Q21's `l2.l_suppkey <>
	// l1.l_suppkey`). They are evaluated on the rows of the outer row's group.
	resid []semiResidual
	// joined is set for a body that joins tables.
	joined bool
	// siblings are the decorrelated EXISTS / IN conjuncts of the WHERE
	// clause this one is a conjunct of, itself included (linkSemiSiblings).
	siblings []*Subquery
}

// semiResidual is a correlation conjunct `inner op outer` (or `outer op
// inner`) of a decorrelated EXISTS. Both sides are columns of the same class,
// so comparing them never fails; it is evaluated by binaryOp, as the per-row
// path evaluates it.
type semiResidual struct {
	op        string
	col       int // the inner column's item in plan
	outer     outerRef
	typ       ColType // the outer column's type
	innerLeft bool    // the inner column is the left operand
}

// semiResidualConjunct returns a conjunct's comparison of an inner column with
// an immediately enclosing query's column (not `=`, which is a key pair).
func semiResidualConjunct(c Expr) (op string, inner, outer *ColumnRef, innerLeft, ok bool) {
	b, isBinary := c.(*Binary)
	if !isBinary || b.nested || b.Op == "=" || !isComparison(b.Op) {
		return "", nil, nil, false, false
	}
	l, lok := b.L.(*ColumnRef)
	r, rok := b.R.(*ColumnRef)
	if !lok || !rok || l.whole != nil || r.whole != nil || l.outerAgg != nil || r.outerAgg != nil {
		return "", nil, nil, false, false
	}
	switch {
	case l.Outer == 0 && r.Outer == 1:
		return b.Op, l, r, true, true
	case l.Outer == 1 && r.Outer == 0:
		return b.Op, r, l, false, true
	}
	return "", nil, nil, false, false
}

// residualsHold reports whether every residual conjunct is TRUE for a kept
// inner row (its residual values, see keepResidualRow), given the outer
// values (NULL compares as NULL, never TRUE). ok is false when a comparison
// fails, which same-class columns never do; the per-row path then reports
// the original outcome.
func (sj *semiJoin) residualsHold(row []Value, outer []Value, z tzZone) (hold, ok bool) {
	for i, rc := range sj.resid {
		l, r := row[i], outer[i]
		if !rc.innerLeft {
			l, r = r, l
		}
		v, err := binaryOp(rc.op, l, r, z)
		if err != nil {
			return false, false
		}
		if b, valid := truthy(v); !valid || !b {
			return false, true
		}
	}
	return true, true
}

// keepResidualRow records an inner row in g, the group of a decorrelated
// EXISTS with residual conjuncts, as its residual values only (in resid
// order), and only if the rows kept so far don't already decide every outer
// row's check. Each residual compares two values of one class, which
// compare by their eqKey (sameEqClass), so a value whose key equals a kept
// one's answers every comparison as it does:
//   - A NULL residual value never compares TRUE: its row is dropped.
//   - One `<>` conjunct: two kept values with different keys decide it,
//     since an outer value equals at most one of them.
//   - One `<`, `<=`, `>` or `>=` conjunct: the least inner value decides
//     `inner < outer` and `inner <= outer`, the greatest the others.
//   - Otherwise each distinct tuple of values is kept once.
//
// Without this, the whole build of TPC-H Q21's `l2.l_suppkey <>
// l1.l_suppkey` kept all 6M lineitem rows. ok is false when two values fail
// to compare or hash, which values of one class never do.
func (sj *semiJoin) keepResidualRow(g *inSet, row []Value) (ok bool) {
	vals := make([]Value, len(sj.resid))
	for i, rc := range sj.resid {
		if row[rc.col].Null {
			return true
		}
		vals[i] = row[rc.col]
	}
	return sj.keepResidualVals(g, vals)
}

// keepResidualVals is keepResidualRow for a row's residual values, none of
// them NULL: a kept entry of another group of the same key (semiBuilder.merge)
// is added as its row would be.
func (sj *semiJoin) keepResidualVals(g *inSet, vals []Value) (ok bool) {
	if len(sj.resid) == 1 {
		v := vals[0]
		switch op, least := sj.resid[0].op, sj.resid[0].innerLeft; op {
		case "<>":
			c, k := eqKey(v)
			if c == clsNone {
				return false
			}
			for _, kept := range g.rows {
				if _, kk := eqKey(kept[0]); kk == k {
					return true
				}
			}
			if len(g.rows) < 2 {
				g.rows = append(g.rows, vals)
			}
			return true
		case "<", "<=", ">", ">=":
			if op == ">" || op == ">=" {
				least = !least
			}
			if len(g.rows) == 0 {
				g.rows = append(g.rows, vals)
				return true
			}
			c, ok := compareValues(v, g.rows[0][0])
			if !ok {
				return false
			}
			if least && c < 0 || !least && c > 0 {
				g.rows[0] = vals
			}
			return true
		}
	}
	var buf []byte
	for _, v := range vals {
		c, k := eqKey(v)
		if c == clsNone {
			return false
		}
		buf = appendKey(buf, k)
	}
	// keys is unused by an EXISTS group otherwise (it is not an IN set).
	if g.keys == nil {
		g.keys = map[string]struct{}{}
	}
	if _, dup := g.keys[string(buf)]; dup {
		return true
	}
	g.keys[string(buf)] = struct{}{}
	g.rows = append(g.rows, vals)
	return true
}

// residualOuter returns an outer row's values for the residual conjuncts; ok
// is false when a value is not of its planned class.
func (sj *semiJoin) residualOuter(lookup func(outerRef) (Value, error)) ([]Value, bool, error) {
	out := make([]Value, len(sj.resid))
	for i, rc := range sj.resid {
		v, err := lookup(rc.outer)
		if err != nil {
			return nil, false, err
		}
		if !v.Null && !sameEqClass(v.T, rc.typ) {
			return nil, false, nil
		}
		out[i] = v
	}
	return out, true, nil
}

// sameEqClass reports whether values of types a and b compare by their eqKey
// (and never fail to compare).
func sameEqClass(a, b ColType) bool {
	if a.isChar() || b.isChar() {
		return false // compared without trailing spaces (lengths.go)
	}
	ca, cb := classOf(a), classOf(b)
	if exactNum(ca) && exactNum(cb) {
		return true
	}
	if ca == clsNone || ca != cb {
		return false
	}
	return (ca != clsTime && ca != clsTimestamp && ca != clsTimestampTZ) || a.Unit == b.Unit
}

// semiKey returns the key of a non-NULL key value expected to be of type t;
// ok is false when the value is of another class.
func semiKey(v Value, t ColType) (string, bool) {
	if !sameEqClass(v.T, t) {
		return "", false
	}
	c, k := eqKey(v)
	return k, c != clsNone
}

// planSemiJoin plans sq (a planned, correlated subquery) as a semi-join when
// that gives the same result: every outer reference in its body is the outer
// side of a top-level `inner = outer` conjunct of its WHERE (for EXISTS, with
// at least one such conjunct, also of a top-level comparison of an inner
// column with an outer column of the same class), the body has no
// aggregates, GROUP BY, HAVING, window functions, OFFSET or (for IN) LIMIT,
// and the inner and outer sides of each conjunct are of the same class.
// EXISTS also requires a plain select list (columns, literals, *), which it
// doesn't need to evaluate. The body must read one table or in-memory
// relation (a CTE, a derived table or a computed view), whose size
// semiJoinState can tell, and call no volatile function.
func (e *executor) planSemiJoin(ctx context.Context, sq *Subquery) {
	sel, plan := sq.Select, sq.plan
	if !sq.correlated || (sq.Kind != SubqueryExists && sq.Kind != SubqueryIn) || sel.SetOp != nil || plan.meta == nil ||
		plan.aggregate || len(sel.GroupBy) > 0 || sel.Having != nil || sel.Offset != nil || sel.Where == nil ||
		plan.windowed() || len(sel.Windows) > 0 {
		return
	}
	if plan.meta.view != nil || plan.meta.lazy != nil {
		return
	}
	// A body that joins tables (TPC-DS Q10/Q35/Q69: a fact and date_dim) is
	// decorrelated the same way; it is never probed by key page, so it is
	// built once its per-row runs cost about as much (see semiJoinState).
	joined := len(sel.Joins) > 0 || plan.meta.join != nil
	// DISTINCT ON keeps one row per key after the correlation filter; the
	// semi-join body (which drops it) would see every row.
	if len(sel.DistinctOn) > 0 {
		return
	}
	// RANDOM() would be drawn once per inner row for all outer rows.
	if hasVolatile(sel.Where) {
		return
	}
	if sq.Kind == SubqueryIn {
		for _, it := range sel.Items {
			if hasVolatile(it.Expr) {
				return
			}
		}
	}
	if sel.Limit != nil && (sq.Kind == SubqueryIn || *sel.Limit < 1) {
		return
	}
	if sq.Kind == SubqueryExists {
		for _, it := range sel.Items {
			switch x := it.Expr.(type) {
			case *Literal, *Param:
			case *ColumnRef:
				if x.Outer > 0 {
					return
				}
			default:
				if !it.Star {
					return
				}
			}
		}
	}
	type pair struct {
		inner Expr
		outer *ColumnRef
	}
	type residual struct {
		op           string
		inner, outer *ColumnRef
		innerLeft    bool
	}
	var pairs []pair
	var resid []residual
	var rest []Expr
	for _, c := range conjuncts(sel.Where, nil) {
		if b, ok := c.(*Binary); ok && b.Op == "=" {
			if r, ok := b.R.(*ColumnRef); ok && r.Outer == 1 {
				pairs = append(pairs, pair{inner: b.L, outer: r})
				continue
			}
			if l, ok := b.L.(*ColumnRef); ok && l.Outer == 1 {
				pairs = append(pairs, pair{inner: b.R, outer: l})
				continue
			}
		}
		if sq.Kind == SubqueryExists {
			if op, inner, outer, innerLeft, ok := semiResidualConjunct(c); ok {
				resid = append(resid, residual{op: op, inner: inner, outer: outer, innerLeft: innerLeft})
				continue
			}
		}
		rest = append(rest, c)
	}
	// Each pair and residual holds one outer reference; any other (in the
	// inner sides, the other conjuncts, the select list, ORDER BY, JOIN … ON
	// or a nested subquery) keeps the per-row path.
	if len(pairs) == 0 || sq.outerUses != len(pairs)+len(resid) {
		return
	}
	dsel := &SelectStmt{With: sel.With, Joins: sel.Joins, From: sel.From, FromSelect: sel.FromSelect, FromGroup: sel.FromGroup,
		FromAlias: sel.FromAlias, Where: andAll(rest)}
	for _, p := range pairs {
		dsel.Items = append(dsel.Items, SelectItem{Expr: p.inner})
	}
	if sq.Kind == SubqueryIn {
		dsel.Items = append(dsel.Items, sel.Items...)
	}
	for _, rc := range resid {
		dsel.Items = append(dsel.Items, SelectItem{Expr: rc.inner})
	}
	// Plan it with no enclosing scopes: it reads nothing from the outer row.
	savedScopes, savedSq := e.scopes, e.pendingSq
	e.scopes, e.pendingSq = nil, nil
	dplan, err := e.planSelect(ctx, dsel, e.paramTypes)
	e.scopes, e.pendingSq = savedScopes, savedSq
	if err != nil || len(dplan.items) != len(dsel.Items) {
		return
	}
	sj := &semiJoin{plan: dplan, joined: joined}
	for i, p := range pairs {
		if !sameEqClass(dplan.items[i].typ, p.outer.OuterType) {
			return
		}
		sj.outer = append(sj.outer, outerRef{name: p.outer.Name})
		sj.types = append(sj.types, p.outer.OuterType)
	}
	for j, rc := range resid {
		col := len(pairs) + j
		if !sameEqClass(dplan.items[col].typ, rc.outer.OuterType) {
			return
		}
		sj.resid = append(sj.resid, semiResidual{op: rc.op, col: col, outer: outerRef{name: rc.outer.Name},
			typ: rc.outer.OuterType, innerLeft: rc.innerLeft})
	}
	sq.semi = sj
}

// semiJoinEagerRows is the size of inner side up to which a semi-join is
// built before the outer rows are read, so that its keys can also filter them
// in the index (see semiJoinTerm).
const semiJoinEagerRows = maxUnionTerms

// rowsPerRun is roughly how many rows a scan reads in the time one per-row
// run of a subquery takes: an index query round trip (~0.4–0.6 ms locally)
// against ~5 µs per row read in cursor pages.
const rowsPerRun = 100

// semiResult is a semi-join's state for one statement. Building it reads the
// whole inner side, which costs more than running the subquery for a few
// outer rows; so a large inner side is built only once the per-row runs have
// cost about as much, and until then the subquery runs per outer row.
type semiResult struct {
	projectedWitness   *semiWitnessSet
	projectedKeys      *segmentSemiKeys
	joinedKeys         map[int64]struct{}
	joinedKeysScope    *snapshotScope
	joinedKeysPin      *snapshotPin
	projectedErr       error
	projectedAttempted bool
	eager              bool // build before reading the outer rows (small or in memory)
	after              int  // otherwise, build after this many per-row runs
	built              bool
	// failed means the body failed to run or returned a key it can't hash;
	// the subquery then keeps running per outer row.
	failed bool
	rows   int // rows with no NULL key
	// groups maps the key tuple of each row to the rows with that key (for
	// IN, as the set of values; for EXISTS and a row IN, nil).
	groups map[string]*inSet
	// rowGroups are a row IN's groups, as sets of rows.
	rowGroups map[string]*rowSet
	// distinct holds the distinct values of each key, up to maxUnionTerms+1.
	distinct [][]Value
	// probed holds the keys whose complete inner groups a batched probe read
	// (see probeSemiJoin) while the whole inner side remains unbuilt.
	probed map[string]bool
	// probeFailed stops probing: the key column is not a safe index union,
	// a key can't be hashed or a probe failed. Per-row runs then report the
	// original query's results and errors.
	probeFailed bool
	// inner is the inner side's planning count (an upper bound of its rows)
	// when semiJoinState sized it, else 0.
	inner int64
	// costChecked is set once wholeBuildByCost has compared the strategies.
	costChecked bool
	// For a joined body, buildCost is the estimated cost of building it and
	// runTime the time its per-row runs have taken: it is built once
	// runTime reaches buildCost, so either strategy costs at most about
	// twice the better one.
	buildCost, runTime time.Duration
}

// semiProbeSubqueries returns the decorrelated EXISTS / IN subqueries directly
// in a scan's residual. Their outer keys are columns of the scanned row
// (walkExpr does not enter subquery bodies).
func semiProbeSubqueries(residual Expr) []*Subquery {
	var out []*Subquery
	walkExpr(residual, func(x Expr) {
		if sq, ok := x.(*Subquery); ok && sq.semi != nil {
			if _, row := sq.X.(*RowExpr); !row {
				out = append(out, sq)
			}
		}
	})
	return out
}

// semiRowKey is evalSemiJoin's key for an outer row: null when an outer value
// is NULL (`inner = NULL` is never true), !ok when a value can't be hashed.
func (sj *semiJoin) semiRowKey(lookup func(outerRef) (Value, error)) (key string, null, ok bool, err error) {
	var buf []byte
	for i, ref := range sj.outer {
		v, err := lookup(ref)
		if err != nil {
			return "", false, false, err
		}
		if v.Null {
			null = true
			continue
		}
		k, ok := semiKey(v, sj.types[i])
		if !ok {
			return "", false, false, nil
		}
		buf = appendKey(buf, k)
	}
	return string(buf), null, true, nil
}

// semiProbeKeys bounds one probe's key union. It was chosen when Search
// re-evaluated a union for each row-ID window (measured 0.41 ms/key at 250
// and 0.60 ms/key at 1,000 keys of four rows each). Since #631 a union of at
// least snapshotUnionCompleteTerms keys reads its candidates in one or two
// evaluations, whose cost is roughly linear in the key count; the bound now
// mainly keeps batches small enough to run on parallel workers.
const semiProbeKeys = 256

// semiProbePage is how many in-memory rows (a join's, see scanMem) one
// probeSemiJoin call reads the groups of; the batches stay bounded by
// semiProbeKeys.
const semiProbePage = 4096

// probeSemiJoin reads the complete inner groups of a page of outer rows, in
// batches of at most semiProbeKeys distinct first-key values. Each batch is
// the decorrelated body with `inner = v1 OR …`, a union on the indexed inner
// key column, so a large inner side is never scanned per outer row (TPC-H
// Q4) nor read whole for a selective outer side. Only keys of this page are
// recorded, so every recorded group is complete; rows the union returns for
// other keys are ignored. The outer residual still evaluates the subquery.
func (e *executor) probeSemiJoin(ctx context.Context, sq *Subquery, rows []map[string]Value, types map[string]ColType) {
	r := e.semiJoinState(ctx, sq)
	if r.built || r.failed || r.projectedErr != nil || r.eager || r.probeFailed || len(rows) == 0 {
		return
	}
	if len(rows) >= semiProbeKeys && e.buildProjectedJoinedSemiKeys(ctx, sq, r) {
		return
	}
	sj := sq.semi
	if len(sj.plan.items) == 0 || sj.plan.meta == nil || sj.plan.meta.isMem {
		r.probeFailed = true
		return
	}
	probeExpr := sj.plan.items[0].expr
	cm, ok := lookupColumn(sj.plan.meta, probeExpr)
	if !ok || !cm.Indexed || !simpleName(cm.field()) {
		r.probeFailed = true
		return
	}
	if e.tryFirstProjectedSemiKeys(ctx, sq, r, rows) {
		return
	}
	_, mirrored, err := e.keyTagMirror(ctx, sj.plan.meta, cm)
	if err != nil {
		r.probeFailed = true
		return
	}
	if r.probed == nil {
		r.probed = map[string]bool{}
	}
	if r.groups == nil {
		r.groups = map[string]*inSet{}
	}
	pendingFirst := map[string]string{} // outer key -> its first-key hash
	firstSeen := map[string]bool{}
	var firstValues []Value
	var firstKeys []string
	for _, row := range rows {
		key, null, ok, err := sj.semiRowKey(func(ref outerRef) (Value, error) {
			if v, ok := row[ref.name]; ok {
				return v, nil
			}
			if t, ok := types[ref.name]; ok {
				return nullValue(t), nil
			}
			return Value{}, fmt.Errorf("unknown outer column %q", ref.name)
		})
		if err != nil || !ok {
			r.probeFailed = true
			return
		}
		if null || r.probed[key] {
			continue
		}
		if _, seen := pendingFirst[key]; seen {
			continue
		}
		v := row[sj.outer[0].name]
		first, ok := semiKey(v, sj.types[0])
		if !ok {
			r.probeFailed = true
			return
		}
		// Do not introduce a new proof for integer Search equality outside
		// exact-double range, except a TAG key mirror's union of integer keys
		// (keyUnionQuery); the per-row path remains authoritative.
		if cm.Type.Kind.isInteger() {
			cv, err := coerceIn(v, cm.Type, e.zone())
			if err != nil || cv.Null || (cv.I > exactDoubleLimit || cv.I < -exactDoubleLimit) && (!mirrored || !v.T.Kind.isInteger()) {
				r.probeFailed = true
				return
			}
		}
		pendingFirst[key] = first
		if !firstSeen[first] {
			firstSeen[first] = true
			firstValues = append(firstValues, v)
			firstKeys = append(firstKeys, first)
		}
	}
	if !r.projectedAttempted && segmentSemiKeysetWorthwhile(r.inner, len(firstKeys)+len(r.probed)) &&
		e.buildProjectedSemiKeys(ctx, sq, r) {
		return
	}
	n := len(sj.outer)
	// IN and residual EXISTS evaluate the group's rows; plain EXISTS only
	// needs the key.
	keepRows := sq.Kind == SubqueryIn || len(sj.resid) > 0
	var batches []*semiProbeBatch
	for start := 0; start < len(firstValues); start += semiProbeKeys {
		end := min(start+semiProbeKeys, len(firstValues))
		chunk := firstValues[start:end]
		// The body's planner writes the same union from cond (orUnionTerms).
		if q, ok, exact, err := e.keyUnionQuery(ctx, sj.plan.meta, cm, chunk); err != nil || !ok || q == "" || mirrored && !exact {
			r.probeFailed = true
			return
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
		plan := *sj.plan
		sel := *plan.sel
		sel.Where = andAll([]Expr{sel.Where, cond})
		plan.sel = &sel
		batches = append(batches, &semiProbeBatch{plan: &plan, firstKeys: firstKeys[start:end]})
	}
	e.runSemiProbes(ctx, batches, &subqueryStats.semiJoins)
	if err := cancelled(ctx); err != nil {
		return // the evaluation itself reports cancellation
	}
	// Record the batches in order up to the first that failed (or did not
	// run because one failed), as running them one after another would.
	for _, b := range batches {
		if !b.ran || b.err != nil {
			r.probeFailed = true
			return
		}
		inChunk := make(map[string]bool, len(b.firstKeys))
		for _, k := range b.firstKeys {
			inChunk[k] = true
		}
		newly := map[string]bool{}
		for key, first := range pendingFirst {
			if inChunk[first] {
				newly[key] = true
			}
		}
		var buf []byte
	next:
		for _, row := range b.rows {
			buf = buf[:0]
			for i := 0; i < n; i++ {
				if row[i].Null {
					continue next
				}
				k, ok := semiKey(row[i], sj.types[i])
				if !ok {
					r.probeFailed = true
					return
				}
				buf = appendKey(buf, k)
			}
			if !newly[string(buf)] {
				continue
			}
			g, ok := r.groups[string(buf)]
			if keepRows {
				if !ok {
					g = &inSet{col: n, zone: e.zone()}
					r.groups[string(buf)] = g
				}
				if len(sj.resid) == 0 {
					g.rows = append(g.rows, row)
				} else if !sj.keepResidualRow(g, row) {
					r.probeFailed = true
					return
				}
			} else if !ok {
				r.groups[string(buf)] = nil
			}
		}
		for key := range newly {
			r.probed[key] = true
		}
	}
}

// semiProbeBatch is one probe of probeSemiJoin: the body with a key union,
// the first-key hashes of its keys and, once run, its rows or error.
type semiProbeBatch struct {
	plan      *selectPlan
	firstKeys []string
	rows      [][]Value
	err       error
	ran       bool
}

// runSemiProbes runs a page's probe batches, concurrently when the worker
// budget grants more than one worker: each probe waits on its own round
// trips (keyset Search pages and HASH fetches), so they overlap well. Each
// worker runs on its own isolated executor and cache (the statement's cache
// is not safe for concurrent writes) with no worker budget, so a probe nested
// in its body runs serially rather than waiting for tokens this one holds.
// Workers take batches in order and start none after a failure. They share
// the statement's context and never cancel a context of their own: a
// cancelled command context interrupts every socket of the execution
// (executionTransport.arm), which would break the per-row fallback.
func (e *executor) runSemiProbes(ctx context.Context, batches []*semiProbeBatch, runs *atomic.Int64) {
	var stop atomic.Bool
	run := func(ex *executor, b *semiProbeBatch) bool {
		if stop.Load() || cancelled(ctx) != nil {
			return false
		}
		runs.Add(1)
		b.rows, b.err = ex.runSelect(ctx, b.plan, e.params)
		b.ran = true
		if b.err != nil {
			stop.Store(true)
		}
		return b.err == nil
	}
	workers := 1
	if len(batches) > 1 && e.parallelProbes(ctx, batches[0].plan.meta) {
		grant, err := e.workerBudget.acquireBounded(ctx, e.queryWorkers, len(batches))
		if err != nil {
			return // cancelled: probeSemiJoin reports nothing, the evaluation does
		}
		defer e.workerBudget.release(grant)
		workers = grant
	}
	if workers < 2 {
		for _, b := range batches {
			if !run(e.isolatedChild(), b) {
				return
			}
		}
		return
	}
	subqueryStats.parallelProbes.Add(1)
	var next atomic.Int64
	var wg sync.WaitGroup
	// A worker's panic is raised again here once every worker has stopped,
	// as running the batches one after another would raise it.
	var panicOnce sync.Once
	var panicValue any
	for range workers {
		local := e.isolatedChild()
		local.cache = newExecCache()
		local.workerBudget = nil
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() {
				if p := recover(); p != nil {
					stop.Store(true)
					panicOnce.Do(func() { panicValue = p })
				}
			}()
			for {
				i := int(next.Add(1) - 1)
				if i >= len(batches) {
					return
				}
				if !run(local, batches[i]) {
					return
				}
			}
		}()
	}
	wg.Wait()
	if panicValue != nil {
		panic(panicValue)
	}
}

// parallelProbes reports whether probes of meta may run on concurrent
// workers: there is a worker budget, and nothing the workers would share is
// written while they run (data-modifying CTE state, retained or partition
// execution, GPU predicates, or a privately owned snapshot segment).
func (e *executor) parallelProbes(ctx context.Context, meta *tableMeta) bool {
	if e.workerBudget == nil || e.gpuRequested || e.gpu != nil || e.dmlSnapshots != nil || e.dmlRunning != nil ||
		e.retained != nil || e.partitionDirectTable != nil || e.partitionForeignTable != "" ||
		ctx.Value(retainedAllocationKey{}) != nil || meta == nil {
		return false
	}
	for _, seg := range meta.snapshotSegments() {
		if snapshotOwns(ctx, seg.Prefix) {
			return false
		}
	}
	return true
}

func appendKey(b []byte, k string) []byte {
	b = strconv.AppendInt(b, int64(len(k)), 10)
	b = append(b, ':')
	return append(b, k...)
}

// semiJoinState returns a semi-join's state, sizing its inner side (with an
// index count) the first time.
func (e *executor) semiJoinState(ctx context.Context, sq *Subquery) *semiResult {
	e.ensureCache()
	if r, ok := e.cache.semi[sq]; ok {
		return r
	}
	r := &semiResult{}
	e.cache.semi[sq] = r
	plan := sq.semi.plan
	// Flex snapshot reads traverse exact row-ID directories and ignore Search
	// candidates (snapshotIndexable is false there), so neither a per-row
	// run nor a page probe's key union narrows the inner side: each would
	// rescan it whole (#639). Build it once instead.
	flex := e.store != nil && e.store.flexEnabled()
	if sq.semi.joined && !flex {
		r.after = math.MaxInt // runTime decides instead
		n, ok := e.semiJoinedRows(ctx, plan.meta.join, joinedExistsSizingCounter(ctx, sq))
		if !ok {
			r.buildCost = math.MaxInt64 // unknown size: keep running per row
			return r
		}
		r.eager = n <= semiJoinEagerRows
		r.inner = n
		r.buildCost = time.Duration(min(n, math.MaxInt64/int64(semiWholeBuildRowCost))) * semiWholeBuildRowCost
		return r
	}
	if plan.meta.isMem || flex || plan.meta.SnapshotOverlay && !e.snapshotIndexable(ctx, plan.meta) {
		// Each per-row run filters the whole relation anyway.
		r.eager = true
		return r
	}
	if _, projected := e.projectedSemiKeyColumn(ctx, sq); projected {
		r.inner = *plan.meta.SnapshotRows
		r.eager = r.inner <= semiJoinEagerRows
		r.after = int(r.inner / rowsPerRun)
		return r
	}
	child := e.isolatedChild()
	wp, err := child.planWhere(ctx, plan.sel.Where, plan.meta, e.params)
	if err != nil {
		r.failed = true
		return r
	}
	n := int64(len(wp.keys))
	if wp.keys == nil && !wp.none {
		if plan.meta.SnapshotOverlay {
			n, err = e.store.countSnapshotCandidates(ctx, plan.meta, wp.query)
		} else {
			n, err = e.store.countMatches(ctx, plan.meta.index(), wp.query)
		}
		if err != nil {
			r.failed = true
			return r
		}
	}
	r.eager = n <= semiJoinEagerRows
	r.after = int(n / rowsPerRun)
	r.inner = n
	return r
}

// semiJoinedRows estimates the rows of a joined semi-join body: its largest
// input's candidates, scaled by the fraction of rows each other input's own
// filters keep. That is exact for a star body whose dimensions join the
// largest input by key with uniform keys, and an upper bound when they are
// unfiltered. ok is false for an input whose rows can't be counted.
func (e *executor) semiJoinedRows(ctx context.Context, jp *joinPlan, count *joinedExistsSizingCount) (int64, bool) {
	if jp == nil || len(jp.items) == 0 {
		return 0, false
	}
	child := e.isolatedChild()
	counts := make([]int64, len(jp.items))
	totals := make([]int64, len(jp.items))
	largest := 0
	for i, it := range jp.items {
		view := it.view()
		wp, err := child.planWhere(ctx, andAll(it.pushed), view, e.params)
		if err != nil {
			return 0, false
		}
		var ok bool
		if counts[i], ok = e.semiInputRows(ctx, it.base, wp, count); !ok {
			return 0, false
		}
		if totals[i], ok = e.semiInputRows(ctx, it.base, wherePlan{query: "*"}, count); !ok {
			return 0, false
		}
		if counts[i] > counts[largest] {
			largest = i
		}
	}
	n := float64(counts[largest])
	for i := range jp.items {
		if i != largest && totals[i] > 0 {
			n *= min(1, float64(counts[i])/float64(totals[i]))
		}
	}
	if n >= math.MaxInt64 {
		return math.MaxInt64, true
	}
	return int64(math.Ceil(n)), true
}

// semiInputRows counts the candidates of one input of a joined semi-join
// body as joinOrder does; ok is false for a view, lazy or deferred input.
func (e *executor) semiInputRows(ctx context.Context, m *tableMeta, wp wherePlan, count *joinedExistsSizingCount) (int64, bool) {
	switch {
	case m.view != nil || m.lazy != nil || m.group != nil || m.join != nil:
		return 0, false
	case m.isMem:
		return int64(m.memLen()), true
	case wp.none:
		return 0, true
	case wp.keys != nil:
		return int64(len(wp.keys)), true
	case m.SnapshotOverlay && !e.snapshotIndexable(ctx, m):
		var n int64
		for _, seg := range m.snapshotSegments() {
			n += seg.Rows
		}
		return n, true
	case m.SnapshotOverlay:
		n, err := e.store.countSnapshotCandidates(ctx, m, wp.query)
		return n, err == nil
	}
	started := count.start()
	n, err := e.store.countMatches(ctx, m.index(), wp.query)
	count.record(started)
	return n, err == nil
}

// testSkipSemiCostBuild is a test seam: tests of the page probes themselves
// keep probing small inner sides that wholeBuildByCost would build once.
var testSkipSemiCostBuild bool

// Costs of the two ways to read a semi-join's inner groups for many outer
// keys, measured on the 10% TPC-H subset (#662, see
// docs/sdlc/changes/semijoin-whole-build-cost): the whole decorrelated build
// reads each inner row once, and a page probe reads the groups of 256
// distinct keys in one Search union, on parallel workers.
//
// Serially, the whole body read took 8.6–9.1 µs per inner row (600,093 rows),
// about 11 µs with grouping, and probing 0.27–0.35 ms per distinct key; with
// 4 / 8 workers probing took 0.085 / 0.067 ms per key at 73,252 keys. The
// model divides the per-key cost by the workers, which overstates 8-worker
// scaling a little and so errs towards probing, the earlier behavior.
const (
	semiWholeBuildRowCost = 11 * time.Microsecond
	semiProbeKeyCost      = 350 * time.Microsecond
)

// wholeBuildByCost builds a semi-join's inner side once, before an
// in-memory outer side (a join's rows, see scanMem) is probed, when probing
// all of its distinct keys would cost more: distinct × semiProbeKeyCost /
// workers > inner × semiWholeBuildRowCost, with workers the probes would be
// granted at most. A failed build leaves the state as it was, so the page
// probes (and their per-row fallback) run unchanged.
func (e *executor) wholeBuildByCost(ctx context.Context, sq *Subquery, rows []map[string]Value, types map[string]ColType) {
	if testSkipSemiCostBuild {
		return
	}
	r := e.semiJoinState(ctx, sq)
	if r.costChecked || r.built || r.failed || r.eager || r.probeFailed || r.probed != nil || r.inner <= 0 || len(rows) == 0 {
		return
	}
	r.costChecked = true
	sj := sq.semi
	if len(sj.plan.items) == 0 || sj.plan.meta == nil || sj.plan.meta.isMem {
		return
	}
	build := time.Duration(r.inner) * semiWholeBuildRowCost
	workers := 1
	if e.parallelProbes(ctx, sj.plan.meta) {
		workers = e.workerBudget.capacity()
		if e.queryWorkers > 0 {
			workers = min(workers, e.queryWorkers)
		}
		workers = max(workers, 1)
	}
	// Probe batches are keyed by the first outer key (see probeSemiJoin).
	first := sj.outer[0].name
	seen := map[string]bool{}
	for i, row := range rows {
		if i%semiProbePage == 0 && cancelled(ctx) != nil {
			return // the evaluation reports cancellation
		}
		v, ok := row[first]
		if !ok {
			if _, known := types[first]; !known {
				return
			}
			continue // NULL: never probed
		}
		if v.Null {
			continue
		}
		k, ok := semiKey(v, sj.types[0])
		if !ok {
			return
		}
		seen[k] = true
		batches := (len(seen) + semiProbeKeys - 1) / semiProbeKeys
		if time.Duration(len(seen))*semiProbeKeyCost/time.Duration(min(workers, batches)) > build {
			tmp := &semiResult{}
			e.buildSemiJoin(ctx, sq, tmp)
			if tmp.failed || !tmp.built {
				return
			}
			r.built, r.rows, r.groups, r.rowGroups, r.distinct = true, tmp.rows, tmp.groups, tmp.rowGroups, tmp.distinct
			r.projectedKeys = tmp.projectedKeys
			subqueryStats.costBuilds.Add(1)
			return
		}
	}
}

// isolatedChild returns an executor for a query that reads nothing from the
// enclosing queries.
func (e *executor) isolatedChild() *executor {
	child := *e
	child.scopes, child.pendingSq, child.outer = nil, nil, nil
	return &child
}

// buildSemiJoin runs a semi-join's body and groups its rows by key. Its
// eager siblings over the same table are built from the same scan
// (buildSharedSemiJoins).
func (e *executor) buildSemiJoin(ctx context.Context, sq *Subquery, r *semiResult) {
	if e.buildProjectedJoinedSemiKeys(ctx, sq, r) || e.buildProjectedSemiKeys(ctx, sq, r) {
		return
	}
	if e.buildSharedSemiJoins(ctx, sq, r) {
		return
	}
	subqueryStats.semiJoins.Add(1)
	b := newSemiBuilder(e, sq, r)
	// The rows stream past (visitSelectRows): only the groups are kept.
	if err := e.isolatedChild().visitSelectRows(ctx, sq.semi.plan, e.params, b.add); err != nil {
		// The body may fail on rows the per-row path never reads (its
		// conjuncts are no longer narrowed by the outer values); that path
		// reports any error the original query has. So does a key it can't
		// hash.
		r.failed = true
		return
	}
	b.finish()
}

// semiBuilder groups the rows of a semi-join's body by key, as they are read.
type semiBuilder struct {
	sq        *Subquery
	r         *semiResult
	n         int // key columns
	zone      tzZone
	rowX      *RowExpr // a row IN's operand
	groups    map[string]*inSet
	rowGroups map[string]*rowSet
	distinct  [][]Value
	seen      []map[string]bool
	keys      []string
	buf       []byte
	rows      int
}

func newSemiBuilder(e *executor, sq *Subquery, r *semiResult) *semiBuilder {
	n := len(sq.semi.outer)
	b := &semiBuilder{sq: sq, r: r, n: n, zone: e.zone(), groups: map[string]*inSet{},
		distinct: make([][]Value, n), seen: make([]map[string]bool, n), keys: make([]string, n)}
	if rowX, ok := sq.X.(*RowExpr); ok {
		b.rowX, b.rowGroups = rowX, map[string]*rowSet{}
	}
	for i := range b.seen {
		b.seen[i] = map[string]bool{}
	}
	return b
}

// add adds one row of the body (its plan's items). The row is kept, not
// copied.
func (b *semiBuilder) add(row []Value) error {
	sj, n := b.sq.semi, b.n
	for i := 0; i < n; i++ {
		if row[i].Null {
			return nil // never equal to anything
		}
	}
	b.buf = b.buf[:0]
	for i := 0; i < n; i++ {
		k, ok := semiKey(row[i], sj.types[i])
		if !ok {
			return errSemiUnhashable
		}
		b.keys[i] = k
		b.buf = appendKey(b.buf, k)
	}
	b.rows++
	for i, k := range b.keys {
		if len(b.distinct[i]) <= maxUnionTerms && !b.seen[i][k] {
			b.seen[i][k] = true
			b.distinct[i] = append(b.distinct[i], row[i])
		}
	}
	g, ok := b.groups[string(b.buf)]
	switch {
	case b.rowX != nil:
		rg := b.rowGroups[string(b.buf)]
		if rg == nil {
			rg = &rowSet{col: n, n: len(b.rowX.Items), zone: b.zone}
			b.rowGroups[string(b.buf)] = rg
			b.groups[string(b.buf)] = nil
		}
		rg.rows = append(rg.rows, row)
	case len(sj.resid) > 0:
		if !ok {
			g = &inSet{col: n, zone: b.zone}
			b.groups[string(b.buf)] = g
		}
		if !sj.keepResidualRow(g, row) {
			return errSemiUnhashable
		}
	case b.sq.Kind == SubqueryIn:
		if !ok {
			g = &inSet{col: n, zone: b.zone}
			b.groups[string(b.buf)] = g
		}
		g.rows = append(g.rows, row)
	case !ok:
		b.groups[string(b.buf)] = nil
	}
	return nil
}

// merge adds the groups of o, a builder of the same body over other inner
// rows, as if b had read those rows too: a kept residual entry decides as its
// row does (keepResidualVals). It returns errSemiUnhashable when one fails to
// compare, as adding the row would.
func (b *semiBuilder) merge(o *semiBuilder) error {
	sj := b.sq.semi
	b.rows += o.rows
	for i := range o.distinct {
		for _, v := range o.distinct[i] {
			k, ok := semiKey(v, sj.types[i])
			if !ok {
				return errSemiUnhashable
			}
			if len(b.distinct[i]) <= maxUnionTerms && !b.seen[i][k] {
				b.seen[i][k] = true
				b.distinct[i] = append(b.distinct[i], v)
			}
		}
	}
	for key, og := range o.groups {
		g, ok := b.groups[key]
		switch {
		case b.rowX != nil:
			rg := b.rowGroups[key]
			if rg == nil {
				b.rowGroups[key], b.groups[key] = o.rowGroups[key], nil
				continue
			}
			rg.rows = append(rg.rows, o.rowGroups[key].rows...)
		case !ok:
			b.groups[key] = og
		case len(sj.resid) > 0:
			for _, vals := range og.rows {
				if !sj.keepResidualVals(g, vals) {
					return errSemiUnhashable
				}
			}
		case b.sq.Kind == SubqueryIn:
			g.rows = append(g.rows, og.rows...)
		}
	}
	return nil
}

// finish stores the groups of a body read to its end.
func (b *semiBuilder) finish() {
	r := b.r
	r.groups, r.rowGroups, r.distinct, r.rows, r.built = b.groups, b.rowGroups, b.distinct, b.rows, true
}

// errSemiUnhashable stops a semi-join build whose body returned a key or
// residual value it can't compare exactly; the subquery then runs per row.
var errSemiUnhashable = errors.New("semi-join key outside its class")

// evalSemiJoin evaluates a decorrelated subquery for env's row. ok is false
// when it must be evaluated per row instead: running per row is still
// cheaper, the body failed, or an outer value is not of its key's class.
func (e *executor) evalSemiJoin(env *evalEnv, sq *Subquery) (Value, bool, error) {
	r := e.semiJoinState(env.ctx, sq)
	if r.projectedWitness != nil {
		if v, ok, err := r.projectedWitness.eval(env, sq.semi); ok || err != nil {
			return v, ok, err
		}
	}
	// Page probes replace per-row runs; a failed probe resumes the original
	// per-row and adaptive whole-build strategy.
	if !r.built && !r.failed && r.projectedErr == nil && (r.probed == nil || r.probeFailed) &&
		(r.eager || len(e.cache.memo[sq]) >= r.after || sq.semi.joined && r.runTime >= r.buildCost) {
		e.buildSemiJoin(env.ctx, sq, r)
	}
	if r.projectedErr != nil {
		return Value{}, true, r.projectedErr
	}
	if set := r.projectedKeys; set != nil {
		ref := sq.semi.outer[0]
		v, err := env.lookupUp(ref.name, ref.up)
		if err != nil {
			return Value{}, false, err
		}
		if v.Null {
			return boolValue(false), true, nil
		}
		if !v.T.Kind.isInteger() {
			return Value{}, false, nil
		}
		return boolValue(set.contains(v.I)), true, nil
	}
	if !r.built && r.probed == nil {
		return Value{}, false, nil
	}
	sj := sq.semi
	key, null, ok, err := sj.semiRowKey(func(ref outerRef) (Value, error) { return env.lookupUp(ref.name, ref.up) })
	if err != nil {
		return Value{}, false, err
	}
	if !ok {
		return Value{}, false, nil
	}
	if !r.built {
		_, row := sq.X.(*RowExpr)
		if row || !null && !r.probed[key] {
			// Not read by a page probe: run it per row.
			return Value{}, false, nil
		}
	}
	var g *inSet
	found := false
	if !null {
		g, found = r.groups[key]
	}
	if sq.Kind == SubqueryExists {
		if !found || len(sj.resid) == 0 {
			return boolValue(found), true, nil
		}
		// Some row of the group must make every residual conjunct TRUE.
		outer, ok, err := sj.residualOuter(func(ref outerRef) (Value, error) { return env.lookupUp(ref.name, ref.up) })
		if err != nil {
			return Value{}, false, err
		}
		if !ok {
			return Value{}, false, nil
		}
		exists := false
		for _, row := range g.rows {
			hold, ok := sj.residualsHold(row, outer, env.zone())
			if !ok {
				return Value{}, false, nil
			}
			exists = exists || hold
		}
		return boolValue(exists), true, nil
	}
	if rowX, ok := sq.X.(*RowExpr); ok {
		x, err := env.evalItems(rowX.Items)
		if err != nil {
			return Value{}, true, err
		}
		if !found {
			return boolValue(sq.Not), true, nil // no rows
		}
		return r.rowGroups[key].eval(x, sq.Not), true, nil
	}
	x, err := env.eval(sq.X)
	if err != nil {
		return Value{}, true, err
	}
	if !found {
		return boolValue(sq.Not), true, nil // no rows
	}
	return g.eval(x, sq.Not), true, nil
}

// semiJoinTerm turns a decorrelated EXISTS / IN conjunct of a WHERE clause
// into an index query on the outer table, when its inner side is small enough
// to build first: one that matches nothing when the subquery has no rows, or
// a union of the inner keys when there are at most maxUnionTerms of them and
// the outer column is indexed. The conjunct itself is still checked on the
// rows.
func (e *executor) semiJoinTerm(ctx context.Context, sq *Subquery, meta *tableMeta) (string, bool, error) {
	r := e.semiJoinState(ctx, sq)
	if !r.built && !r.failed && r.eager {
		e.buildSemiJoin(ctx, sq, r)
	}
	if r.projectedErr != nil {
		return "", false, r.projectedErr
	}
	if !r.built {
		return "", false, nil
	}
	if r.rows == 0 {
		return noMatchQuery, true, nil
	}
	for i, ref := range sq.semi.outer {
		cm, ok := meta.column(ref.name)
		if !ok || !cm.Indexed || !simpleName(cm.field()) || len(r.distinct[i]) > maxUnionTerms {
			continue
		}
		q, ok, _, err := e.keyUnionQuery(ctx, meta, cm, r.distinct[i])
		if err != nil {
			return "", false, err
		}
		if ok {
			return q, true, nil
		}
	}
	return "", false, nil
}
