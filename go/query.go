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

// Query execution for the hybrid index-row layout:
//
//   - Full-row lookup: WHERE __rowid = N bypasses the index and reads the row
//     HASH directly.
//   - Filter + fetch: FT.AGGREGATE evaluates the pushed-down WHERE clause,
//     ORDER BY and LIMIT entirely from the index (SORTABLE fields) and returns
//     only the matching keys (LOAD @__key); the rows are then read from their
//     HASHes with pipelined HMGET.
//   - Aggregation: GROUPBY/REDUCE run inside FT.AGGREGATE over the SORTABLE
//     fields without opening the HASHes, when the result is exact (see
//     OptionStringAggregatePushdown); otherwise the driver aggregates rows it
//     fetched from the HASHes.

import (
	"cmp"
	"container/heap"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

// exactDoubleLimit bounds integers whose double representation is exact.
const exactDoubleLimit = 1 << 53

// wherePlan is the part of a WHERE clause answered by the index plus the
// residual predicate evaluated by the driver on fetched rows.
type wherePlan struct {
	starRange                    bool // query includes a prepared inner dimension range
	completeStreamFactCandidates bool // use complete candidates only with the existing serial HASH filter
	original                     Expr // full overlay predicate for authoritative-directory fallback
	query                        string
	residual                     Expr
	// keys is set for a direct lookup (WHERE __rowid = N): the rows are read
	// straight from their HASHes without consulting the index.
	keys []string
	// none is set when no row can match (a WHERE that is never true, or
	// IN over a subquery without rows): the rows aren't read at all.
	none bool
}

func conjuncts(e Expr, out []Expr) []Expr {
	if b, ok := e.(*Binary); ok && b.Op == "AND" {
		out = conjuncts(b.L, out)
		return conjuncts(b.R, out)
	}
	return append(out, e)
}

func isConstant(e Expr) bool {
	constant := true
	walkExpr(e, func(x Expr) {
		switch f := x.(type) {
		case *ColumnRef:
			// Outer references are fixed while this query runs.
			if f.Outer == 0 {
				constant = false
			}
		case *Func:
			// RANDOM() differs per row, so it is not computed once.
			if aggregateFuncs[f.Name] || volatileFuncs[f.Name] {
				constant = false
			}
		case *Subquery:
			if f.correlated {
				constant = false
			}
		case *WindowFunc:
			constant = false
		}
	})
	return constant
}

var flipOp = map[string]string{"<>": "<>", "!=": "!=", "=": "=", "<": ">", "<=": ">=", ">": "<", ">=": "<="}

// escapeTag escapes a tag for a DIALECT 2 TAG query (see tagQueryable for
// the tags it can write). ASCII punctuation and whitespace are escaped; the
// bytes of other characters are written as they are, since an escaped one
// is no longer part of the tag.
func escapeTag(s string) string {
	if s == "" {
		return `""`
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' || c >= utf8.RuneSelf || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
		} else {
			b.WriteByte('\\')
			b.WriteByte(c)
		}
	}
	return b.String()
}

// simpleName reports whether an attribute name can be used in query strings
// and expressions without escaping.
func simpleName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if r != '_' && !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// comparison splits `col op const` (in either order) into its parts. The
// column is one of this query's: an outer reference is itself a constant.
func comparison(c Expr) (*ColumnRef, string, Expr, bool) {
	b, ok := c.(*Binary)
	if !ok || flipOp[b.Op] == "" {
		return nil, "", nil, false
	}
	if col, ok := b.L.(*ColumnRef); ok && col.Outer == 0 && isConstant(b.R) {
		return col, b.Op, b.R, true
	}
	if col, ok := b.R.(*ColumnRef); ok && col.Outer == 0 && isConstant(b.L) {
		return col, flipOp[b.Op], b.L, true
	}
	return nil, "", nil, false
}

// planWhere pushes down every predicate the index can answer: ranges on
// NUMERIC columns and equality on TAG (string) columns. Predicates the index
// may answer inexactly (double rounding of large integers, strings the TAG
// index doesn't hold exactly, a float compared with NaN or +Infinity, which
// the index doesn't tell apart) are pushed down inclusively and also kept in
// the residual, as are predicates widened to the rows that read a column's
// missing value (widenMissing). A row ordering comparison pushes down the
// bound it implies on its first item (keysetBound) and stays in the
// residual.
func (e *executor) planWhere(ctx context.Context, where Expr, meta *tableMeta, params []Value) (wp wherePlan, err error) {
	// Mutable source values can change after index matching. Live indexes
	// supply candidates; evaluate the full predicate on the fetched image.
	defer func() {
		if meta.Live && !wp.none {
			wp.residual = where
		}
	}()
	if e.gpu != nil {
		return wherePlan{query: "*", residual: where}, nil
	}
	wp = wherePlan{query: "*"}
	if meta.SnapshotOverlay || e.store.flexSnapshotTable(meta) || e.store.flexEnabled() && meta.Unmanaged ||
		snapshotOf(ctx) != nil && managedRowIDTable(meta) && snapshotDataID(meta.prefix()) != "" {
		// Native baselines can also switch to authoritative directories when
		// exact int64 IDs make numeric Search ranges unsafe.
		wp.original = where
	}
	if where == nil {
		return wp, nil
	}
	if e.neverTrue(ctx, where) {
		// Before anything else: its subqueries were only planned (see
		// empty.go).
		wp.none, wp.residual = true, where
		return wp, nil
	}
	if meta.isMem {
		// In-memory relations have no index: filter every row.
		wp.residual = where
		return wp, nil
	}
	env := e.newEnv(ctx, nil, params)
	parts := conjuncts(where, nil)
	// An IN set that can't match settles the scan before any lookup, whether
	// or not the table's reads use Search terms (snapshot overlays in Flex
	// mode don't) or the column is indexed (#829; see empty.go).
	for _, c := range parts {
		if never, err := e.inSetNeverMatches(ctx, c, env); err != nil {
			return wp, err
		} else if never {
			wp.query, wp.none, wp.residual = noMatchQuery, true, where
			return wp, nil
		}
	}
	var residual []Expr
	addResidual := func(e Expr) { residual = append(residual, e) }

	// Full-row lookup by row id, or by key in a table with KeyRows.
	for i, c := range parts {
		col, op, other, ok := comparison(c)
		if !ok || op != "=" || !isSystemColumn(col.Name) {
			continue
		}
		foreignPoint := e.store.flexEnabled() && meta.UnmanagedForeign
		if meta.Foreign && !foreignPoint {
			continue
		}
		if (meta.KeyRows && col.Name != keyField) || (!meta.KeyRows && col.Name != rowIDField) {
			continue // source __key provenance must never become a physical row lookup
		}
		v, err := env.eval(other)
		if err != nil {
			return wp, invalidArg(err)
		}
		if meta.KeyRows {
			if meta.Unmanaged && !v.Null && !unmanagedExactKeyType(v.T) {
				continue
			}
			if v, err = Coerce(v, typeString); err != nil || v.Null {
				continue
			}
			inScope := isRowKey(meta.prefix(), v.S)
			if foreignPoint {
				inScope = unmanagedKeyInScope(meta, v.S)
			}
			if !inScope {
				// Not a key of the table's rows.
				wp.none, wp.residual = true, where
				return wp, nil
			}
			wp.keys = []string{v.S}
		} else {
			// Numeric equality must not round a fractional value into an
			// unrelated HASH key. Non-integers retain normal predicate planning.
			if !v.T.Kind.isInteger() {
				continue
			}
			if v, err = Coerce(v, typeInt64); err != nil || v.Null {
				continue
			}
			wp.keys = []string{meta.prefix() + strconv.FormatInt(v.I, 10)}
		}
		for j, rest := range parts {
			if j != i {
				addResidual(rest)
			}
		}
		wp.residual = andAll(residual)
		return wp, nil
	}

	if meta.Unmanaged && e.store.flexEnabled() {
		for _, part := range parts {
			keys, ok := flexExplicitUnmanagedKeys(meta, env, part)
			if !ok {
				continue
			}
			if len(keys) == 0 {
				wp.query, wp.none = noMatchQuery, true
			} else {
				wp.keys = keys
			}
			wp.residual = where
			return wp, nil
		}
	}

	if meta.SnapshotOverlay && !e.snapshotIndexable(ctx, meta) || len(meta.PendingCleanup) > 0 {
		wp.residual = where
		return wp, nil
	}
	var terms []string
	for _, c := range parts {
		// A bounded relation-local OR can preserve each arm's ranges and
		// nested IN lists. Try it before unionTerm, which may select only
		// a shared equality column and discard the other candidate filters.
		if b, ok := c.(*Binary); ok && b.localJoinDisjunction {
			if term, ok := e.disjunctionTerm(c, meta, env); ok {
				terms = append(terms, term)
				addResidual(c)
				continue
			}
		}
		if term := e.arrowNullCandidateTerm(ctx, meta, c); term != "" {
			terms = append(terms, term)
			addResidual(c)
			continue
		}
		if b, ok := c.(*Binary); ok && b.localJoinDisjunction {
			// The ordinary union may find a condition on just one column.
			// Try the complete bounded arms first, keeping the broader union
			// available if an arm cannot be expressed in the index.
			if term, ok := e.disjunctionTerm(c, meta, env); ok {
				terms = append(terms, term)
				addResidual(c)
				continue
			}
		}
		// col IN (SELECT …) / col IN (a, b, …) / col = a OR col = b:
		// an index union query. The predicate is re-checked on fetched rows
		// (it also carries SQL's NULL semantics).
		if term, ok, err := e.unionTerm(ctx, c, meta, env); err != nil {
			return wp, err
		} else if ok {
			terms = append(terms, term)
			addResidual(c)
			continue
		}
		if term, ok := likePrefixTerm(c, meta, env); ok {
			// A prefix whose tags the index doesn't all expand is checked
			// on the rows alone (see tags.go).
			if e.prefixComplete(ctx, meta, term) {
				terms = append(terms, term)
			}
			addResidual(c) // re-checked exactly on fetched rows
			continue
		}
		if bound := keysetBound(c); bound != nil {
			// A row comparison (a, b) > (x, y): the index finds the rows
			// with a >= x, and the rows are checked against all of it.
			term, _, ok, err := e.comparisonTerm(bound, meta, env)
			if err != nil {
				return wp, err
			}
			if ok {
				terms = append(terms, term)
			}
			addResidual(c)
			continue
		}
		if term, ok := e.disjunctionTerm(c, meta, env); ok {
			// An OR across columns: the union of its disjuncts' terms,
			// re-checked exactly on the fetched rows. After keysetBound,
			// since a row comparison is written as such an OR.
			terms = append(terms, term)
			addResidual(c)
			continue
		}
		term, recheck, ok, err := e.comparisonTerm(c, meta, env)
		if err != nil {
			return wp, err
		}
		if ok {
			terms = append(terms, term)
			if bound, binary := c.(*Binary); binary && bound.starRangeDemand {
				wp.starRange = true
			}
		}
		if !ok || recheck {
			addResidual(c)
		}
	}
	if len(terms) > 0 {
		wp.query = strings.Join(mergeRangeTerms(terms), " ")
	}
	wp.residual = andAll(residual)
	if meta.Unmanaged {
		wp.residual = where
	}
	wp.none = slices.Contains(terms, noMatchQuery)
	return wp, nil
}

// disjunctionTerm is the index union of an OR whose every disjunct is a
// conjunction of comparisons the index answers (comparisonTerm), over any
// columns, such as TPC-DS Q28's `ss_list_price BETWEEN … OR ss_coupon_amt
// BETWEEN … OR ss_wholesale_cost BETWEEN …`. Each disjunct's terms are
// intersected and the disjuncts united. Every term matches a superset of
// its comparison's rows, so the union matches one of the OR's, and the
// caller re-checks the OR on the fetched rows. ok is false when any part is
// not such a comparison, matches nothing (noMatchQuery), or fails to
// evaluate: the OR is then a residual, as before. A same-column OR of
// equalities is unionTerm's.
func (e *executor) disjunctionTerm(c Expr, meta *tableMeta, env *evalEnv) (string, bool) {
	b, ok := c.(*Binary)
	if !ok || b.Op != "OR" || b.nested || b.keyDemand {
		return "", false
	}
	disjuncts := orDisjuncts(c, nil)
	if len(disjuncts) > maxUnionTerms {
		// As in unionTerm: a longer list (a literal row IN list) is read
		// whole, its rows probing the list's hash set (inlist.go), unless
		// unionTerm pushed a TAG key mirror's union (longKeyUnionQuery).
		return "", false
	}
	localUnions := b.localJoinDisjunction && len(disjuncts) <= localJoinDisjunctionBound
	var parts []string
	for _, d := range disjuncts {
		var ands []string
		for _, x := range conjuncts(d, nil) {
			if b, binary := x.(*Binary); localUnions && binary && b.Op == "OR" {
				if _, list := literalDisjunctionColumn(x); list && len(orDisjuncts(x, nil)) <= localJoinDisjunctionBound {
					if term, ok, err := e.unionTerm(env.ctx, x, meta, env); err == nil && ok && term != noMatchQuery {
						ands = append(ands, term)
						continue
					}
				}
			}
			term, _, ok, err := e.comparisonTerm(x, meta, env)
			if err != nil || !ok || term == "" || term == "*" || term == noMatchQuery {
				return "", false
			}
			ands = append(ands, term)
		}
		parts = append(parts, "("+strings.Join(mergeRangeTerms(ands), " ")+")")
	}
	return "(" + strings.Join(parts, " | ") + ")", true
}

// orDisjuncts appends the disjuncts of a tree of ORs to out.
func orDisjuncts(x Expr, out []Expr) []Expr {
	if b, ok := x.(*Binary); ok && b.Op == "OR" && !b.nested && !b.keyDemand {
		return orDisjuncts(b.R, orDisjuncts(b.L, out))
	}
	return append(out, x)
}

// rangeTermPattern is a plain numeric range term, @field:[lo hi], each
// bound optionally exclusive, as comparisonTerm writes them.
var rangeTermPattern = regexp.MustCompile(`^@([A-Za-z_][A-Za-z0-9_]*):\[(\(?)([^\s\[\]()]+) (\(?)([^\s\[\]()]+)\]$`)

// rangeBound is one bound of a range term: a finite decimal value, or inf
// (-1 for -inf, +1 for +inf), with its exclusivity and its written text.
type rangeBound struct {
	v    *big.Rat
	inf  int
	excl bool
	text string
}

func parseRangeBound(s string, excl bool) (rangeBound, bool) {
	b := rangeBound{excl: excl, text: s}
	switch s {
	case "+inf", "inf":
		b.inf = 1
		return b, true
	case "-inf":
		b.inf = -1
		return b, true
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return b, false
	}
	b.v = r
	return b, true
}

// cmp compares two bounds' values, not their exclusivity.
func (b rangeBound) cmp(o rangeBound) int {
	if b.inf != 0 || o.inf != 0 {
		return cmp.Compare(b.inf, o.inf)
	}
	return b.v.Cmp(o.v)
}

func (b rangeBound) String() string {
	if b.excl {
		return "(" + b.text
	}
	return b.text
}

// mergeRangeTerms replaces a conjunction's plain range terms of the same
// field by their intersection, one closed range, at the first one's place.
// A BETWEEN is the AND of two half-open ranges, and on a Flex disk index each
// walks most of its field's entries before they are intersected: TPC-DS
// Q28's union took 12 s of Search per subquery, 1.5 s merged. Bounds compare
// exactly, as decimals; at equal values, an exclusive bound wins. A field
// whose ranges do not intersect keeps its terms, which Search answers as
// before, and so does any term that is not a plain range.
func mergeRangeTerms(terms []string) []string {
	type merged struct {
		lo, hi rangeBound
		first  int
		count  int
	}
	fields := map[string]*merged{}
	parsed := make([]string, len(terms)) // the field of each plain range term
	for i, t := range terms {
		m := rangeTermPattern.FindStringSubmatch(t)
		if m == nil {
			continue
		}
		lo, ok1 := parseRangeBound(m[3], m[2] == "(")
		hi, ok2 := parseRangeBound(m[5], m[4] == "(")
		if !ok1 || !ok2 {
			continue
		}
		parsed[i] = m[1]
		f, ok := fields[m[1]]
		if !ok {
			fields[m[1]] = &merged{lo: lo, hi: hi, first: i, count: 1}
			continue
		}
		f.count++
		if c := lo.cmp(f.lo); c > 0 || c == 0 && lo.excl {
			f.lo = lo
		}
		if c := hi.cmp(f.hi); c < 0 || c == 0 && hi.excl {
			f.hi = hi
		}
	}
	out := make([]string, 0, len(terms))
	for i, t := range terms {
		f := fields[parsed[i]]
		if parsed[i] == "" || f.count < 2 {
			out = append(out, t)
			continue
		}
		if c := f.lo.cmp(f.hi); c > 0 || c == 0 && (f.lo.excl || f.hi.excl) {
			out = append(out, t) // empty: keep the terms as written
			continue
		}
		if i == f.first {
			out = append(out, "@"+parsed[i]+":["+f.lo.String()+" "+f.hi.String()+"]")
		}
	}
	return out
}

// comparisonTerm returns the index term for a comparison `col op constant`
// on an indexed column, and whether the comparison must also be checked on
// the rows (recheck): the index may answer it inexactly, or the term was
// widened to the rows that read the column's missing value. ok is false if
// the index can't answer it.
func (e *executor) comparisonTerm(c Expr, meta *tableMeta, env *evalEnv) (term string, recheck, ok bool, err error) {
	colRef, op, other, ok := comparison(c)
	if !ok {
		return "", false, false, nil
	}
	col, ok := meta.column(colRef.Name)
	if !ok || !col.Indexed || !simpleName(col.field()) {
		return "", false, false, nil
	}
	// Not-equal is supported only for integers. Reject it before timezone
	// bounds (which implement ordered comparisons) or evaluating constants.
	notEqual := op == "<>" || op == "!="
	if notEqual && !col.Type.Kind.isInteger() {
		return "", false, false, nil
	}
	cv, err := env.eval(other)
	if err != nil {
		return "", false, false, invalidArg(err)
	}
	if cv.Null {
		return "", false, false, nil
	}
	zone := e.zone()
	// push returns term, widened to the rows that read the column's missing
	// value, which must then be rechecked too.
	push := func(term string, recheck bool) (string, bool, bool, error) {
		term, widened := widenMissing(term, col, func(m Value) bool {
			r, err := binaryOp(op, m, cv, zone)
			b, ok := truthy(r)
			return err != nil || (ok && b)
		})
		return term, recheck || widened, true, nil
	}
	ct := col.Type
	field := "@" + col.field()
	if lo, hi, ok, err := localBounds(cv, ct, zone); ok {
		// A TIMESTAMP or DATE column compared with a timestamp with time
		// zone: every local time that can read as the constant, re-checked
		// on the rows.
		if err != nil {
			return "", false, false, nil
		}
		switch op {
		case "=":
		case ">", ">=":
			hi = "+inf"
		default:
			lo = "-inf"
		}
		return push(fmt.Sprintf("%s:[%s %s]", field, lo, hi), true)
	}
	switch {
	case ct.Kind.indexedAsNumeric():
		// The constant as a stored value: an instant for a timestamp with
		// time zone (text, a TIMESTAMP or a DATE are local times in the
		// session time zone), rounded to the column's precision.
		v, err := coerceIn(cv, ct, zone)
		if err != nil && ct.Kind == KindFloat32 && cv.T.Kind.isNumeric() {
			// A number past a REAL's range (an error as a value): the REAL
			// it rounds to, ±Infinity or 0, is a bound as below.
			f, _ := cv.asFloat()
			v, err = floatValue(ct, float64(float32(f))), nil
		}
		if err != nil || (ct.Kind == KindBool && op != "=") {
			return "", false, false, nil
		}
		bound := numericBound(v)
		exact := true
		switch ct.Kind {
		case KindInt64, KindTime, KindTimestamp:
			exact = v.I > -exactDoubleLimit && v.I < exactDoubleLimit
		case KindDecimal:
			exact = ct.Precision <= 15
		case KindFloat32, KindFloat64:
			// NaN and +Infinity are both +inf in the index (see nan.go).
			exact = bound != "+inf"
		}
		// A constant that doesn't fit the column type (1.5 for an integer,
		// 1.249 for NUMERIC(6,2), a timestamp with a time of day for a
		// DATE) was rounded to a neighbouring value. No stored value lies
		// strictly between the two, so inclusive bounds at the rounded value
		// still cover every match, and the residual makes the comparison
		// exact.
		if cmp, ok := compareIn(v, cv, zone); !ok || cmp != 0 {
			exact = false
		}
		if notEqual {
			// Two positive ranges exclude SQL NULL without a pure-negative
			// query. Rounded bounds must be inclusive on BOTH sides so large
			// integers/fractional constants cannot lose rows before recheck.
			edge := "(" + bound
			if !exact {
				edge = bound
			}
			return push(fmt.Sprintf("(%s:[-inf %s]|%s:[%s +inf])", field, edge, field, edge), !exact)
		}
		lo, hi := "-inf", "+inf"
		switch op {
		case "=":
			lo, hi = bound, bound
		case "<":
			hi = "(" + bound
		case "<=":
			hi = bound
		case ">":
			lo = "(" + bound
		case ">=":
			lo = bound
		}
		if !exact {
			lo, hi = strings.TrimPrefix(lo, "("), strings.TrimPrefix(hi, "(")
		}
		return push(fmt.Sprintf("%s:[%s %s]", field, lo, hi), !exact)
	case ct.Kind == KindString && op == "=":
		v, err := coerceIn(cv, ct, zone)
		if err != nil {
			return "", false, false, nil
		}
		// Only push string constants: `s = 1` is an error, which the
		// residual reports, not a match for the row with '1'.
		if cv.T.Kind != KindString {
			return "", false, false, nil
		}
		// The tag of 'ab ' is 'ab' (see tags.go).
		lit, exact, ok := tagLookup(col, v.S)
		if !ok {
			return "", false, false, nil
		}
		return push(fmt.Sprintf("%s:{%s}", field, lit), !exact)
	}
	return "", false, false, nil
}

// keysetBound returns the comparison on its first item that a row
// comparison c implies, nil if c isn't one. compareExpr writes `(a, b) >
// (x, y)` as `a > x OR (a = x AND b > y)`, sharing the a and x nodes (also
// for >=, and for three or more items, where b > y is again such an OR),
// which is only true where a >= x is; likewise for < and <=. Keyset
// pagination, `WHERE (ts, id) > (?, ?) ORDER BY ts, id LIMIT n`, then reads
// the rows from the last page on, not every row before it too.
func keysetBound(c Expr) *Binary {
	or, ok := c.(*Binary)
	if !ok || or.Op != "OR" {
		return nil
	}
	strict, ok := or.L.(*Binary)
	if !ok || (strict.Op != "<" && strict.Op != ">") {
		return nil
	}
	and, ok := or.R.(*Binary)
	if !ok || and.Op != "AND" {
		return nil
	}
	eq, ok := and.L.(*Binary)
	if !ok || eq.Op != "=" || eq.L != strict.L || eq.R != strict.R {
		return nil
	}
	return &Binary{Op: strict.Op + "=", L: strict.L, R: strict.R}
}

func andAll(exprs []Expr) Expr {
	var out Expr
	for _, e := range exprs {
		if out == nil {
			out = e
		} else {
			out = &Binary{Op: "AND", L: out, R: e}
		}
	}
	return out
}

// decodeRow converts a fetched HASH into values keyed by column name.
func decodeRow(meta *tableMeta, row aggRow, only map[string]bool) (map[string]Value, error) {
	return decodeRowCapacity(meta, row, only, 0)
}

const maxOwnedFactRowCapacity = 64

func decodedRowCapacity(only map[string]bool, hint int) int {
	capacity := len(only) + 1
	if hint > capacity && hint <= maxOwnedFactRowCapacity {
		capacity = hint
	}
	return capacity
}

// Only the direct native owned-fact reader supplies a bounded complete-leaf
// capacity. The ordinary decoder keeps its exact historical allocation policy.
func decodeRowCapacity(meta *tableMeta, row aggRow, only map[string]bool, hint int) (map[string]Value, error) {
	out := make(map[string]Value, decodedRowCapacity(only, hint))
	if err := decodeRowInto(meta, row, only, out); err != nil {
		return nil, err
	}
	return out, nil
}

// decodeRowInto writes decodeRowCapacity's entries into out: an empty map,
// or one a residual rejected for an earlier row of the same scan
// (scanIter.rowMap). Every entry but __rowid is written for every row, so
// overwriting such a map leaves nothing of the earlier row once a row
// without __rowid deletes it.
func decodeRowInto(meta *tableMeta, row aggRow, only map[string]bool, out map[string]Value) error {
	if meta.Unmanaged && !unmanagedSourceKey(row[keyField]) {
		return errorf(adbc.StatusInvalidArgument, "unmanaged index contains a key overlapping driver storage")
	}
	if meta.KeyRows {
		out[keyField] = stringValue(row["__key"])
	} else if raw, ok := row[rowIDField]; ok {
		v, err := decodeStored(raw, typeInt64)
		if err != nil {
			return err
		}
		out[rowIDField] = v
	} else {
		delete(out, rowIDField)
	}
	for _, c := range meta.Columns {
		if only != nil && !only[c.Name] {
			continue
		}
		raw, ok := row[c.field()]
		if !ok {
			v, err := c.missingValue(row)
			if err != nil {
				return errorf(adbc.StatusInternal, "column %q: %v", c.Name, err)
			}
			out[c.Name] = v
			continue
		}
		v, err := c.decode(raw)
		if err != nil {
			return errorf(adbc.StatusInternal, "column %q: %v", c.Name, err)
		}
		out[c.Name] = v
	}
	// Avoid constructing a copied metadata slice for every decoded row.
	if meta.SnapshotSourceKey && (only == nil || only[keyField]) {
		if key, ok := row[snapshotSourceKeyField]; ok {
			out[keyField] = stringValue(key)
		} else {
			out[keyField] = nullValue(typeString)
		}
	}
	return nil
}

// These SELECTs can identify one table and one candidate key before planning.
// The regular planner still decides whether the SQL uses a direct row lookup.
func simplePointSelect(stmt Stmt) (*SelectStmt, string) {
	sel, ok := stmt.(*SelectStmt)
	if !ok || sel.From == nil ||
		sel.SetOp != nil || len(sel.With) != 0 || len(sel.Joins) != 0 ||
		sel.FromSelect != nil || len(sel.FromGroup) != 0 || sel.FromFunc != nil ||
		len(sel.Values) != 0 || len(sel.GroupBy) != 0 || len(sel.GroupingSets) != 0 ||
		sel.Having != nil || len(sel.Windows) != 0 || sel.Qualify != nil ||
		sel.Distinct || len(sel.DistinctOn) != 0 || len(sel.OrderBy) != 0 ||
		sel.LimitExpr != nil || sel.OffsetExpr != nil {
		return nil, ""
	}
	for _, item := range sel.Items {
		if _, ok := item.Expr.(*ColumnRef); !ok && !item.Star {
			return nil, ""
		}
	}
	predicate, ok := sel.Where.(*Binary)
	if !ok || predicate.Op != "=" {
		return nil, ""
	}
	key, ok := predicate.L.(*ColumnRef)
	if !ok || key.Name != keyField && key.Name != rowIDField {
		return nil, ""
	}
	switch predicate.R.(type) {
	case *Literal, *Param:
		return sel, key.Name
	default:
		return nil, ""
	}
}

func pointPredicateValue(sel *SelectStmt, params []Value) (Value, bool) {
	switch key := sel.Where.(*Binary).R.(type) {
	case *Literal:
		return key.V, !key.V.Null
	case *Param:
		if key.Index >= 0 && key.Index < len(params) {
			return params[key.Index], !params[key.Index].Null
		}
	}
	return Value{}, false
}

// scanRequest describes an index lookup followed by a row fetch.
type scanRequest struct {
	aggregateProjection []planItem // private scan-to-aggregate consumer only
	// flexCandidates is a coordinator's complete Flex candidate scan, already
	// discovered once and split to this worker's row IDs (split); its fields
	// are this request's. Coordinator-only; never inherit.
	flexCandidates     *snapshotCandidateScan
	rowCapacity        int   // source-only bounded owned-fact allocation hint; never inherit
	streamJoin         bool  // exact grouped reduction may consume a bounded star-join stream
	ownedRows          *bool // coordinator-only callback marker; never inherit in source requests
	livePartition      *livePartitionScan
	unmanagedPartition *unmanagedPartitionBucket
	aggregateInputs    bool                 // direct scalar inputs: bounded larger unmanaged key pages
	dependencies       map[string]bool      // transitive outer-column inputs for correlated predicates
	visibility         []snapshotIndexQuery // immutable per-segment visibility for ordered merge
	authoritative      bool                 // private exact integer tuple source: fetch every needed HASH field
	ranges             *rowIDRangeScan      // optional bounded numeric range source
	joinIndexRange     bool                 // parallel snowflake worker retains Search narrowing
	hashScan           bool                 // lowered aggregate cap requires HASH pagination
	meta               *tableMeta
	where              wherePlan
	sortBy             []sortKey
	limit              *[2]int64
	need               map[string]bool // columns to read from the row HASHes
	// ties re-sorts the rows that tie in the index's sort, when sortBy has
	// keys whose values the index may round (see ties.go).
	ties *tieSort
	late *lateProjection
	// rowPool lets scanPages's own cursor loop hand out row maps that are
	// valid only until visit returns: later pages, and later scans with the
	// same pool, are decoded into them (scanRowPool). For consumers that copy
	// every row they keep and change none. scanPages clears it for every
	// other path; never inherit.
	rowPool *scanRowPool
}

// scanRowPool holds row maps that a consumer of transient pages is done
// with. It belongs to one goroutine and serves scans of one table and set of
// decoded columns (its first scan's, usePool): a map is always reused for
// rows with the same entries, all of which each decode writes.
type scanRowPool struct {
	meta *tableMeta
	need map[string]bool
	free []map[string]Value
}

// scan finds the matching rows through the index (or directly by key), reads
// the needed columns, and applies the residual predicate. Indexed scans load
// rows a cursor page at a time; narrow projections fetch fields the index
// cannot load exactly with bounded pipelined HMGETs.
func (e *executor) scan(ctx context.Context, req scanRequest, params []Value) ([]string, []map[string]Value, error) {
	if req.where.none {
		return nil, nil, nil
	}
	if req.meta.isMem {
		return e.scanMem(ctx, req, params)
	}
	if req.hashScan || (req.meta.Live || len(req.meta.PendingCleanup) > 0) && req.where.keys == nil {
		return e.scanBeyondCap(ctx, req, params)
	}
	if req.where.keys != nil && !req.meta.SnapshotOverlay && !(e.store.flexEnabled() && req.meta.Unmanaged) {
		it, fields, _ := e.newScanIter(ctx, req, params)
		fetch := e.store.fetchRows
		if req.meta.KeyRows {
			fetch = e.store.fetchKeyRows
		}
		if fetched, guarded, err := e.store.tryGuardedLivePoint(ctx, req.meta, req.where.keys); guarded {
			if err != nil {
				return nil, nil, err
			}
			return it.keep(req.where.keys, fetched)
		}
		var fetched []aggRow
		var err error
		if read := newUnmanagedPointRead(e.store, req.meta, it.need); read != nil {
			fetched, err = read.read(ctx, req.where.keys)
		} else if snapshotOf(ctx) != nil && snapshotDataID(req.meta.prefix()) != "" {
			fetched, err = e.store.fetchSnapshotVisible(ctx, req.meta, req.where.keys, fields)
		} else {
			fetched, err = fetch(ctx, req.where.keys, fields)
		}
		if err != nil {
			return nil, nil, err
		}
		return it.keep(req.where.keys, fetched)
	}
	it, err := e.openScan(ctx, req, params)
	if err != nil {
		return nil, nil, err
	}
	defer it.close(ctx)
	var keys []string
	var rows []map[string]Value
	for {
		k, r, err := it.next(ctx)
		if errors.Is(err, io.EOF) {
			return keys, rows, nil
		}
		if err != nil {
			return nil, nil, err
		}
		keys, rows = append(keys, k...), append(rows, r...)
	}
}

// scanIter reads the rows of a scan: decodes them and applies the residual
// predicate, a cursor page at a time for a scan through the index.
type scanIter struct {
	preferWideArrow bool
	hashFilter      *arrowHashFilterScan
	hashCursor      *arrowHashCursor
	rowCapacity     int
	livePartition   *livePartitionScan
	liveScan        *liveCollectionScan
	flexUnmanaged   *flexUnmanagedScan
	ordered         *snapshotOrderedScan
	candidates      *snapshotCandidateScan
	delta           *snapshotDeltaScan
	subBudget       *subWork // nil for ordinary SQL
	gpu             *cudaPredicate
	allowPrefetch   bool
	prefetch        *hashPagePrefetch // experimental; joined before cursor cleanup
	projection      *scanProjection   // optional bare-column stream output
	rowIDRanges     *rowIDRanges
	directKeys      []string
	directOffset    int
	diagnostics     *executionDiagnostics
	meta            *tableMeta
	need            map[string]bool
	residual        Expr
	// semiProbes are the residual's decorrelated subqueries (probeSemiJoin)
	// and scalarSites its batched correlated aggregates (probeScalar).
	semiProbes      []*Subquery
	scalarSites     []*scalarProbeSite
	semiProbesReady bool
	reuseSemiKeyset bool
	env             *evalEnv
	cur             *aggCursor

	// fetch holds fields LOAD cannot return exactly. Managed rows can read
	// these from their HASHes in bounded pipelines after each cursor page.
	store *store
	fetch []string
	// hashFetch discovers keys/IDs through Search and adopts authoritative
	// wide HASH replies instead of copying each user field into a second map.
	hashFetch          bool
	unmanagedHashFetch bool // Search owns membership; live HASHes own values/existence
	unmanagedRead      *unmanagedProjectionRead
	unmanagedRowPrefix string // client equivalent of the single-prefix rowKeyFilter
	// ties is set for a scan with a tieSort, which also records the page
	// keep last saw (raw) and which of its rows it kept.
	ties       *tieScan
	raw        []aggRow
	kept       []int
	late       *lateProjection
	skip, left int64
	// rejected is the last decoded row map the residual rejected, which
	// nothing else holds; the next decoded row is written into it (rowMap).
	// replyLayout decodes positional HMGET pages (keepReplies).
	rejected    map[string]Value
	replyLayout *hashReplyLayout
	// pool (scanRequest.rowPool) takes back the row maps keep and
	// keepReplies lent with the previous page (lent), which rowMap reuses:
	// the caller is done with a page when it asks for the next, or closes.
	pool *scanRowPool
	lent []map[string]Value
}

// transientEligible reports whether the scan's pages come straight from keep
// or keepReplies' ordinary decoding, which recycles lent rows; the live,
// unmanaged and ordered readers keep fresh rows.
func (it *scanIter) transientEligible() bool {
	return it.livePartition == nil && it.liveScan == nil && it.flexUnmanaged == nil && it.ordered == nil &&
		it.late == nil && it.ties == nil && it.gpu == nil && it.projection == nil
}

// usePool attaches a transient scan's row pool, when the scan is eligible
// and decodes the same table and columns as the pool's earlier scans.
func (it *scanIter) usePool(p *scanRowPool) {
	if p == nil || !it.transientEligible() {
		return
	}
	if p.meta == nil {
		p.meta, p.need = it.meta, maps.Clone(it.need)
	} else if p.meta != it.meta || !maps.Equal(p.need, it.need) {
		return
	}
	it.pool = p
}

// recycle returns the rows lent with the previous page to the pool.
func (it *scanIter) recycle() {
	it.pool.free = append(it.pool.free, it.lent...)
	clear(it.lent)
	it.lent = it.lent[:0]
}

// newScanIter returns a scanIter for req without a cursor, and the HASH
// fields to read: exactly is set when LOAD reads each of them exactly (see
// loadsExactly).
func (e *executor) newScanIter(ctx context.Context, req scanRequest, params []Value) (it *scanIter, fields []string, exactly bool) {
	if e.diagnostics != nil {
		e.diagnostics.scanObserved.Store(true)
	}
	meta := req.meta
	need := map[string]bool{}
	for k := range req.need {
		need[k] = true
	}
	if req.where.residual != nil {
		columnRefs(req.where.residual, need)
	}
	exactly = true
	for _, c := range meta.scanColumns() {
		if need[c.Name] {
			fields = append(fields, c.field())
			exactly = exactly && loadsExactly(c)
			if c.MissingThrough > 0 {
				fields = append(fields, nullMarker(c.field()))
			}
		}
	}
	it = &scanIter{meta: meta, rowCapacity: req.rowCapacity, need: need, residual: req.where.residual, env: e.newEnv(ctx, meta.types(), params), diagnostics: e.diagnostics}
	if ctx != nil {
		it.subBudget, _ = ctx.Value(subBudgetKey{}).(*subWork)
	}
	it.gpu = e.gpu
	if e.store != nil {
		if direct, ok := e.store.client.(*directRedisClient); ok && direct.hashWide && !direct.wideReadUnavailable.Load() && !e.store.standardArrowProfile && managedRowIDTable(meta) && wideArrowProjection(len(fields), len(meta.Columns)) {
			it.preferWideArrow = true
		}
	}
	return it, fields, exactly
}

// openScan starts a scan through the index (req.where.keys nil) and reads
// its first page.
func (e *executor) openScan(ctx context.Context, req scanRequest, params []Value) (*scanIter, error) {
	if req.livePartition != nil {
		req.where.residual = req.where.original
		it, _, _ := e.newScanIter(ctx, req, params)
		it.livePartition = req.livePartition
		return it, nil
	}
	if req.meta.Live && req.where.keys == nil {
		it, fields, _ := e.newScanIter(ctx, req, params)
		scan, err := (&hashConn{client: e.store.redis(ctx)}).scanKeys(ctx, req.meta.prefix(), "hash")
		if err != nil {
			return nil, err
		}
		it.liveScan = &liveCollectionScan{store: e.store, meta: req.meta, scan: scan, query: req.where.query, fields: fields, seen: map[string]bool{}}
		return it, nil
	}
	if (e.store.flexEnabled() && req.meta.Unmanaged) || req.unmanagedPartition != nil {
		req.where.residual = req.where.original
		it, _, _ := e.newScanIter(ctx, req, params)
		it.flexUnmanaged = &flexUnmanagedScan{store: e.store, meta: req.meta, direct: req.where.keys != nil, pending: req.where.keys, seen: map[string]bool{}}
		it.flexUnmanaged.partition = req.unmanagedPartition
		if it.flexUnmanaged.direct && req.unmanagedPartition == nil {
			it.flexUnmanaged.pointRead = newUnmanagedPointRead(e.store, req.meta, it.need)
		}
		return it, nil
	}
	// Keep the optional anti filter on this scan's binding context. The
	// residual may itself read this table, and that read needs its own plan.
	filterCtx := e.arrowAntiHashFilter(ctx, req)
	factFilter, _ := filterCtx.Value(arrowFactFilterKey{}).(arrowFactFilter)
	// A single immutable managed generation has an exact row directory
	// too. Promote only matching requests so legacy scan selection is intact.
	if !req.meta.SnapshotOverlay && (factFilter.anti || e.arrowFilterAvailable(ctx)) && managedRowIDTable(req.meta) &&
		req.meta.SnapshotRows != nil && len(req.meta.SnapshotSegments) == 0 && snapshotDataID(req.meta.prefix()) != "" &&
		(len(req.sortBy) == 0 || factFilter.anti && arrowAntiHashSortSupported(req.sortBy)) && req.ties == nil && req.limit == nil {
		_, fields, _ := e.newScanIter(ctx, req, params)
		if e.bindArrowHashFilter(filterCtx, req, fields) != nil {
			view := *req.meta
			view.SnapshotOverlay = true
			req.meta = &view
		}
	}
	// Flex's plain-index contract excludes sorted candidates and aggregate
	// cursors. Resolve even single-segment snapshots through exact directories.
	if req.meta.SnapshotOverlay || e.store.flexSnapshotTable(req.meta) {
		if req.visibility != nil && len(req.sortBy) > 0 {
			it, _, exactly := e.newScanIter(ctx, req, params)
			// Both exact directories and index candidates merge ascending row
			// IDs already. Eligible wide scans need no separate ordered reducer.
			if !wideHashFetch(req, it, &aggRequest{loadAll: !exactly}) {
				ordered, err := e.openSnapshotOrdered(ctx, req, params)
				if err != nil {
					return nil, err
				}
				it.ordered = ordered
				if req.late != nil {
					// The ordered merge materializes only globally selected rows.
					it.need = req.late.need
				}
				// Source predicates ran before the merge; never evaluate volatility twice.
				it.residual = nil
				return it, nil
			}
		}
		indexed := req.where.keys == nil && req.where.query != "*" && e.snapshotIndexable(ctx, req.meta) && e.store.paginationCaps(ctx, snapshotSourceIndex(ctx, req.meta))[0] > 0
		if !indexed && req.where.original != nil {
			req.where.residual = req.where.original
		}
		it, fields, _ := e.newScanIter(ctx, req, params)
		if fields == nil {
			fields = []string{}
		}
		it.store, it.fetch = e.store, fields
		if req.where.keys != nil {
			it.directKeys = req.where.keys
		} else if indexed {
			page := snapshotDeltaPage
			// Match the existing single-directory HASH fetch ceiling for an
			// eligible immutable single source. Multi-segment and private
			// sources retain their smaller visibility-merge pages.
			if snapshotHashFetch(req) && len(req.meta.snapshotSegments()) == 1 &&
				!snapshotOwns(ctx, req.meta.prefix()) && req.meta.SnapshotRows != nil {
				page = wideFetchChunk
			}
			if bounds := req.ranges; (req.where.starRange || req.joinIndexRange) && bounds != nil {
				// Discover candidates for a bounded chunk in larger index
				// pages. The HASH compute path still slices those IDs.
				page = max(page, int(min(int64(arrowFilterWindow), bounds.hi-bounds.lo+1)))
			}
			it.candidates = newSnapshotCandidateScan(ctx, e.store, req.meta, req.where.query, fields, page)
			if m, ok := ctx.Value(arrowHashScanMetricsKey{}).(*arrowHashScanMetrics); ok {
				if req.where.starRange {
					m.starRangeIndexScans.Add(1)
				}
				if req.joinIndexRange {
					m.parallelSnowflakeCandidateChunks.Add(1)
				}
			}
			if bounds := req.ranges; bounds != nil && (req.where.starRange || req.joinIndexRange) {
				it.candidates.restrictRange(bounds.lo, bounds.hi)
			}
		} else if req.flexCandidates != nil {
			it.candidates = req.flexCandidates.split("", "~", fields)
		} else {
			candidates, err := openFlexSnapshotCandidates(ctx, e.store, req.meta, req.where.query, fields, req.ranges)
			if err != nil {
				return nil, err
			}
			it.candidates = candidates
			if candidates == nil {
				it.delta = newSnapshotDeltaScan(e.store, req.meta, fields)
				if req.ranges != nil {
					if err := it.delta.seek(ctx, req.ranges.lo, req.ranges.hi); err != nil {
						return nil, err
					}
				}
			}
		}
		// Exact visibility is resolved before fetching the winning HASHes.
		// Simple projections can bind positional HMGET values after that merge,
		// preserving the ordinary path's residual/order/limit restrictions.
		if req.where.keys == nil && snapshotHashFetch(req) {
			it.hashFetch = true
			// Match the existing positional HASH pipeline ceiling for a single
			// committed directory. Multi-segment merge/copy checkpoints keep their
			// smaller pages; no private writer output is admitted here.
			if it.delta != nil && len(it.delta.sources) == 1 && !snapshotOwns(ctx, req.meta.prefix()) && req.meta.SnapshotRows != nil {
				it.delta.pageRows, it.delta.directoryPageRows = wideFetchChunk, wideFetchChunk
			}
		}
		// An internal exact-range caller may bound directory overfetch as well
		// as output pages. This changes only batching: visibility, identity,
		// pin and source checks stay in the existing exact-directory iterator.
		if req.ranges != nil && req.ranges.cap > 0 && it.delta != nil {
			page := int(min(req.ranges.cap, int64(snapshotDeltaPage)))
			it.delta.pageRows, it.delta.directoryPageRows = page, page
		}
		it.hashFilter = e.bindArrowHashFilter(filterCtx, req, fields)
		if it.hashFilter != nil {
			if it.delta != nil && len(it.delta.sources) == 1 {
				limit := arrowFilterWindow
				if req.ranges != nil && req.ranges.cap > 0 {
					limit = int(min(int64(limit), req.ranges.cap))
				}
				it.delta.pageRows, it.delta.directoryPageRows = limit, limit
			}
			if it.candidates != nil && len(it.candidates.sources) == 1 && req.ranges == nil {
				it.candidates.page = max(it.candidates.page, arrowFilterWindow)
			}
		}
		if it.hashFilter != nil || req.need == nil {
			it.hashCursor = e.openArrowHashCursor(ctx, it, req)
		}
		if req.where.completeStreamFactCandidates && it.hashFilter != nil && it.hashCursor == nil && it.candidates != nil {
			it.candidates.preferCompleteSmallJoin()
		}
		return it, nil
	}
	if req.where.keys != nil {
		it, fields, _ := e.newScanIter(ctx, req, params)
		it.store, it.fetch, it.directKeys = e.store, fields, req.where.keys
		it.unmanagedRead = newUnmanagedPointRead(e.store, req.meta, it.need)
		return it, nil
	}

	if bounds := req.ranges; bounds != nil {
		req.ranges = nil
		if bounds.hi < bounds.lo {
			it, _, _ := e.newScanIter(ctx, req, params)
			it.cur = &aggCursor{}
			return it, nil
		}
		return (&rowIDRanges{exec: e, req: req, params: params, lo: bounds.lo, hi: bounds.hi, cap: bounds.cap, configured: bounds.configured}).open(ctx)
	}
	it, fields, exactly := e.newScanIter(ctx, req, params)
	meta := req.meta
	arrowSelected := ctx.Value(arrowHashScanKey{}) != nil
	arrowManaged := arrowSelected && managedRowIDTable(meta) && snapshotOf(ctx) != nil &&
		snapshotDataID(meta.prefix()) != "" && req.ties == nil
	ar := &aggRequest{
		meta:      meta,
		index:     meta.index(),
		query:     req.where.query,
		rowFilter: meta.rowFilter(),
		sortBy:    req.sortBy,
		limit:     req.limit,
	}
	if e.store.flexEnabled() {
		ar.load = append([]string{"__key", rowIDField}, fields...)
		ar.width = len(ar.load)
		cur, err := e.store.openRangeReader(ctx, ar)
		if err != nil {
			return nil, err
		}
		it.cur = cur
		return it, nil
	}
	if !arrowManaged && !meta.KeyRows && !exactly && len(it.need)*2 <= len(meta.Columns) {
		// Keep narrow projections narrow even when a SORTABLE value rounds
		// in the index. Require at least half the columns to be omitted to
		// justify the extra pipeline round trips. Wider projections and
		// adopted HASHes retain LOAD *.
		fields = nil
		for _, c := range meta.scanColumns() {
			if !it.need[c.Name] {
				continue
			}
			dst := &fields
			if !loadsExactly(c) {
				dst = &it.fetch
			}
			*dst = append(*dst, c.field())
			if c.MissingThrough > 0 {
				*dst = append(*dst, nullMarker(c.field()))
			}
		}
		it.store = e.store
	}
	if !meta.KeyRows && (exactly || len(it.fetch) > 0) {
		ar.load = append([]string{"__key", rowIDField}, fields...)
		ar.width = len(ar.load) + len(it.fetch)
	} else {
		// A table with KeyRows has no field that every row has, so its rows
		// are read whole: a row deleted after the index matched it then has
		// no field at all.
		ar.load, ar.loadAll = []string{"__key"}, true
		ar.width = len(meta.Columns) + 2
		if meta.SnapshotSourceKey {
			ar.width++
		}
	}
	// Wide application HASHes must not ship every field for a narrow full
	// scan. Search still owns membership; native projected reads retain exact
	// live values, existence and the all-NULL/ACL fallback. Keep the one-stage
	// source for broad projections and small schemas.
	narrowUnmanaged := len(meta.Columns) >= 64 && len(it.need)*2 <= len(meta.Columns)
	if meta.Unmanaged && (arrowSelected || req.where.query != "*" || narrowUnmanaged) && len(req.sortBy) == 0 && req.ties == nil && req.late == nil {
		it.store, it.unmanagedHashFetch = e.store, true
		it.unmanagedRead = newUnmanagedProjectionRead(e.store, meta, it.need)
		if arrowSelected && it.unmanagedRead == nil {
			it.unmanagedRead = &unmanagedProjectionRead{store: e.store}
		}
		ar.load, ar.loadAll, ar.hashFetch = []string{"__key"}, false, true
		if req.aggregateInputs && it.unmanagedRead != nil && len(it.unmanagedRead.fields) > 0 {
			ar.aggregateInputs = true
			ar.unmanagedKeys = true
			ar.width = len(it.unmanagedRead.fields) + 1
			// Only an exact single-prefix source can move this key predicate.
			// NUL prefixes retain Search matching and its legacy prefix behavior.
			if len(meta.UnmanagedPrefixes) == 1 && meta.UnmanagedPrefixes[0] == meta.prefix() && !strings.ContainsRune(meta.prefix(), 0) && ar.rowFilter == rowKeyFilter(meta.prefix()) {
				it.unmanagedRowPrefix = meta.prefix()
				ar.rowFilter = ""
			}
		}
	}
	if req.authoritative || arrowManaged {
		it.store, it.fetch, it.hashFetch = e.store, append(fields, it.fetch...), true
		ar.load, ar.loadAll, ar.hashFetch = []string{"__key", rowIDField}, false, true
	}
	if wideHashFetch(req, it, ar) {
		it.store, it.fetch, it.hashFetch = e.store, fields, true
		ar.load, ar.loadAll, ar.hashFetch = []string{"__key", rowIDField}, false, true
	}
	if req.ties != nil {
		it.ties = &tieScan{tieSort: req.ties, store: e.store, ar: ar}
		if ar.limit != nil {
			ar.limit = it.ties.windowLimit(*ar.limit)
		}
	}
	if !arrowSelected && len(req.aggregateProjection) > 0 && len(req.sortBy) == 0 && req.limit == nil && !e.store.flexEnabled() && ar.managedRawReply() && len(ar.listLengths) == 0 {
		ar.inputs = newManagedInputLayout(it, req.aggregateProjection)
		if ar.inputs != nil && len(ar.inputs.fields) > managedInputMaxCells/ar.pageRows() {
			ar.inputs = nil
		}
	}
	cur, err := e.store.openAggregate(ctx, ar)
	if err != nil {
		return nil, err
	}
	it.cur = cur
	if req.late != nil {
		it.late, it.store = req.late, e.store
		it.skip, it.left = req.late.offset, req.late.limit
	}
	if it.ties != nil && ar.limit != nil {
		if err := it.readWindow(ctx); err != nil {
			it.close(ctx)
			return nil, err
		}
	}
	return it, nil
}

// next returns the matching rows of the next cursor page, which may be
// none, and their keys; io.EOF after the last page.
func (it *scanIter) next(ctx context.Context) ([]string, []map[string]Value, error) {
	if it.preferWideArrow {
		ctx = context.WithValue(ctx, arrowWideHashProjectionKey{}, true)
	}
	if it.late != nil && it.left == 0 {
		it.close(ctx)
		return nil, nil, io.EOF
	}
	var keys []string
	var rows []map[string]Value
	var err error
	if it.ties != nil {
		keys, rows, err = it.nextInOrder(ctx)
	} else {
		keys, rows, err = it.nextPage(ctx)
	}
	if errors.Is(err, io.EOF) && it.rowIDRanges != nil {
		ranges := it.rowIDRanges
		it.close(ctx)
		next, openErr := ranges.open(ctx)
		if openErr != nil {
			return nil, nil, openErr
		}
		projection, allowPrefetch, pool := it.projection, it.allowPrefetch, it.pool
		*it = *next
		it.projection = projection
		it.allowPrefetch = allowPrefetch
		it.usePool(pool)
		// Return an empty page; the caller's iteration loop advances again without
		// recursion even across arbitrarily sparse/empty ranges.
		return nil, nil, nil
	}
	if err != nil || it.late == nil {
		return keys, rows, err
	}
	return it.materialize(ctx, keys)
}

// checkReadiness preserves the existing stale-prefix error when DDL removed
// the index. A failed page is discarded and its cursor is always closed.
func (it *scanIter) checkReadiness(ctx context.Context) error {
	if it.rowIDRanges == nil {
		return nil
	}
	st := it.rowIDRanges.exec.store
	err := st.checkRangeReadiness(ctx, it.meta.index())
	if err != nil {
		if ctx.Err() == nil {
			if stale := st.checkKeys(ctx, it.meta, false); stale != nil {
				err = stale
			}
		}
		it.close(ctx)
	}
	return err
}

// nextPage is next in the index's order.
func (it *scanIter) nextPage(ctx context.Context) ([]string, []map[string]Value, error) {
	if it.livePartition != nil {
		keys, rows, err := it.livePartition.next(ctx)
		if err != nil {
			return nil, nil, err
		}
		return it.keep(keys, rows)
	}
	if it.liveScan != nil {
		keys, rows, err := it.liveScan.next(ctx)
		if err != nil {
			return nil, nil, err
		}
		return it.keep(keys, rows)
	}
	if it.flexUnmanaged != nil {
		keys, rows, err := it.flexUnmanaged.next(ctx)
		if err != nil {
			return nil, nil, err
		}
		return it.keep(keys, rows)
	}
	if it.ordered != nil {
		keys, rows, err := it.ordered.next(ctx)
		if err != nil {
			return nil, nil, err
		}
		return it.keep(keys, rows)
	}
	if it.allowPrefetch && it.gpu == nil && it.hashFetch && len(it.need) >= 64 && it.projection != nil && it.projection.consumeHash != nil &&
		it.directKeys == nil && it.ties == nil && it.late == nil &&
		it.hasHashLookahead() {
		return it.nextPrefetchedHash(ctx)
	}
	if it.hashCursor != nil && it.hashFilter != nil && it.projection == nil {
		keys, rows, err := it.hashCursor.filter(ctx, it)
		if err == nil || it.hashCursor.begun || !arrowCursorUnavailable(err) {
			return keys, rows, err
		}
		it.hashCursor = nil
	}
	if it.hashFilter != nil && it.projection == nil && (it.delta != nil || it.candidates != nil) {
		next := it.delta.nextKeys
		if it.candidates != nil {
			next = it.candidates.nextKeys
		}
		logical, physical, err := next(ctx)
		if err != nil {
			return nil, nil, err
		}
		keys, values, err := it.hashFilter.fetch(ctx, logical, physical, it.meta.prefix())
		if errors.Is(err, errArrowComputeUnavailable) {
			// A HFILTER result is private until the whole page succeeds.
			// Read the same winning versions with the ordinary residual and
			// join checks, and leave future pages on that path.
			it.hashFilter, it.hashCursor = nil, nil
			rows, err := it.store.fetchSnapshotPhysical(ctx, physical, it.fetch)
			if err != nil {
				return nil, nil, err
			}
			for i, row := range rows {
				if row == nil || row[rowIDField] != strings.TrimPrefix(logical[i], it.meta.prefix()) {
					return nil, nil, errorf(adbc.StatusIO, "snapshot directory references a missing or invalid row")
				}
				if row[snapshotDeletedField] == "1" {
					rows[i] = nil
				}
			}
			return it.keep(logical, rows)
		}
		if err != nil {
			return nil, nil, err
		}
		return it.keepReplies(keys, it.hashFilter.fields, values)
	}
	if it.candidates != nil {
		if it.hashFetch && it.projection != nil && it.projection.consumeHash != nil {
			keys, physical, err := it.candidates.nextKeys(ctx)
			if err != nil {
				return nil, nil, err
			}
			return it.nextSnapshotHashValues(ctx, keys, physical)
		}
		if it.candidates.fields != nil {
			keys, fields, values, err := it.candidates.nextReplies(ctx)
			if err != nil {
				return nil, nil, err
			}
			return it.keepReplies(keys, fields, values)
		}
		keys, rows, err := it.candidates.next(ctx)
		if err != nil {
			return nil, nil, err
		}
		return it.keep(keys, rows)
	}
	if it.delta != nil {
		if it.hashFetch && it.projection != nil && it.projection.consumeHash != nil {
			keys, physical, err := it.delta.nextKeys(ctx)
			if err != nil {
				return nil, nil, err
			}
			return it.nextSnapshotHashValues(ctx, keys, physical)
		}
		if it.delta.fields != nil {
			keys, fields, values, err := it.delta.nextReplies(ctx)
			if err != nil {
				return nil, nil, err
			}
			return it.keepReplies(keys, fields, values)
		}
		keys, rows, err := it.delta.next(ctx)
		if err != nil {
			return nil, nil, err
		}
		return it.keep(keys, rows)
	}
	if it.directKeys != nil {
		if it.directOffset == len(it.directKeys) {
			return nil, nil, io.EOF
		}
		end := min(it.directOffset+pipelineChunk, len(it.directKeys))
		keys := it.directKeys[it.directOffset:end]
		if rows, guarded, err := it.store.tryGuardedLivePoint(ctx, it.meta, keys); guarded {
			if err != nil {
				return nil, nil, err
			}
			it.directOffset = end
			return it.keep(keys, rows)
		}
		// An eligible managed read sends both lease checks in its row-read
		// pipeline (fetchSnapshotVisibleLeased); every other read checks
		// before and after, as the read itself may not.
		pipelined := it.unmanagedRead == nil && it.store.arrowHashConnection(ctx, keys) == nil && it.store.directReadLeasePipelined(ctx, it.meta, keys, it.fetch)
		if !pipelined {
			if err := it.store.checkKeys(ctx, it.meta, false); err != nil {
				return nil, nil, err
			}
		}
		fetch := it.store.fetchRows
		if it.meta.KeyRows {
			fetch = it.store.fetchKeyRows
		}
		var rows []aggRow
		var err error
		proven := false
		if it.unmanagedRead != nil {
			rows, err = it.unmanagedRead.read(ctx, keys)
		} else if pipelined {
			rows, proven, err = it.store.fetchSnapshotVisibleLeased(ctx, it.meta, keys, it.fetch)
		} else if snapshotOf(ctx) != nil && snapshotDataID(it.meta.prefix()) != "" {
			rows, err = it.store.fetchSnapshotVisible(ctx, it.meta, keys, it.fetch)
		} else {
			rows, err = fetch(ctx, keys, it.fetch)
		}
		if err != nil {
			return nil, nil, err
		}
		if !proven {
			if err := it.store.checkKeys(ctx, it.meta, false); err != nil {
				return nil, nil, err
			}
		}
		it.directOffset = end
		return it.keep(keys, rows)
	}

	if it.cur != nil && it.cur.inputs != nil {
		return it.nextManagedInputs(ctx)
	}

	if err := it.checkReadiness(ctx); err != nil {
		return nil, nil, err
	}
	var page []aggRow
	var keys []string
	var err error
	if it.cur.keyOnly {
		keys, err = it.cur.nextKeys(ctx)
	} else {
		page, err = it.cur.next(ctx)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, nil, err
	}
	if checkErr := it.checkReadiness(ctx); checkErr != nil {
		return nil, nil, checkErr
	}
	if err != nil {
		return nil, nil, err
	}
	if !it.cur.keyOnly {
		keys = make([]string, len(page))
	}
	for i, r := range page {
		if !it.unmanagedHashFetch && !it.exists(r) {
			page[i] = nil // deleted after the index matched it
			continue
		}
		keys[i] = r["__key"]
		if it.unmanagedHashFetch && !unmanagedSourceKey(keys[i]) {
			return nil, nil, errorf(adbc.StatusInvalidArgument, "unmanaged index contains a key overlapping driver storage")
		}
	}
	if it.unmanagedHashFetch {
		if it.unmanagedRowPrefix != "" {
			kept := keys[:0]
			for _, key := range keys {
				if !strings.HasPrefix(key, it.unmanagedRowPrefix) {
					return nil, nil, errorf(adbc.StatusInvalidState, "unmanaged source index returned a key outside its registered prefix")
				}
				if unmanagedSearchRowKey(it.unmanagedRowPrefix, key) {
					kept = append(kept, key)
				}
			}
			keys = kept
		}
		if it.unmanagedRead != nil && it.projection != nil && it.projection.consumeUnmanaged != nil {
			inputs, err := it.unmanagedRead.readInputs(ctx, keys)
			if err != nil {
				return nil, nil, err
			}
			if it.diagnostics != nil {
				it.diagnostics.processed.Add(int64(len(inputs)))
			}
			var matched int64
			for i, input := range inputs {
				if input.values == nil && input.row == nil {
					continue
				}
				if err := cancelled(ctx); err != nil {
					return nil, nil, err
				}
				if input.values != nil {
					err = it.projection.consumeUnmanaged(keys[i], input.values)
				} else {
					err = it.projection.consume(input.row)
				}
				if err != nil {
					return nil, nil, err
				}
				matched++
			}
			if it.diagnostics != nil {
				it.diagnostics.matched.Add(matched)
			}
			return nil, nil, nil
		}
		var fetched []aggRow
		var err error
		if it.unmanagedRead != nil {
			fetched, err = it.unmanagedRead.read(ctx, keys)
		} else {
			fetched, err = it.store.fetchKeyRows(ctx, keys, nil)
		}
		if err != nil {
			return nil, nil, err
		}
		return it.keep(keys, fetched)
	}
	if it.projection != nil && it.projection.consumeHash != nil && (it.hashFetch || it.projection.hashExclusive) {
		return it.nextHashValues(ctx, keys)
	}
	if len(it.fetch) > 0 || it.hashFetch {
		// fetchRows includes __rowid, so a row deleted between the cursor
		// lookup and HMGET is skipped, including rows with all NULL values.
		chunk := pipelineChunk
		if it.hashFetch {
			chunk = wideFetchChunk
		}
		fetched, err := it.store.fetchRowsChunk(ctx, keys, it.fetch, chunk)
		if err != nil {
			return nil, nil, err
		}
		for i, raw := range fetched {
			if page[i] == nil || raw == nil {
				page[i] = nil
				continue
			}
			if it.hashFetch {
				// The cursor has only the key, ID and sort aliases. Preserve
				// that metadata, but take the current HASH's ID and values.
				for f, v := range page[i] {
					if f != rowIDField {
						raw[f] = v
					}
				}
				page[i] = raw
			} else {
				for f, v := range raw {
					page[i][f] = v
				}
			}
		}
	}
	return it.keep(keys, page)
}

// wideHashFetch limits the measured retrieval strategy to wide managed scans
// that would otherwise LOAD every HASH field. Indexes or exact snapshot
// directories own discovery and ordering; no keys are guessed. Other SQL
// operators keep their path.
// Snapshot directories/candidates already resolve the winning physical HASH.
// Positional projection therefore needs no minimum width or LOAD * proof.
// newScanProjection still admits only supported simple output expressions.
func snapshotHashFetch(req scanRequest) bool {
	if !managedRowIDTable(req.meta) || req.where.residual != nil ||
		req.ties != nil || req.late != nil || req.limit != nil {
		return false
	}
	return len(req.sortBy) == 0 || len(req.sortBy) == 1 &&
		req.sortBy[0].field == rowIDField && !req.sortBy[0].desc
}

func wideHashFetch(req scanRequest, it *scanIter, ar *aggRequest) bool {
	if it.preferWideArrow {
		return false
	}
	if !ar.loadAll || !managedRowIDTable(req.meta) || len(it.need) < 64 ||
		len(it.need)*2 <= len(req.meta.Columns) || req.where.residual != nil ||
		req.ties != nil || req.late != nil || req.limit != nil {
		return false
	}
	return len(req.sortBy) == 0 || len(req.sortBy) == 1 &&
		req.sortBy[0].field == rowIDField && !req.sortBy[0].desc
}

// exists reports whether a row read through the index still existed when
// it was read: a row HASH always has __rowid, and in a table with KeyRows,
// which LOAD * reads whole, it has some field (Redis deletes an empty
// HASH). Fields named __key and __sort… are the index's, not the HASH's.
func (it *scanIter) exists(r aggRow) bool {
	if !it.meta.KeyRows {
		_, ok := r[rowIDField]
		return ok
	}
	for f := range r {
		if f != "__key" && !strings.HasPrefix(f, "__sort") {
			return true
		}
	}
	return false
}

// close deletes the scan's cursor, if it is still open.
func (it *scanIter) close(ctx context.Context) {
	if it.livePartition != nil {
		it.livePartition.close()
	}
	if it.liveScan != nil {
		it.liveScan.close()
	}
	if it.flexUnmanaged != nil {
		it.flexUnmanaged.close()
	}
	if it.ordered != nil {
		it.ordered.close(ctx)
		it.ordered = nil
	}
	it.delta = nil
	it.candidates = nil
	it.rejected = nil
	if it.pool != nil {
		it.recycle()
		it.pool = nil
	}
	it.lent = nil
	if it.prefetch != nil {
		it.prefetch.close()
		it.prefetch = nil
	}
	if it.cur != nil {
		it.cur.close(ctx)
	}
}

// keep decodes fetched rows, skipping nil ones, and returns those the
// residual predicate accepts, with their keys. A stream projection instead
// places output rows in projection.rows; only its stream reader consumes it.
func (it *scanIter) keep(keys []string, fetched []aggRow) ([]string, []map[string]Value, error) {
	if it.diagnostics != nil {
		it.diagnostics.processed.Add(int64(len(fetched)))
	}
	if it.gpu != nil {
		return it.keepCUDA(keys, fetched)
	}
	outKeys := make([]string, 0, len(keys))
	var rows []map[string]Value
	if it.projection == nil {
		rows = make([]map[string]Value, 0, len(keys))
	}
	if it.ties != nil {
		it.raw, it.kept = fetched, it.kept[:0]
	}
	// Decorrelated EXISTS / IN conjuncts of the residual read the inner
	// groups of the whole page at once (probeSemiJoin), and correlated
	// scalar aggregates the groups of its keys (probeScalar), before rows
	// are kept.
	var decoded []map[string]Value
	lend := false
	if it.pageProbes() {
		decoded = make([]map[string]Value, len(fetched))
		page := make([]map[string]Value, 0, len(fetched))
		for i, raw := range fetched {
			if raw == nil {
				continue
			}
			vals, err := decodeRowCapacity(it.meta, raw, it.need, it.rowCapacity)
			if err != nil {
				return nil, nil, err
			}
			decoded[i] = vals
			page = append(page, vals)
		}
		for _, sq := range it.semiProbes {
			it.env.exec.probeSemiJoin(it.env.ctx, sq, page, it.env.types)
		}
		for _, site := range it.scalarSites {
			it.env.exec.probeScalar(it.env.ctx, site, page, it.env)
		}
	} else {
		it.recordSemiKeysetPage(len(fetched), false)
		if it.pool != nil && it.transientEligible() {
			lend = true
			it.recycle()
		}
	}
	for i, raw := range fetched {
		if raw == nil {
			if !it.meta.Unmanaged && !it.meta.Live && snapshotOf(it.env.ctx) != nil && it.cur != nil {
				return nil, nil, errorf(adbc.StatusIO, "a row from the published snapshot cursor disappeared")
			}
			continue
		}
		if err := cancelled(it.env.ctx); err != nil {
			return nil, nil, err
		}
		if it.projection != nil {
			if it.projection.predicate != nil {
				p := it.projection
				if p.predicateRow == nil {
					p.predicateRow = make([]Value, p.width)
				}
				if err := p.decodeInto(raw, p.predicateRow); err != nil {
					return nil, nil, err
				}
				matched, err := p.predicate.matches()
				if err != nil {
					return nil, nil, invalidArg(err)
				}
				if !matched {
					continue
				}
				if p.consumeMatched != nil {
					if err := p.consumeMatched(); err != nil {
						return nil, nil, err
					}
				} else {
					p.rows = append(p.rows, append([]Value(nil), p.predicateRow...))
				}
				outKeys = append(outKeys, keys[i])
				continue
			}
			if consume := it.projection.consume; consume != nil {
				if err := consume(raw); err != nil {
					return nil, nil, err
				}
				outKeys = append(outKeys, keys[i])
				continue
			}
			row, err := it.projection.decode(raw)
			if err != nil {
				return nil, nil, err
			}
			it.projection.rows = append(it.projection.rows, row)
			outKeys = append(outKeys, keys[i])
			continue
		}
		if it.subBudget != nil {
			if err := it.subBudget.input(raw, len(it.need)); err != nil {
				return nil, nil, err
			}
		}
		var vals map[string]Value
		if decoded != nil {
			vals = decoded[i]
		} else {
			vals = it.rowMap()
			if err := decodeRowInto(it.meta, raw, it.need, vals); err != nil {
				return nil, nil, err
			}
		}
		if it.residual != nil {
			it.env.row = vals
			ok, err := it.env.eval(it.residual)
			if err != nil {
				return nil, nil, invalidArg(err)
			}
			if b, valid := truthy(ok); !valid || !b {
				if decoded == nil {
					// Only this loop saw the map: the next row reuses it.
					it.rejected = vals
				}
				continue
			}
		}
		outKeys = append(outKeys, keys[i])
		rows = append(rows, vals)
		if it.ties != nil {
			it.kept = append(it.kept, i)
		}
	}
	if lend {
		it.lent = append(it.lent, rows...)
	}
	if it.diagnostics != nil {
		it.diagnostics.matched.Add(int64(len(outKeys)))
	}
	return outKeys, rows, nil
}

// loadsExactly reports whether LOAD @field returns a column's stored value.
// LOAD reads SORTABLE attributes from the index's sorting vector, where
// numbers are doubles printed with 12 significant digits: strings (stored
// UNF) and integers below 2^53 survive, other numbers must be read from the
// HASH, as must strings cut at a NUL byte (see tags.go).
// Unindexed fields are always read from the HASH.
func loadsExactly(c columnMeta) bool {
	if c.PlainIndex {
		return false
	}
	if !simpleName(c.field()) {
		return false
	}
	if !c.Indexed {
		return true
	}
	switch c.Type.Kind {
	case KindString:
		return c.sortsExactly()
	case KindBool, KindInt16, KindInt32, KindDate, KindTime:
		return true
	}
	return false
}

// scanMem filters an in-memory relation.
func (e *executor) scanMem(ctx context.Context, req scanRequest, params []Value) ([]string, []map[string]Value, error) {
	source := req.meta.memRows()
	if req.meta.group != nil {
		rows, err := e.groupedRows(ctx, req.meta.group, params)
		if err != nil {
			return nil, nil, err
		}
		source = rows
	}
	if req.meta.sourceKeys != nil {
		source = cloneMemRows(source)
	}
	if req.meta.lazy != nil {
		rows, err := e.lazyRows(ctx, req.meta, params)
		if err != nil {
			return nil, nil, err
		}
		source = rows
	}
	if req.meta.view != nil {
		need := maps.Clone(req.need)
		if need == nil {
			need = map[string]bool{}
		}
		if req.where.residual != nil {
			// The residual is re-checked on the view's rows below.
			columnRefs(req.where.residual, need)
		}
		rows, err := e.runView(ctx, req.meta.view, req.where.residual, need, params)
		if err != nil {
			return nil, nil, err
		}
		source = rows
	}
	if req.meta.join != nil {
		ctx = e.withProjectedJoinedExistsDemand(ctx, req.meta, req.where.residual)
		need := maps.Clone(req.need)
		if need == nil {
			need = map[string]bool{}
		}
		if req.where.residual != nil {
			columnRefs(req.where.residual, need)
		}
		// A large snowflake streams its fact instead of materializing every
		// intermediate join (TPC-H Q7/Q8/Q9 derived tables). The residual
		// below is re-checked on its rows as on runJoin's.
		joined, streamed, err := e.snowflakeJoinRows(ctx, req.meta.join, need, params)
		if err != nil {
			return nil, nil, err
		}
		if !streamed {
			if joined, err = e.runJoin(ctx, req.meta.join, need, params); err != nil {
				return nil, nil, err
			}
		}
		source = joined
	}
	if req.where.residual == nil {
		return req.meta.sourceKeys, source, nil
	}
	env := e.newEnv(ctx, req.meta.types(), params)
	// Decorrelated EXISTS / IN conjuncts read the inner groups of a page of
	// rows at once (probeSemiJoin), as scanned pages do (scanIter.keep). A
	// join's rows are filtered here (TPC-H Q21).
	probes := semiProbeSubqueries(req.where.residual)
	sites := scalarProbeSites(req.where.residual)
	reused := e.reuseJoinedScalarAverage(ctx, req.meta.join, req.where.residual, source, env)
	if reused == nil {
		reused = e.reuseJoinedScalarMinimum(ctx, req.meta.join, req.where.residual, source, env)
	}
	if reused != nil && len(sites) == 1 && sites[0].sq == reused {
		sites = nil
	}
	// Every outer key is known here. With Flex, a semi-join built whole for
	// Flex alone reads only these keys' inner rows when that costs less
	// (semijoin_flex_keyed.go, TPC-H Q21). Otherwise, one with more distinct
	// keys than probing pays for is built once instead (#662).
	projected := e.projectedSemiWitnesses(ctx, probes, source)
	e.flexKeyedSemiJoins(ctx, probes, source, env.types)
	for _, sq := range probes {
		if !projected[sq] {
			e.wholeBuildByCost(ctx, sq, source, env.types)
		}
	}
	var keys []string
	var rows []map[string]Value
	for i, r := range source {
		if err := cancelled(ctx); err != nil {
			return nil, nil, err
		}
		if (len(probes) > 0 || len(sites) > 0) && i%semiProbePage == 0 {
			page := source[i:min(i+semiProbePage, len(source))]
			for _, sq := range probes {
				if !projected[sq] {
					e.probeSemiJoin(ctx, sq, page, env.types)
				}
			}
			for _, site := range sites {
				e.probeScalar(ctx, site, page, env)
			}
		}
		env.row = r
		ok, err := env.eval(req.where.residual)
		if err != nil {
			return nil, nil, invalidArg(err)
		}
		if b, valid := truthy(ok); valid && b {
			rows = append(rows, r)
			if req.meta.sourceKeys != nil {
				keys = append(keys, req.meta.sourceKeys[i])
			}
		}
	}
	return keys, rows, nil
}

// ---- SELECT ----

func (e *executor) runSelect(ctx context.Context, plan *selectPlan, params []Value) ([][]Value, error) {
	if e.gpuRequested {
		finish, err := e.beginCUDA(ctx, plan)
		if err != nil {
			return nil, err
		}
		defer finish()
	}
	// Once for each subquery run, set operation branch, grouping set and
	// recursive step too.
	if err := cancelled(ctx); err != nil {
		return nil, err
	}
	if plan.recursive != nil {
		meta, err := e.runRecursive(ctx, plan.recursive)
		if err != nil {
			return nil, err
		}
		mem := meta.memRows()
		rows := make([][]Value, len(mem))
		for r, m := range mem {
			rows[r] = make([]Value, len(meta.Columns))
			for i, c := range meta.Columns {
				rows[r][i] = m[c.Name]
			}
		}
		return rows, nil
	}
	if plan.noRows {
		// LIMIT 0, or a HAVING or QUALIFY that is never true (see empty.go).
		return nil, nil
	}
	if plan.distinct {
		return e.runDistinct(ctx, plan, params)
	}
	if plan.setop != nil {
		return e.runSetOp(ctx, plan, params)
	}
	if plan.grouping != nil {
		return e.runGroupingSets(ctx, plan, params)
	}
	if plan.meta == nil {
		return e.selectWithoutTable(ctx, plan, params)
	}
	if plan.aggregate {
		return e.selectAggregate(ctx, plan, params)
	}
	if rows, handled, err := e.tryArrowSegmentTopK(ctx, plan, params); handled {
		return rows, err
	}
	if rows, handled, err := e.selectOrderedPrefix(ctx, plan, params); handled {
		return rows, err
	}
	sc, err := e.prepareScan(ctx, plan, params)
	if err != nil {
		return nil, err
	}
	if rows, handled, err := e.parallelSelectTopK(ctx, plan, sc, params); handled {
		return rows, err
	}
	if rows, handled, err := e.selectTopK(ctx, plan, sc, params); handled {
		return rows, err
	}
	return e.selectScanned(ctx, plan, sc, params)
}

// selectScan is how a SELECT on one table reads its rows (prepareScan).
type selectScan struct {
	req  scanRequest
	caps [2]int64
	// indexSort is set when the rows come in ORDER BY order (or insertion
	// order, without ORDER BY) from the index, and pushLimit when LIMIT
	// and OFFSET run there too.
	indexSort bool
	pushLimit bool
}

// prepareScan plans how a SELECT on one table (not an aggregate) reads its
// rows: what the index matches, the columns to read, and whether the index
// sorts and limits them.
func (e *executor) prepareScan(ctx context.Context, plan *selectPlan, params []Value) (selectScan, error) {
	meta := plan.meta
	// A committed single generation has the same exact directory/identity
	// guarantees as an overlay. Reuse that reader for ordinary row-local scans,
	// avoiding bounded Search cursors and repeated capability/readiness probes.
	// Only the request's copy changes; persisted descriptors and plans stay intact.
	// Flex mode already reads such a baseline through exact directories, and an
	// overlay there drops its Search terms (snapshotIndexable), so a filtered
	// scan would read every row instead of its complete candidates (#831).
	if snapshotOf(ctx) != nil && !e.store.flexEnabled() && meta.SnapshotRows != nil && !meta.SnapshotOverlay &&
		len(meta.SnapshotSegments) == 0 && managedRowIDTable(meta) && !snapshotOwns(ctx, meta.prefix()) &&
		len(meta.PendingCleanup) == 0 && plan.streamable() && len(plan.order) == 0 && plan.sel.Limit == nil {
		copy := *meta
		copy.SnapshotOverlay = true
		meta = &copy
	}
	wp, err := e.planWhere(ctx, plan.sel.Where, meta, params)
	if err != nil {
		return selectScan{}, err
	}
	var caps [2]int64
	if !meta.isMem && wp.keys == nil {
		caps = e.store.paginationCaps(ctx, snapshotSourceIndex(ctx, meta))
	}
	req := scanRequest{meta: meta, where: wp, need: maps.Clone(plan.extraNeed), dependencies: plan.extraNeed}
	if req.need == nil {
		req.need = map[string]bool{}
	}
	for _, it := range plan.items {
		columnRefs(it.expr, req.need)
	}
	if plan.qualify != nil {
		columnRefs(plan.qualify, req.need)
	}
	if (meta.Live || len(meta.PendingCleanup) > 0) && wp.keys == nil && !meta.isMem {
		for _, o := range plan.order {
			columnRefs(o.expr, req.need)
		}
		req.hashScan = true
		req.where.residual = plan.sel.Where
		sc := selectScan{req: req, caps: caps, indexSort: len(plan.order) == 0}
		e.recordSelectPlan(plan, sc)
		return sc, nil
	}

	if meta.SnapshotOverlay {
		for _, o := range plan.order {
			columnRefs(o.expr, req.need)
		}
	}

	// ORDER BY on indexed columns sorts inside the index; anything else is
	// sorted by the driver after fetching.
	indexSort := wp.keys == nil && !meta.isMem && !e.store.flexEnabled()
	if meta.Live && len(plan.order) > 0 {
		indexSort = false
	}
	var orderVisibility []snapshotIndexQuery
	var nullOrderCols []columnMeta
	var sortCols []columnMeta
	for _, o := range plan.order {
		c, ok := o.expr.(*ColumnRef)
		if !ok {
			// RediSearch always sorts missing values last.
			indexSort = false
			break
		}
		col, ok := meta.column(c.Name)
		// Rows that read a missing value have no index entry to sort on,
		// strings cut at a NUL byte sort on what is left, and NaNs tie with
		// +Infinity. Values the index rounds to the same double are sorted
		// again by the scan (see ties.go).
		if !ok || !col.Indexed || col.MissingThrough > 0 || !col.sortsExactly() {
			indexSort = false
			break
		}
		if col.Nullable && (o.nullsFirst || o.desc && !o.nullsLast) {
			if wp.none || !e.snapshotNullOrderEligible(ctx, meta, col) {
				indexSort = false
				break
			}
			nullOrderCols = append(nullOrderCols, col)
		}
		req.sortBy = append(req.sortBy, sortKey{field: col.field(), desc: o.desc})
		sortCols = append(sortCols, col)
	}
	if indexSort && !wp.none {
		for _, col := range nullOrderCols {
			queries, absent, err := e.snapshotOrderNoNulls(ctx, meta, col, wp.query, orderVisibility)
			if err != nil {
				return selectScan{}, err
			}
			if !absent {
				indexSort = false
				break
			}
			orderVisibility = queries
		}
	}
	if snapshotOf(ctx) != nil && meta.SnapshotRows != nil && indexSort && len(plan.order) > 0 && !wp.none {
		if meta.SnapshotOverlay && orderVisibility == nil {
			// Nonempty private outputs have no final index yet. Establish the
			// existing immutable-source proof before probing Search capacity.
			var ok bool
			orderVisibility, ok, err = e.snapshotIndexQueries(ctx, meta)
			if err != nil {
				return selectScan{}, err
			}
			if !ok {
				indexSort = false
			} else if orderVisibility == nil {
				orderVisibility = []snapshotIndexQuery{}
			}
		}
		if indexSort && (!meta.SnapshotOverlay || len(orderVisibility) > 0) {
			caps, err = e.store.snapshotSortCap(ctx, snapshotSourceIndex(ctx, meta), caps)
			if err != nil {
				return selectScan{}, err
			}
		}
		if indexSort && !meta.SnapshotOverlay && caps[1] < maxAggLimit {
			// A single immutable baseline has the same exact directory as an
			// overlay. Reuse its cap-independent path only when needed; retain
			// the ordinary index fast path under the standard unlimited cap.
			copy := *meta
			copy.SnapshotOverlay = true
			meta, req.meta = &copy, &copy
			for _, o := range plan.order {
				columnRefs(o.expr, req.need)
			}
		}
	}
	if !indexSort {
		req.sortBy = nil
		for _, o := range plan.order {
			columnRefs(o.expr, req.need)
		}
	} else if len(sortCols) > 0 {
		req.ties = newTieSort(sortCols, plan.order)
	}
	if len(plan.order) == 0 && wp.keys == nil && !meta.isMem {
		// Implicit insertion order. Rows identified by their keys have none:
		// they come in the index's order.
		if !meta.KeyRows && !e.store.flexEnabled() {
			req.sortBy = []sortKey{{field: rowIDField}}
		}
		indexSort = true
	}
	if meta.SnapshotOverlay {
		// Exact directories and candidate probes already merge ascending row
		// IDs, regardless of projection width. Implicit insertion order needs
		// no per-segment Search sort or visibility masks. This also keeps an
		// unbounded narrow read independent of an undiscoverable aggregate cap.
		// Wide row-ID scans retain the same shortcut for explicit safe ordering.
		if indexSort && wp.keys == nil && plan.sel.Limit == nil {
			it, _, exactly := e.newScanIter(ctx, req, params)
			if len(plan.order) == 0 || wideHashFetch(req, it, &aggRequest{loadAll: !exactly}) {
				sc := selectScan{req: req, caps: caps, indexSort: true}
				e.recordSelectPlan(plan, sc)
				return sc, nil
			}
		}
		fallback := func() (selectScan, error) {
			req.sortBy, req.ties = nil, nil
			return selectScan{req: req, caps: caps, indexSort: len(plan.order) == 0}, nil
		}
		if !indexSort || wp.keys != nil {
			return fallback()
		}
		queries := orderVisibility
		if queries == nil {
			var ok bool
			queries, ok, err = e.snapshotIndexQueries(ctx, meta)
			if err != nil {
				return selectScan{}, err
			}
			if !ok {
				return fallback()
			}
		}
		req.visibility = queries
		// A non-nil empty slice identifies a proven empty visible input.
		if req.visibility == nil {
			req.visibility = []snapshotIndexQuery{}
		}
	}
	sel := plan.sel
	// With window functions, LIMIT applies once they are computed (and
	// QUALIFY has filtered), so it never runs in the index.
	pushLimit := !e.store.flexEnabled() && !plan.hasSetReturning() && !plan.windowed() && wp.residual == nil && indexSort && wp.keys == nil && sel.Limit != nil
	if pushLimit {
		off := int64(0)
		if sel.Offset != nil {
			off = *sel.Offset
		}
		if off > caps[0] || off > caps[1] || *sel.Limit > caps[1]-off {
			pushLimit = false
		} else {
			req.limit = &[2]int64{off, *sel.Limit}
		}
	}
	// A residual predicate prevents index LIMIT. Read only its inputs (and
	// exact tie-sort inputs), then fetch output fields for surviving rows.
	if !e.store.flexEnabled() && !plan.hasSetReturning() && wp.residual != nil && indexSort && !meta.KeyRows && !plan.windowed() &&
		!plan.hasCorrelated() && len(plan.extraNeed) == 0 && sel.Limit != nil {
		predicate := map[string]bool{}
		columnRefs(wp.residual, predicate)
		if len(predicate)*2 <= len(meta.Columns) {
			late := &lateProjection{need: req.need, limit: *sel.Limit}
			if sel.Offset != nil {
				late.offset = *sel.Offset
			}
			for _, c := range meta.scanColumns() {
				if late.need[c.Name] {
					late.fields = append(late.fields, c.field())
					if c.MissingThrough > 0 {
						late.fields = append(late.fields, nullMarker(c.field()))
					}
				}
			}
			req.need, req.late = predicate, late
		}
	}
	if meta.SnapshotOverlay {
		// Rounded sort keys can widen a limited tie window to the whole
		// segment. Prove that bound too, before evaluating any residual.
		if req.limit == nil || req.ties != nil {
			for _, seg := range meta.snapshotSegments() {
				if seg.Rows > caps[1] {
					if req.late != nil {
						req.need, req.late = req.late.need, nil
					}
					req.visibility, req.sortBy, req.ties = nil, nil, nil
					return selectScan{req: req, caps: caps, indexSort: len(plan.order) == 0}, nil
				}
			}
		}
		// No physical-source shortcut: openScan merges every proven-visible
		// source and applies OFFSET/LIMIT once after their exact global order.
		sc := selectScan{req: req, caps: caps, indexSort: indexSort, pushLimit: pushLimit}
		e.recordSelectPlan(plan, sc)
		return sc, nil
	}
	rowIDOrder := len(req.sortBy) == 1 && req.sortBy[0].field == rowIDField && !req.sortBy[0].desc
	boundedStream := req.limit == nil && rowIDOrder && plan.streamable() && managedRowIDTable(meta)
	fallbackRequired := len(meta.PendingCleanup) > 0 || req.limit == nil && caps[1] < 1<<31
	if !e.store.flexEnabled() && !meta.isMem && wp.keys == nil && (fallbackRequired || boundedStream) {
		if meta.Foreign {
			return selectScan{}, errorf(adbc.StatusNotImplemented, "unbounded foreign-index queries require an unrestricted aggregate result cap")
		}
		var bounded *rowIDRangeScan
		if len(meta.PendingCleanup) == 0 {
			bounded, err = e.boundedOrdinaryScan(ctx, plan, caps[1])
			if err != nil {
				return selectScan{}, err
			}
		}
		// Optional memory bounding must not turn a supported index scan into
		// an ACL-rejected HASH scan when readiness/cap discovery is unavailable.
		// Only an actual result cap or pending cleanup requires that fallback.
		if bounded == nil && !fallbackRequired {
			sc := selectScan{req: req, caps: caps, indexSort: indexSort, pushLimit: pushLimit}
			e.recordSelectPlan(plan, sc)
			return sc, nil
		}
		// A configured aggregate cap limits the entire cursor, not its page.
		// Prefer bounded exact row-ID windows when eligible; otherwise retain
		// complete HASH pagination. Recheck the full predicate in either case.
		req.hashScan = true
		// Dropped-field HDEL work can replace index documents while a Search
		// worker scans them. HASHes remain authoritative; apply SQL globally.
		req.limit = nil
		req.where.residual = sel.Where
		if req.late != nil {
			for name := range req.late.need {
				req.need[name] = true
			}
		}
		req.ties, req.late, req.sortBy = nil, nil, nil
		indexSort, pushLimit = false, false
		if bounded != nil {
			// Every subrange retains the original Search query and merely
			// intersects it with an exact internal-ID window. Preserve its
			// original recheck proof: restoring the full WHERE here needlessly
			// disables positional HASH/Arrow output for exact predicates.
			// Inexact predicates retain wp.residual; global limits stay outside.
			req.where.residual = wp.residual
			req.hashScan = false
			req.ranges = bounded
			req.sortBy = []sortKey{{field: rowIDField}}
			indexSort = true
		}
		for _, o := range plan.order {
			columnRefs(o.expr, req.need)
		}
	}
	sc := selectScan{req: req, caps: caps, indexSort: indexSort, pushLimit: pushLimit}
	e.recordSelectPlan(plan, sc)
	return sc, nil
}

// selectScanned reads the rows prepareScan planned, then computes windows,
// sorts, limits and evaluates the select list.
func (e *executor) selectScanned(ctx context.Context, plan *selectPlan, sc selectScan, params []Value) ([][]Value, error) {
	if rows, used, err := e.selectSharedCTERankNeighbors(ctx, plan, sc.req, params); used || err != nil {
		return rows, err
	}
	if rows, handled, err := e.tryArrowFilteredSelect(ctx, plan, sc, params); handled {
		return rows, err
	}
	if rows, used, err := e.arrowCandidateKeyCountRows(ctx, plan, sc.req.where, params); used || err != nil {
		if err != nil {
			return nil, err
		}
		sc.indexSort, sc.pushLimit = false, false
		return e.selectRows(ctx, plan, sc, rows, nil, params)
	}
	if rows, handled, err := e.selectStreamedJoin(ctx, plan, sc, params); handled {
		return rows, err
	}
	if rows, handled, err := e.selectPositional(ctx, plan, sc, params); handled {
		return rows, err
	}
	_, rows, err := e.scan(ctx, sc.req, params)
	if err != nil {
		return nil, err
	}
	return e.selectRows(ctx, plan, sc, rows, nil, params)
}

// visitSelectRows calls visit with each row of plan's result, in the order
// runSelect would return them. A plain SELECT on one stored table (see
// streamable, with no ORDER BY, LIMIT or OFFSET) reads its index scan a
// cursor page at a time and keeps no rows, so a large result costs only what
// visit keeps: a semi-join's whole build of TPC-H Q21's 6M lineitem rows held
// every decoded row first and needed more than 8 GB. Any other plan runs as
// runSelect.
func (e *executor) visitSelectRows(ctx context.Context, plan *selectPlan, params []Value, visit func([]Value) error) error {
	sel := plan.sel
	if !plan.streamable() || e.gpuRequested || plan.recursive != nil || len(plan.order) > 0 || sel.Limit != nil || sel.Offset != nil ||
		sel.LimitExpr != nil || sel.OffsetExpr != nil || ctx.Value(retainedAllocationKey{}) != nil {
		return visitRows(e.runSelect(ctx, plan, params))(visit)
	}
	if err := cancelled(ctx); err != nil {
		return err
	}
	sc, err := e.prepareScan(ctx, plan, params)
	if err != nil {
		return err
	}
	req := sc.req
	// The cases scan reads otherwise than through a cursor keep its path.
	if req.where.none || req.meta.isMem || req.hashScan || req.meta.Live || len(req.meta.PendingCleanup) > 0 || req.where.keys != nil || req.late != nil {
		return visitRows(e.selectScanned(ctx, plan, sc, params))(visit)
	}
	if handled, err := e.visitFlexParallelRows(ctx, plan, req, params, visit); handled {
		return err
	}
	it, err := e.openScan(ctx, req, params)
	if err != nil {
		return err
	}
	defer it.close(ctx)
	env := e.newEnv(ctx, plan.meta.types(), params)
	for {
		_, rows, err := it.next(ctx)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, r := range rows {
			env.row = r
			vals, err := evalItems(env, plan.items)
			if err != nil {
				return err
			}
			if err := visit(vals); err != nil {
				return err
			}
		}
	}
}

// visitRows adapts a materialized result to visitSelectRows.
func visitRows(rows [][]Value, err error) func(func([]Value) error) error {
	return func(visit func([]Value) error) error {
		if err != nil {
			return err
		}
		for _, r := range rows {
			if err := visit(r); err != nil {
				return err
			}
		}
		return nil
	}
}

// selectRows is selectScanned after its scan: windows, sort, limit and the
// select list over rows. keys, if set, are the rows' ORDER BY keys, already
// evaluated in order (sortSpillSelect evaluates them while buffering).
func (e *executor) selectRows(ctx context.Context, plan *selectPlan, sc selectScan, rows []map[string]Value, keys [][]Value, params []Value) ([][]Value, error) {
	return e.selectRowSource(ctx, plan, sc, len(rows), func(i int) map[string]Value { return rows[i] }, keys, params)
}

// selectRowSource is the shared SELECT finishing pass. read is an indexed row
// source and may reuse its row map while the evaluator consumes each value.
func (e *executor) selectRowSource(ctx context.Context, plan *selectPlan, sc selectScan, n int,
	read func(int) map[string]Value, keys [][]Value, params []Value) ([][]Value, error) {
	meta, sel, indexSort, pushLimit := plan.meta, plan.sel, sc.indexSort, sc.pushLimit
	var err error
	env := e.newEnv(ctx, meta.types(), params)
	if err := retainedAllocate(ctx, int64(n), int64(len(plan.order))*512+64); err != nil {
		return nil, err
	}
	// idx lists the rows to return, in order.
	idx := make([]int, n)
	for i := range idx {
		idx[i] = i
	}
	setRow := func(i int) { env.row, env.winRow = read(i), i }
	if plan.windowed() {
		if idx, err = e.applyWindows(env, plan, n, setRow); err != nil {
			return nil, err
		}
	}
	if !indexSort && len(plan.order) > 0 {
		if keys == nil {
			keys = make([][]Value, n)
			for _, i := range idx {
				if err := cancelled(ctx); err != nil {
					return nil, err
				}
				setRow(i)
				for _, o := range plan.order {
					k, err := env.eval(o.expr)
					if err != nil {
						return nil, invalidArg(err)
					}
					keys[i] = append(keys[i], k)
				}
			}
		}
		if err := sortSlice(ctx, idx, func(a, b int) bool { return lessKeys(keys[idx[a]], keys[idx[b]], plan.order) }); err != nil {
			return nil, err
		}
	}
	if !plan.hasSetReturning() && !pushLimit && sc.req.late == nil {
		idx = applyLimit(idx, sel.Offset, sel.Limit)
	}
	out := make([][]Value, 0, len(idx))
	var expandedKeys [][]Value
	for _, i := range idx {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		setRow(i)
		rows, err := evalExpandedItems(env, plan.items)
		if err != nil {
			return nil, err
		}
		out = append(out, rows...)
		if plan.hasSetReturning() && len(plan.order) > 0 {
			keys, err := expandedOrderKeys(env, plan, rows)
			if err != nil {
				return nil, err
			}
			expandedKeys = append(expandedKeys, keys...)
		}
	}
	if plan.hasSetReturning() {
		if len(plan.order) > 0 {
			out, err = sortExpandedRows(ctx, out, expandedKeys, plan.order)
			if err != nil {
				return nil, err
			}
		}
		out = applyLimit(out, sel.Offset, sel.Limit)
	}
	return out, nil
}

// evalItems evaluates a select list on env's row.
func evalItems(env *evalEnv, items []planItem) ([]Value, error) {
	row := make([]Value, len(items))
	for i, it := range items {
		v, err := env.eval(it.expr)
		if err != nil {
			return nil, invalidArg(err)
		}
		row[i] = v
	}
	return row, nil
}

// runDistinct runs a SELECT DISTINCT without its LIMIT / OFFSET (so they
// never run in the index), removes duplicate rows (NULLs are equal, as in
// set operations), then applies them. For DISTINCT ON the keys are
// computed as hidden trailing columns and the first row of each key (in
// ORDER BY order) is kept.
func (e *executor) runDistinct(ctx context.Context, plan *selectPlan, params []Value) ([][]Value, error) {
	inner := *plan
	sel := *plan.sel
	sel.Limit, sel.Offset = nil, nil
	inner.sel, inner.distinct, inner.distinctOn = &sel, false, nil
	n := len(plan.items)
	if len(plan.distinctOn) > 0 {
		inner.items = append(slices.Clip(plan.items), plan.distinctOn...)
	}
	rows, err := e.runSelect(ctx, &inner, params)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	keyFor := setKeyEncoder()
	out := make([][]Value, 0, len(rows))
	for _, r := range rows {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		keyValues := r
		if len(plan.distinctOn) != 0 {
			keyValues = r[n:]
		}
		key := keyFor(keyValues)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, r[:n])
	}
	return applyLimit(out, plan.sel.Offset, plan.sel.Limit), nil
}

// ---- aggregates ----

func (e *executor) selectAggregate(ctx context.Context, plan *selectPlan, params []Value) ([][]Value, error) {
	if rows, used, err := e.arrowCompactItemHaving(ctx, plan, params); used || err != nil {
		return rows, err
	}
	if rows, used, err := e.arrowLeftJoinCounts(ctx, plan, params); used || err != nil {
		return rows, err
	}
	if rows, used, err := e.reuseArrowJoinGroupedMembership(ctx, plan, params); used || err != nil {
		return rows, err
	}
	meta := plan.meta
	var aggs []*Func
	var groups []aggGroup
	var ok, nativeAttempted bool
	var err error
	if e.canTryBoundedPositiveSizing(ctx, plan, params) {
		aggs = plan.aggregateCalls()
		groups, ok, nativeAttempted, err = e.tryBoundedPositiveSizing(ctx, plan, aggs)
		if err != nil {
			return nil, err
		}
	}
	var wp wherePlan
	if !ok {
		wp, err = e.planWhere(ctx, plan.sel.Where, meta, params)
		if err != nil {
			return nil, err
		}
	}
	if aggs == nil {
		aggs = plan.aggregateCalls()
	}
	if len(aggs) == 0 {
		if rows, used, err := e.compactJoinedSet(ctx, plan, params); used || err != nil {
			return rows, err
		}
	}
	types := meta.types()
	env := e.newEnv(ctx, types, params)

	if !ok {
		groups, ok, err = e.compactFullJoinNullSums(ctx, plan, aggs)
	}
	if !ok && err == nil {
		groups, ok, err = e.arrowWitnessGroupedOuterJoin(ctx, plan, wp, aggs, env, params)
	}
	if !ok && err == nil {
		groups, ok, err = e.arrowGroupedProjectedExists(ctx, plan, aggs, params, nativeAttempted)
	}
	if !ok && err == nil {
		groups, ok, err = e.arrowJoinedExistsBuildBitmap(ctx, plan, wp, aggs, params)
	}
	if !ok && err == nil {
		groups, ok, err = e.arrowDerivedJoinAggregate(ctx, plan, aggs, params)
	}
	if !ok && err == nil {
		groups, ok, err = e.segmentUnionAverage(ctx, plan, wp, aggs, env, params)
	}
	if !ok && err == nil {
		groups, ok, err = e.segmentUnionGroupedAggregate(ctx, plan, wp, aggs, params)
	}
	if !ok && err == nil {
		groups, ok, err = e.segmentUnionJoinReduce(ctx, plan, wp, aggs, params)
	}
	if !ok && err == nil {
		groups, ok, err = e.arrowSegmentRangeAggregate(ctx, plan, wp, aggs, params)
	}
	if !ok && err == nil {
		groups, ok, err = e.managedSegmentPrefixMean(ctx, plan, aggs, env)
	}
	if !ok && err == nil {
		groups, ok, err = e.managedSegmentPrefixAnti(ctx, plan, aggs, env)
	}
	if !ok && err == nil {
		groups, ok, err = e.managedArrowAggregate(ctx, plan, wp, aggs, params)
	}
	if err != nil {
		return nil, err
	}
	// Give eligible grouped Arrow reductions a chance before the client
	// partitioner consumes the same scan. Unsupported plans still spill
	// and merge through partitionedAggregate as before.
	if !ok && len(plan.sel.GroupBy) != 0 {
		groups, ok, err = e.arrowFixedAggregate(ctx, plan, wp, aggs, params)
		if err != nil {
			return nil, err
		}
	}
	if !ok && meta.join != nil {
		groups, ok, err = e.arrowFilteredTailCount(ctx, plan, wp, aggs, params)
		if err != nil {
			return nil, err
		}
	}
	if !ok && meta.join != nil {
		var windowRows [][]Value
		groups, ok, err = e.arrowStarAggregate(ctx, plan, wp, aggs, params, &windowRows)
		capture := compactCapture(ctx, plan)
		pairs := compactFullJoinCaptureFor(ctx, plan)
		if err != nil || windowRows != nil || capture != nil && capture.result != nil || pairs != nil && pairs.result != nil {
			return windowRows, err
		}
	}

	if !ok {
		groups, ok, err = e.partitionedAggregate(ctx, plan, wp, aggs, params, false)
		if err != nil {
			return nil, err
		}
	}
	if !ok {
		groups, ok, err = e.indexAggregate(ctx, plan, wp, aggs)
	}
	if err == nil && !ok {
		groups, ok, err = e.indexCountDistinct(ctx, plan, wp, aggs, params)
	}
	if aggregateGroupLimit(err) {
		// Retry only supported exact plans. Unsupported SQL retains its explicit
		// server resource error instead of silently switching to unbounded state.
		original := err
		groups, ok, err = e.partitionedAggregate(ctx, plan, wp, aggs, params, true)
		if !ok && err == nil {
			return nil, original
		}
	}
	if err != nil {
		return nil, err
	}
	var distinctFinish *compactDistinctAntiFinish
	if !ok {
		driverCtx := ctx
		distinctFinish = e.bindCompactDistinctAntiFinish(ctx, plan, aggs)
		if distinctFinish != nil {
			driverCtx = context.WithValue(ctx, compactDistinctAntiFinishKey{}, distinctFinish)
		}
		groups, err = e.driverAggregate(driverCtx, plan, wp, aggs, params)
		if err != nil {
			return nil, err
		}
		if distinctFinish != nil && distinctFinish.rows != nil {
			return distinctFinish.rows, nil
		}
	}
	if len(plan.outerAggs) > 0 {
		// The values of the aggregates its subqueries hold, which they read
		// as columns of the group.
		for i := range groups {
			rep := maps.Clone(groups[i].rep)
			for _, a := range plan.outerAggs {
				rep[a.name] = groups[i].results[a.fn]
			}
			groups[i].rep = rep
		}
	}

	var distinctOutputStart time.Time
	if distinctFinish != nil && distinctFinish.legacyUsed {
		distinctOutputStart = time.Now()
	}
	kept := groups
	var phase *arrowHashScanMetrics
	var started time.Time
	if meta.join != nil && plan.having != nil {
		phase = nativeGroupPhaseMetrics(ctx)
		if phase != nil && phase.nativeGroupMergeNanos.Load() == 0 {
			phase = nil
		}
	}
	if plan.having != nil {
		if phase != nil {
			started = time.Now()
		}
		e.reuseGroupedHavingSubtotal(ctx, plan, groups, params)
		if phase != nil {
			phase.nativeGroupSubtotalNanos.Add(time.Since(started).Nanoseconds())
			started = time.Now()
		}
		kept = make([]aggGroup, 0, len(groups))
		for _, g := range groups {
			if err := cancelled(ctx); err != nil {
				return nil, err
			}
			env.row, env.aggs = g.rep, g.results
			keep, err := env.eval(plan.having)
			if err != nil {
				return nil, invalidArg(err)
			}
			if b, ok := truthy(keep); ok && b {
				kept = append(kept, g)
			}
		}
		if phase != nil {
			phase.nativeGroupHavingNanos.Add(time.Since(started).Nanoseconds())
			started = time.Now()
		}
	}
	// Window functions see one row per group, after HAVING.
	idx := make([]int, len(kept))
	for i := range idx {
		idx[i] = i
	}
	setRow := func(i int) { env.row, env.aggs, env.winRow = kept[i].rep, kept[i].results, i }
	if plan.windowed() {
		if idx, err = e.applyWindows(env, plan, len(kept), setRow); err != nil {
			return nil, err
		}
	}

	var out []aggregateOutput
	top := aggregateTopK{order: plan.order}
	k := aggregateTopLimit(plan, len(idx))
	var scratch aggregateOutput
	if k > 0 {
		top.rows = make([]aggregateOutput, 0, k)
		scratch.vals = make([]Value, 0, len(plan.items))
		scratch.keys = make([]Value, 0, len(plan.order))
	} else {
		out = make([]aggregateOutput, 0, len(idx))
	}
	for ordinal, i := range idx {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		setRow(i)
		row := aggregateOutput{ordinal: ordinal, vals: scratch.vals[:0], keys: scratch.keys[:0]}
		for _, it := range plan.items {
			v, err := env.eval(it.expr)
			if err != nil {
				return nil, invalidArg(err)
			}
			row.vals = append(row.vals, v)
		}
		for _, o := range plan.order {
			v, err := env.eval(o.expr)
			if err != nil {
				return nil, invalidArg(err)
			}
			row.keys = append(row.keys, v)
		}
		if k == 0 {
			out = append(out, row)
		} else if len(top.rows) < k {
			heap.Push(&top, aggregateOutput{ordinal: row.ordinal, vals: slices.Clone(row.vals), keys: slices.Clone(row.keys)})
		} else if top.better(row, top.rows[0]) {
			// The existing root owns these slices. Reuse them on replacement
			// and keep the rejected candidate in scratch for the next group.
			copy(top.rows[0].vals, row.vals)
			copy(top.rows[0].keys, row.keys)
			top.rows[0].ordinal = row.ordinal
			heap.Fix(&top, 0)
		}
	}
	if k > 0 {
		out = top.rows
	}
	if err := sortSlice(ctx, out, func(i, j int) bool { return top.better(out[i], out[j]) }); err != nil {
		return nil, err
	}
	out = applyLimit(out, plan.sel.Offset, plan.sel.Limit)
	rows := make([][]Value, len(out))
	for i, r := range out {
		rows[i] = r.vals
	}
	if phase != nil {
		phase.nativeGroupOutputNanos.Add(time.Since(started).Nanoseconds())
	}
	if distinctFinish != nil && distinctFinish.legacyUsed {
		distinctFinish.metrics.compactDistinctAntiOutputNanos.Add(
			(distinctFinish.legacyMaterialized + time.Since(distinctOutputStart)).Nanoseconds())
	}
	return rows, nil
}

// aggGroup is one output group: representative column values (the GROUP BY
// columns) and the reduced value of every aggregate call.
type aggGroup struct {
	rep      map[string]Value
	results  map[*Func]Value
	mergeKey string // deterministic partitioned-aggregate merge order
}

// pushableType reports whether RediSearch returns exact results for
// aggregates over a column of this type (values it formats with at most 12
// significant digits). In the all mode that is any number but a nanosecond
// TIMESTAMP, whose values the index rounds from April 1970 on, so that it
// would only group them to group them again (see indexValueExact).
func pushableType(t ColType, mode string) bool {
	switch t.Kind {
	case KindInt16, KindInt32, KindBool, KindDate:
		return true
	case KindString:
		return false
	case KindTimestamp:
		if t.Unit == arrow.Nanosecond {
			return false
		}
	}
	return mode == PushdownAll && t.Kind.indexedAsNumeric()
}

// groupable reports whether the index can group an indexed column: a string
// column, or one whose aggregates are pushable, but not a DOUBLE PRECISION
// one, whose groups' values it doesn't reply exactly (see indexValueExact).
func (c columnMeta) groupable(mode string) bool {
	return c.Type.Kind == KindString || (c.pushable(mode) && c.Type.Kind != KindFloat64)
}

// indexValueExact reports whether s, a value FT.AGGREGATE replies for an
// indexed column of type t (a GROUPBY key, a MIN or a MAX), is exactly the
// value of the rows it stands for. The index holds NUMERIC attributes as
// doubles, and replies with an integral double in full and with others to
// 12 significant digits:
//
//   - BIGINT, TIME and TIMESTAMP values, integers of their unit, are exact
//     below 2^53, which a TIME always is. From there two values can be one
//     double: 2^53 and 2^53 + 1 are one group, as are TIMESTAMP(9) values of
//     2024 up to 256 ns apart, and 9999-12-31 23:59:59.999999 is replied as
//     10000-01-01.
//   - A NUMERIC(p, s) value is exact if it has at most 12 significant digits:
//     always for p <= 12, else below 10^(12-s). Two values with 13 to 15 are
//     replied the same (123456789012.34 and .35 as 123456789012), and from
//     16 on they can be one double too, as tieBound has it for sorts, which
//     don't read the replies.
//   - REAL values are stored with at most 9 significant digits, and are
//     exact below 2^63, and as infinities: the index prints an integral
//     double through a C long long, which a larger one overflows.
//   - DOUBLE PRECISION values aren't: 5.0000000000001 is replied as 5, so
//     the index doesn't group them (groupable).
//   - SMALLINT, INTEGER, BOOLEAN and DATE values are, and strings are TAGs
//     (see tags.go).
func indexValueExact(t ColType, s string) bool {
	switch t.Kind {
	case KindInt64, KindTime, KindTimestamp:
		i, err := strconv.ParseInt(s, 10, 64)
		return err == nil && i > -exactDoubleLimit && i < exactDoubleLimit
	case KindDecimal:
		if t.Precision <= 12 {
			return true
		}
		f, err := strconv.ParseFloat(s, 64)
		return err == nil && math.Abs(f) < math.Pow10(12-int(t.Scale))
	case KindFloat32:
		f, err := parseFloat(s, 64)
		return err == nil && (math.Abs(f) < 1<<63 || math.IsInf(f, 0))
	case KindFloat64:
		return false
	}
	return true
}

// exactIntSum reports whether RediSearch's SUM of nn values of an integer
// kind is exact. It adds doubles, which hold every partial sum while nn
// times the largest magnitude is below 2^53: for an INTEGER, fewer than 2^22
// (4,194,304) values; for a BIGINT, as the group's MIN and MAX (lo and hi)
// tell. Past that, 9007199254740992, -9007199254740993 and 5 add up to 5.
func exactIntSum(k Kind, nn float64, lo, hi string) bool {
	var m float64
	switch k {
	case KindBool:
		m = 1
	case KindInt16:
		m = 1 << 15
	case KindInt32:
		m = 1 << 31
	default:
		l, err := parseFloat(lo, 64)
		if err != nil {
			return false
		}
		h, err := parseFloat(hi, 64)
		if err != nil {
			return false
		}
		m = math.Max(math.Abs(l), math.Abs(h))
	}
	return m*nn < exactDoubleLimit
}

// indexReducers maps the aggregates the index can compute to their
// FT.AGGREGATE reducers. COUNT(x) sums exists(@x) flags instead, and AVG
// divides a SUM by that count. The reducers for other aggregates are
// approximate (STDDEV, QUANTILE) or don't skip missing values (FIRST_VALUE),
// so those run in the driver.
var indexReducers = map[string]string{
	"COUNT": "COUNT", "SUM": "SUM", "AVG": "SUM", "MIN": "MIN", "MAX": "MAX",
	"BOOL_OR": "MAX", "BOOL_AND": "MIN", "EVERY": "MIN",
}

// Immutable managed BIGINT values may use the existing runtime exactness proofs:
// every returned group/MIN/MAX must lie strictly inside (-2^53,2^53), and SUM
// also requires non-NULL count times maximum magnitude below 2^53. Rounded groups
// and sums fall back before any result escapes. Keep the general pushableType
// contract unchanged: other callers lack these complete result checks, and live
// unmanaged/application indexes have no immutable reducer proof.
func runtimeExactBigIntAggregate(meta *tableMeta, col columnMeta, mode string) bool {
	return mode == PushdownExact && managedRowIDTable(meta) && !meta.Unmanaged &&
		col.Type.Kind == KindInt64 && col.Indexed && col.MissingThrough == 0 &&
		!col.NaNs && col.inPipeline()
}

// indexAggregate computes GROUP BY / aggregates with FT.AGGREGATE over the
// SORTABLE index fields. ok is false when the query cannot be answered
// exactly by the index; the caller then aggregates in the driver.
func (e *executor) indexAggregate(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func) ([]aggGroup, bool, error) {
	if plan.meta.Live {
		return nil, false, nil
	}
	if plan.meta.SnapshotOverlay {
		return e.snapshotIndexAggregate(ctx, plan, wp, aggs)
	}
	meta := plan.meta
	if e.store.flexEnabled() || e.pushdown == PushdownNone || len(meta.PendingCleanup) > 0 || wp.residual != nil || wp.keys != nil || wp.none || meta.SnapshotOverlay || meta.isMem || len(plan.extraNeed) > 0 {
		return nil, false, nil
	}
	runtimeBigIntProof := false
	groupCols := make([]columnMeta, 0, len(plan.sel.GroupBy))
	groupNames := map[string]bool{}
	for _, g := range plan.sel.GroupBy {
		c, ok := g.(*ColumnRef)
		if !ok {
			return nil, false, nil
		}
		col, ok := meta.column(c.Name)
		// The index doesn't see the missing values of rows without a field,
		// groups strings cut at a NUL byte by what is left, and NaNs with
		// +Infinity.
		if !ok || !col.Indexed || !simpleName(col.field()) || col.MissingThrough > 0 || !col.sortsExactly() {
			return nil, false, nil
		}
		if !col.groupable(e.pushdown) {
			if !runtimeExactBigIntAggregate(meta, col, e.pushdown) {
				return nil, false, nil
			}
			runtimeBigIntProof = true
		}
		// Postgres treats a repeated GROUP BY expression as one grouping key.
		// SELECT DISTINCT is planned as GROUP BY its output expressions, so this
		// also keeps DISTINCT a, a from passing @a twice to RediSearch (which
		// rejects duplicate GROUPBY properties).
		if !groupNames[col.Name] {
			groupCols = append(groupCols, col)
		}
		groupNames[col.Name] = true
	}
	// Outside aggregate calls, only GROUP BY columns may be referenced.
	outside := map[string]bool{}
	collectOutside := func(e Expr) {
		walkOutsideAggregates(e, func(x Expr) {
			if c, ok := x.(*ColumnRef); ok && c.Outer == 0 {
				outside[c.Name] = true
			}
		})
	}
	for _, it := range plan.items {
		collectOutside(it.expr)
	}
	for _, o := range plan.order {
		collectOutside(o.expr)
	}
	if plan.having != nil {
		collectOutside(plan.having)
	}
	if plan.qualify != nil {
		collectOutside(plan.qualify)
	}
	for name := range outside {
		if !groupNames[name] {
			return nil, false, nil
		}
	}

	// Check the aggregates and pick their columns.
	var nonNullCols []string       // columns whose exists() flags are summed, in order
	nonNull := map[string]string{} // column -> alias of exists() flag
	argCol := make([]columnMeta, len(aggs))
	for i, f := range aggs {
		if f.Filter != nil {
			// FILTER is evaluated by the driver.
			return nil, false, nil
		}
		if f.Star {
			if f.Name != "COUNT" {
				return nil, false, nil
			}
			continue
		}
		if _, ok := indexReducers[f.Name]; !ok || f.Distinct || len(f.Args) != 1 {
			return nil, false, nil
		}
		c, ok := f.Args[0].(*ColumnRef)
		if !ok {
			return nil, false, nil
		}
		col, ok := meta.column(c.Name)
		if !ok || !col.Indexed || !simpleName(col.field()) || isSystemColumn(col.Name) || col.MissingThrough > 0 || !col.inPipeline() {
			return nil, false, nil
		}
		if f.Name != "COUNT" && !col.pushable(e.pushdown) {
			if !runtimeExactBigIntAggregate(meta, col, e.pushdown) {
				return nil, false, nil
			}
			runtimeBigIntProof = true
		}
		if (f.Name == "BOOL_OR" || f.Name == "BOOL_AND" || f.Name == "EVERY") && col.Type.Kind != KindBool {
			return nil, false, nil
		}
		argCol[i] = col
		if _, ok := nonNull[col.Name]; !ok {
			nonNull[col.Name] = fmt.Sprintf("__nn%d", len(nonNull))
			nonNullCols = append(nonNullCols, col.Name)
		}
	}
	summed := func(i int) bool { return aggs[i].Name == "SUM" || aggs[i].Name == "AVG" }
	summedCols := map[string]bool{}
	for i := range aggs {
		if !aggs[i].Star && summed(i) {
			summedCols[argCol[i].Name] = true
		}
	}

	// pipeline builds the APPLY / GROUPBY / REDUCE steps. With zeroed, SUM
	// and AVG add case(exists(@c), @c, 0) instead of @c (see below).
	pipeline := func(zeroed bool) []any {
		var steps []any
		for _, name := range nonNullCols {
			col, _ := meta.column(name)
			steps = append(steps, "APPLY", fmt.Sprintf("exists(@%s)", col.field()), "AS", nonNull[name])
			if zeroed && summedCols[name] {
				steps = append(steps, "APPLY", fmt.Sprintf("case(exists(@%s), @%s, 0)", col.field(), col.field()), "AS", nonNull[name]+"_z")
			}
		}
		steps = append(steps, "GROUPBY", len(groupCols))
		for _, c := range groupCols {
			steps = append(steps, "@"+c.field())
		}
		steps = append(steps, "REDUCE", "COUNT", 0, "AS", "__count")
		for _, name := range nonNullCols {
			steps = append(steps, "REDUCE", "SUM", 1, "@"+nonNull[name], "AS", nonNull[name]+"_n")
		}
		for i, f := range aggs {
			if f.Star || f.Name == "COUNT" {
				continue
			}
			arg := "@" + argCol[i].field()
			if zeroed && summed(i) {
				arg = "@" + nonNull[argCol[i].Name] + "_z"
			}
			steps = append(steps, "REDUCE", indexReducers[f.Name], 1, arg, "AS", fmt.Sprintf("__a%d", i))
			if f.Name == "SUM" && argCol[i].Type.Kind == KindInt64 {
				// What bounds its partial sums (see exactIntSum).
				steps = append(steps, "REDUCE", "MIN", 1, arg, "AS", fmt.Sprintf("__a%d_lo", i),
					"REDUCE", "MAX", 1, arg, "AS", fmt.Sprintf("__a%d_hi", i))
			}
		}
		return steps
	}
	raw, err := e.store.aggregate(ctx, &aggRequest{index: meta.index(), query: wp.query, rowFilter: meta.rowFilter(), groupBy: pipeline(false)})
	if err != nil {
		// This optional BIGINT path used to aggregate in the driver. A server
		// group cap must not turn an otherwise supported query into an error,
		// including output casts outside the bounded tuple-plan subset.
		if runtimeBigIntProof && aggregateGroupLimit(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	// On a cluster, a shard whose rows of a group all lack the value sends
	// NaN as its partial SUM, so the group's SUM (and AVG) came back NaN
	// although it has values (#101). Then run again with the missing values
	// as 0. A real NaN (+Infinity and -Infinity) stays NaN; a server without
	// case() aggregates in the driver.
	lost := false
	for _, r := range raw {
		for i := range aggs {
			if aggs[i].Star || !summed(i) {
				continue
			}
			nn, _ := strconv.ParseFloat(r[nonNull[argCol[i].Name]+"_n"], 64)
			if v, err := parseFloat(r[fmt.Sprintf("__a%d", i)], 64); nn > 0 && err == nil && math.IsNaN(v) {
				lost = true
			}
		}
	}
	if lost {
		raw, err = e.store.aggregate(ctx, &aggRequest{index: meta.index(), query: wp.query, rowFilter: meta.rowFilter(), groupBy: pipeline(true)})
		if err != nil {
			if runtimeBigIntProof && aggregateGroupLimit(err) || strings.Contains(err.Error(), "Unknown function name 'case'") {
				return nil, false, nil
			}
			return nil, false, err
		}
	}
	if len(raw) == 0 && len(groupCols) == 0 {
		raw = []aggRow{{"__count": "0"}}
	}

	groups := make([]aggGroup, 0, len(raw))
	for _, r := range raw {
		g := aggGroup{rep: map[string]Value{}, results: map[*Func]Value{}}
		for _, c := range groupCols {
			s, ok := r[c.field()]
			if !ok {
				g.rep[c.Name] = nullValue(c.Type)
				continue
			}
			if !indexValueExact(c.Type, s) {
				// The group may hold several values, or be replied as
				// another: group in the driver.
				return nil, false, nil
			}
			v, err := decodeStored(s, c.Type)
			if err != nil {
				return nil, false, nil
			}
			g.rep[c.Name] = v
		}
		count, err := strconv.ParseInt(r["__count"], 10, 64)
		if err != nil {
			return nil, false, nil
		}
		for i, f := range aggs {
			if f.Star {
				g.results[f] = intValue(typeInt64, count)
				continue
			}
			var nn float64
			// Empty global reducers can omit the non-NULL count field.
			if count != 0 {
				nn, err = strconv.ParseFloat(r[nonNull[argCol[i].Name]+"_n"], 64)
				if err != nil {
					return nil, false, nil
				}
			}
			if f.Name == "COUNT" {
				g.results[f] = intValue(typeInt64, int64(nn))
				continue
			}
			t, err := inferType(f, meta.types(), nil)
			if err != nil {
				return nil, false, invalidArg(err)
			}
			if nn == 0 {
				g.results[f] = nullValue(t)
				continue
			}
			s := r[fmt.Sprintf("__a%d", i)]
			switch f.Name {
			case "SUM":
				if argCol[i].Type.Kind.isInteger() || argCol[i].Type.Kind == KindBool {
					n, err := strconv.ParseInt(s, 10, 64)
					lo, hi := r[fmt.Sprintf("__a%d_lo", i)], r[fmt.Sprintf("__a%d_hi", i)]
					if err != nil || !exactIntSum(argCol[i].Type.Kind, nn, lo, hi) {
						// Rounded by RediSearch: compute exactly in the driver.
						return nil, false, nil
					}
					v, err := Coerce(intValue(typeInt64, n), t)
					if err != nil {
						return nil, false, err
					}
					g.results[f] = v
				} else {
					v, err := decodeStored(s, t)
					if err != nil {
						return nil, false, nil
					}
					g.results[f] = v
				}
			case "AVG":
				if t.Kind == KindDecimal {
					return nil, false, nil
				}
				sum, err := parseFloat(s, 64)
				if err != nil {
					return nil, false, nil
				}
				g.results[f] = floatValue(typeFloat64, sum/nn)
			default: // MIN, MAX, and BOOL_OR / BOOL_AND as MAX / MIN of 0 and 1
				// One of the rows' values, which the index's double may not
				// be (indexValueExact). Those of decimals and doubles keep
				// its 12 digits, as SUM does.
				if k := argCol[i].Type.Kind; k != KindDecimal && !k.isFloat() && !indexValueExact(argCol[i].Type, s) {
					return nil, false, nil
				}
				v, err := decodeStored(s, argCol[i].Type)
				if err != nil {
					return nil, false, nil
				}
				g.results[f] = v
			}
		}
		groups = append(groups, g)
	}
	return groups, true, nil
}

// driverAggregate fetches the needed columns from the row HASHes and reduces
// them in the driver.
func (e *executor) driverAggregate(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, error) {
	if groups, handled, err := e.unmanagedCountDistinct(ctx, plan, wp, aggs, params); handled {
		return groups, err
	}
	if groups, handled, err := e.streamJoinedDistinctAnti(ctx, plan, aggs, params); handled {
		return groups, err
	}
	if e.gpu != nil {
		return e.serialDriverAggregate(ctx, plan, wp, aggs, params)
	}
	if groups, used, err := e.arrowGroupedMembership(ctx, plan, wp, aggs, params); used || err != nil {
		return groups, err
	}
	if groups, handled, err := e.snapshotMetadataCount(ctx, plan, wp, aggs); handled {
		return groups, err
	}
	if len(plan.sel.GroupBy) == 0 {
		if groups, handled, err := e.arrowFixedAggregate(ctx, plan, wp, aggs, params); handled || err != nil {
			return groups, err
		}
	}
	if ctx.Value(arrowComputeKey{}) != nil && len(plan.sel.GroupBy) == 0 &&
		len(aggregateRepresentativeNeed(plan, aggs)) == 0 && parallelAggregates(aggs, plan.meta.types()) {
		if _, ok := bindArrowScalarPlan(plan.meta, wp, params, aggs); ok {
			return e.serialDriverAggregate(ctx, plan, wp, aggs, params)
		}
	}
	if groups, handled, err := e.parallelAggregate(ctx, plan, wp, aggs, params); handled {
		return groups, err
	}
	return e.serialDriverAggregate(ctx, plan, wp, aggs, params)
}

func (e *executor) serialDriverAggregate(ctx context.Context, plan *selectPlan, wp wherePlan, aggs []*Func, params []Value) ([]aggGroup, error) {
	e.diagnostics.setPhase("serial_aggregate")
	meta := plan.meta
	req := scanRequest{meta: meta, where: wp, need: maps.Clone(plan.extraNeed)}
	req.streamJoin = streamingStarAggregate(plan, aggs)
	streamRowsOwned := false
	if req.streamJoin {
		req.ownedRows = &streamRowsOwned
	}
	if req.need == nil {
		req.need = map[string]bool{}
	}
	for _, it := range plan.items {
		columnRefs(it.expr, req.need)
	}
	for _, g := range plan.sel.GroupBy {
		columnRefs(g, req.need)
	}
	for _, o := range plan.order {
		columnRefs(o.expr, req.need)
	}
	if plan.having != nil {
		columnRefs(plan.having, req.need)
	}
	if plan.qualify != nil {
		columnRefs(plan.qualify, req.need)
	}
	for _, f := range aggs {
		// Those of its subqueries, too.
		columnRefs(f, req.need)
	}
	// Only fields read after reduction belong in a representative row.
	repNeed := aggregateRepresentativeNeed(plan, aggs)
	types := meta.types()
	env := e.newEnv(ctx, types, params)
	var err error
	aggTypes := make([]ColType, len(aggs))
	for i, f := range aggs {
		if aggTypes[i], err = inferType(f, types, nil); err != nil {
			return nil, invalidArg(err)
		}
	}
	inputs := compileAggregateInputs(aggs, types)
	type group struct {
		rep  map[string]Value
		accs []*accumulator
	}
	var order []string
	groups := map[string]*group{}
	newGroup := func(rep map[string]Value) *group {
		g := &group{rep: rep}
		for _, f := range aggs {
			g.accs = append(g.accs, newAccumulator(f))
		}
		return g
	}
	if len(plan.sel.GroupBy) == 0 {
		groups[""] = newGroup(map[string]Value{})
		order = append(order, "")
	}

	handled := false
	if len(plan.sel.GroupBy) == 0 && len(repNeed) == 0 && parallelAggregates(aggs, types) {
		handled, err = e.arrowScalarAggregate(ctx, req, params, aggs, groups[""].accs)
		if err != nil {
			return nil, err
		}
		if !handled {
			handled, err = e.scanScalarAggregateValues(ctx, req, params, aggs, func(values []Value) error {
				if err := cancelled(ctx); err != nil {
					return err
				}
				for i, acc := range groups[""].accs {
					acc.add(values[i])
				}
				return nil
			})
		}
	}
	if !handled && len(plan.sel.GroupBy) > 0 {
		handled, err = e.scanGroupedAggregateValues(ctx, req, params, plan.sel.GroupBy, aggs, repNeed, func(values []Value) error {
			if err := cancelled(ctx); err != nil {
				return err
			}
			n := len(plan.sel.GroupBy)
			key := rowKey(values[:n])
			g := groups[key]
			if g == nil {
				rep := make(map[string]Value, n)
				for i, expr := range plan.sel.GroupBy {
					rep[expr.(*ColumnRef).Name] = values[i]
				}
				g = newGroup(rep)
				groups[key] = g
				order = append(order, key)
			}
			for i, acc := range g.accs {
				acc.add(values[n+i])
			}
			return nil
		})
	}
	// addRow adds one row to its group. A transient row (transientAggregate)
	// is valid only during the call, so a new group's representative is a
	// copy of the entries it needs.
	addRow := func(vals map[string]Value, transient bool) error {
		if err := cancelled(ctx); err != nil {
			return err
		}
		env.row = vals
		// Values that compare equal are one group, as in Postgres ('1 mon'
		// and '30 days', 0.0 and -0.0), and its first row represents it.
		var key strings.Builder
		for _, gexpr := range plan.sel.GroupBy {
			v, err := env.eval(gexpr)
			if err != nil {
				return invalidArg(err)
			}
			writeKey(&key, v)
		}
		g, ok := groups[key.String()]
		if !ok {
			g = newGroup(vals)
			groups[key.String()] = g
			order = append(order, key.String())
		}
		inputs.nextRow()
		for i, acc := range g.accs {
			if root := inputs.roots[i]; root >= 0 {
				v, err := inputs.value(root, vals)
				if err != nil {
					return invalidArg(err)
				}
				acc.add(v)
			} else if err := acc.addRow(env); err != nil {
				return invalidArg(err)
			}
		}
		if !ok {
			if transient {
				g.rep = aggregateRepresentativeCopy(vals, repNeed)
			} else {
				// Native rows and proven stream callbacks own their maps.
				// Prune only after all aggregate inputs; unmarked memory
				// rows retain their original clone-before-prune behavior.
				g.rep = aggregateRepresentativeRow(vals, repNeed, meta.isMem && !streamRowsOwned)
			}
		}
		return nil
	}
	if !handled {
		handled, err = e.transientAggregate(ctx, plan, aggs, &req, params, func(row map[string]Value) error { return addRow(row, true) })
	}
	if !handled {
		err = e.scanPages(ctx, req, params, func(rows []map[string]Value) error {
			for _, vals := range rows {
				if err := addRow(vals, false); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err != nil {
		return nil, err
	}
	env.row = nil // do not retain the last page through the evaluation environment
	out := make([]aggGroup, 0, len(order))
	for _, k := range order {
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		g := groups[k]
		env.row = g.rep
		results := map[*Func]Value{}
		for i, f := range aggs {
			v, err := g.accs[i].result(env, aggTypes[i])
			if err != nil {
				return nil, invalidArg(err)
			}
			results[f] = v
		}
		out = append(out, aggGroup{rep: g.rep, results: results})
		// Finalized results no longer need the group's accumulators or
		// retained ordered-set inputs while later groups are finalized.
		delete(groups, k)
	}
	return out, nil
}

// ---- UPDATE / DELETE ----

// matchRows returns the keys and requested values of the rows matching a
// WHERE clause; alias is the table's alias in the statement ("" for none).
func (e *executor) matchRows(ctx context.Context, meta *tableMeta, alias string, where Expr, params []Value, need map[string]bool) ([]string, []map[string]Value, error) {
	need = maps.Clone(need)
	if need == nil {
		need = map[string]bool{}
	}
	if where != nil {
		needs, err := e.bindIn(ctx, where, meta, alias, "WHERE")
		if err != nil {
			return nil, nil, err
		}
		for k := range needs {
			need[k] = true
		}
	}
	wp, err := e.planWhere(ctx, where, meta, params)
	if err != nil {
		return nil, nil, err
	}
	return e.scan(ctx, scanRequest{meta: meta, where: wp, need: need}, params)
}

// maxUnionTerms caps the number of values pushed down as an index union. On
// RAM a union on a TAG key mirror may hold more (keyUnionLimit).
const maxUnionTerms = 1000

// flexDemandTerms caps a streamed join's fact key demand with Flex. There a
// fact that Search cannot narrow is read whole from flash, which costs far
// more than a larger union's per-term Search cost (#631), so the demand of
// a selective dimension (TPC-H Q8's 1,333 parts) may still be pushed down.
// Other unions, and every union without Flex, keep maxUnionTerms.
const flexDemandTerms = 4096

// demandTermLimit is the largest fact key demand starFactDimensionDemand
// builds and unionTerm pushes down. A correlated subquery's streamed join
// (outer set) keeps maxUnionTerms even with Flex: it runs once per distinct
// set of outer values (subqueryRows), so its union's cost repeats for each.
// TPC-H Q2's minimum supply cost runs for each of 747 parts; at SF1 on Flex
// its 1,987-supplier demand made each run's Search calls take about 32 ms,
// about 80 s in all, where each run's own part key selects four rows.
func (e *executor) demandTermLimit() int {
	if e.largeFactDemand() {
		return flexDemandTerms
	}
	return maxUnionTerms
}

// largeFactDemand reports whether a streamed join's fact key demand may
// exceed flexDemandTerms for a large fact (flexFactDemandLimit): with Flex,
// outside a correlated subquery's streamed join (demandTermLimit).
func (e *executor) largeFactDemand() bool {
	return e.store != nil && e.store.flexEnabled() && e.outer == nil
}

// flexDemandTermsMax bounds a large fact's key demand with Flex. On the
// TPC-DS SF1 Flex shard a union of n numeric point terms took about 0.2-0.3
// ms of Search per term to count or fetch (16,384 terms: 3.6-4.2 s), while
// customer_demographics' 1.92M rows took 9.7 s to read warm and far longer
// from flash (TPC-DS Q18, which needs 7,062 of them).
const flexDemandTermsMax = 16384

// flexDemandRowsPerTerm is the fact rows a demand term must spare: one term
// costs about as much Search time as reading 50-60 fact rows warm from the
// RAM tier, and much less than reading them from flash.
const flexDemandRowsPerTerm = 64

// flexFactDemandLimit is the key demand a fact of factRows rows accepts from
// a dimension of dimRows rows with Flex: above flexDemandTerms, up to
// flexDemandTermsMax and factRows/flexDemandRowsPerTerm terms, while the
// demand's expected candidates, a fact row per term for each dimension row
// the fact has (factRows/dimRows, rounded up), fit the shared candidate
// budget. A demand that selects more candidates than expected only costs its
// Search evaluation before the fact is read whole, as without it.
func flexFactDemandLimit(factRows, dimRows int64) int {
	if factRows <= 0 || dimRows <= 0 {
		return flexDemandTerms
	}
	fanout := factRows/dimRows + min(1, factRows%dimRows)
	limit := min(int64(flexDemandTermsMax), factRows/flexDemandRowsPerTerm, flexSharedCandidates.rows/fanout)
	return int(max(int64(flexDemandTerms), limit))
}

// unionTerm turns a membership predicate on an indexed column into a
// RediSearch union query: numeric `(@c:[v v] | @c:[w w])` or TAG `@c:{a | b}`.
// A semi-join (correlated EXISTS / IN) becomes one on its outer column, and
// a row IN one per indexed column (rowInTerm). An OR whose every operand
// requires `c = constant` (an IN list, also of rows: `(a = 1 AND b = 2) OR
// (a = 3 AND b = 4)`) becomes a union for each such indexed column c. A
// union holds at most maxUnionTerms values, or more on a TAG key mirror
// (longKeyUnionQuery).
func (e *executor) unionTerm(ctx context.Context, c Expr, meta *tableMeta, env *evalEnv) (string, bool, error) {
	var col *ColumnRef
	var values []Value
	switch x := c.(type) {
	case *Subquery:
		if x.semi != nil && !x.Not {
			return e.semiJoinTerm(ctx, x, meta)
		}
		if x.Kind != SubqueryIn || x.Not || x.correlated {
			return "", false, nil
		}
		if r, ok := x.X.(*RowExpr); ok {
			return e.rowInTerm(ctx, x, r, meta, env)
		}
		ref, ok := x.X.(*ColumnRef)
		if !ok || ref.Outer != 0 {
			return "", false, nil
		}
		rows, err := e.subqueryRows(ctx, x, env)
		if err != nil {
			return "", false, err
		}
		if len(rows) > keyTagUnionTermsMax {
			return "", false, nil
		}
		col = ref
		for _, r := range rows {
			values = append(values, r[0])
		}
	case *Binary:
		if x.Op != "OR" {
			return "", false, nil
		}
		var leaves []Expr
		var flatten func(Expr)
		flatten = func(n Expr) {
			if b, ok := n.(*Binary); ok && b.Op == "OR" {
				flatten(b.L)
				flatten(b.R)
				return
			}
			leaves = append(leaves, n)
		}
		flatten(x)
		limit := maxUnionTerms
		ranges := false
		var tag keyTagDemand
		if x.keyDemand {
			// starFactDimensionDemand already applied each dimension's limit.
			limit = e.demandTermLimit()
			if e.largeFactDemand() {
				limit = flexDemandTermsMax
			}
			ram := x.ramFactDemand && e.ramFactDemand(meta)
			if ram {
				limit = ramDemandTerms
			}
			ranges = ram || e.store != nil && e.store.flexEnabled()
			if name := demandColumn(leaves); ranges && name != "" {
				// With Flex, a demand on a column with a TAG key mirror is a
				// TAG union (keyTagUnionQuery), and a large fact's may hold up
				// to flexKeyTagTermsMax keys.
				if cm, ok := meta.column(name); ok {
					attr, tagged, err := e.store.keyTagIndexed(ctx, meta, cm)
					if err != nil {
						return "", false, err
					}
					if tagged {
						tag = keyTagDemand{col: name, attr: attr, numeric: len(leaves) <= limit}
						if e.largeFactDemand() {
							limit = max(limit, flexKeyTagTermsMax)
						}
					}
				}
			}
		}
		long := false
		if len(leaves) > limit {
			// A longer literal IN list may still be a union on a TAG key
			// mirror (longKeyUnionQuery); a key demand may not.
			if x.keyDemand || len(leaves) > keyTagUnionTermsMax {
				return "", false, nil
			}
			long = true
		}
		return e.orUnionTerms(ctx, leaves, meta, env, ranges, tag, long)
	default:
		return "", false, nil
	}
	cm, ok := meta.column(col.Name)
	if !ok || !cm.Indexed || !simpleName(cm.field()) {
		return "", false, nil
	}
	if len(values) > maxUnionTerms {
		return e.longKeyUnionQuery(ctx, meta, cm, values)
	}
	q, ok, _, err := e.keyUnionQuery(ctx, meta, cm, values)
	return q, ok, err
}

// orUnionTerms is unionTerm for the operands of an OR: the columns c with a
// conjunct `c = constant` in every operand, in the first operand's order,
// each give a union of their constants if c is indexed (keyUnionQuery, on a
// managed column's TAG key mirror). ranges builds an integer column's union from runs
// of consecutive keys (integerRunUnionQuery), or tag's column's on its TAG key
// mirror (keyTagUnionQuery). long (more than maxUnionTerms leaves) builds only
// the unions on TAG key mirrors that longKeyUnionQuery accepts.
func (e *executor) orUnionTerms(ctx context.Context, leaves []Expr, meta *tableMeta, env *evalEnv, ranges bool, tag keyTagDemand, long bool) (string, bool, error) {
	var cols []string
	eqs := make([]map[string]Expr, len(leaves))
	for j, leaf := range leaves {
		eqs[j] = map[string]Expr{}
		for _, c := range conjuncts(leaf, nil) {
			ref, op, other, ok := comparison(c)
			if !ok || op != "=" || ref.Outer != 0 {
				continue
			}
			if _, dup := eqs[j][ref.Name]; dup {
				continue
			}
			eqs[j][ref.Name] = other
			if j == 0 {
				cols = append(cols, ref.Name)
			}
		}
		cols = slices.DeleteFunc(cols, func(name string) bool { _, ok := eqs[j][name]; return !ok })
		if len(cols) == 0 {
			return "", false, nil
		}
	}
	var terms []string
	for _, name := range cols {
		cm, ok := meta.column(name)
		if !ok || !cm.Indexed || !simpleName(cm.field()) {
			continue
		}
		values := make([]Value, len(leaves))
		for j := range leaves {
			v, err := env.eval(eqs[j][name])
			if err != nil {
				return "", false, invalidArg(err)
			}
			values[j] = v
		}
		if long {
			q, ok, err := e.longKeyUnionQuery(ctx, meta, cm, values)
			if err != nil {
				return "", false, err
			}
			if ok {
				terms = append(terms, q)
			}
			continue
		}
		if !ranges {
			q, ok, _, err := e.keyUnionQuery(ctx, meta, cm, values)
			if err != nil {
				return "", false, err
			}
			if ok {
				terms = append(terms, q)
			}
			continue
		}
		build := integerRunUnionQuery
		if tag.attr != "" && name == tag.col {
			build = func(cm columnMeta, values []Value, z tzZone) (string, bool) {
				if q, ok := keyTagUnionQuery(cm, tag.attr, values, z); ok {
					return q, true
				}
				if !tag.numeric {
					return "", false
				}
				return integerRunUnionQuery(cm, values, z)
			}
		}
		if q, ok := build(cm, values, e.zone()); ok {
			terms = append(terms, q)
		}
	}
	if len(terms) == 0 {
		return "", false, nil
	}
	return strings.Join(terms, " "), true, nil
}

// unionQuery builds an index query matching rows whose column equals any of
// values: numeric `(@c:[v v] | @c:[w w])` or TAG `@c:{a | b}`. Values are
// converted to the column's type in the session time zone z.
func unionQuery(cm columnMeta, values []Value, z tzZone) (string, bool) {
	var parts []string
	for _, v := range values {
		if v.Null {
			continue
		}
		if lo, hi, ok, err := localBounds(v, cm.Type, z); ok {
			// Every local time that can read as v (see planWhere).
			if err != nil {
				return "", false
			}
			parts = append(parts, fmt.Sprintf("@%s:[%s %s]", cm.field(), lo, hi))
			continue
		}
		cv, err := coerceIn(v, cm.Type, z)
		if err != nil {
			continue // cannot equal any stored value
		}
		if cm.Type.Kind == KindString {
			// The tag the value is found by (see tags.go).
			lit, _, ok := tagLookup(cm, cv.S)
			if !ok {
				return "", false
			}
			parts = append(parts, lit)
		} else if cm.Type.Kind.indexedAsNumeric() {
			b := numericBound(cv) // +inf for NaN and +Infinity (see nan.go)
			parts = append(parts, fmt.Sprintf("@%s:[%s %s]", cm.field(), b, b))
		} else {
			return "", false
		}
	}
	if len(parts) == 0 {
		return noMatchQuery, true
	}
	q := "(" + strings.Join(parts, " | ") + ")"
	if cm.Type.Kind == KindString {
		q = fmt.Sprintf("@%s:{%s}", cm.field(), strings.Join(parts, " | "))
	}
	// Callers re-check the predicate on the rows, so the query may be wider.
	q, _ = widenMissing(q, cm, equalsAny(values, z))
	return q, true
}

// equalsAny reports whether a column's missing value m may equal one of
// values (see widenMissing).
func equalsAny(values []Value, z tzZone) func(Value) bool {
	return func(m Value) bool {
		for _, v := range values {
			r, err := binaryOp("=", m, v, z)
			if b, _ := truthy(r); err != nil || b {
				return true
			}
		}
		return false
	}
}

// integerRunUnionQuery is unionQuery for a streamed join's fact key demand
// with Flex (unionTerm): on an integer column, each run of consecutive keys
// becomes one range term `@c:[lo hi]`. On Flex a union costs about the same
// per term, point or range, whatever the term matches: on SSB SF1 lineorder
// about 0.55 s, so 1993's 365 dates take 7.5 s as 12 monthly ranges against
// about 200 s as single keys. The ranges hold exactly the keys, so the query
// matches the same rows, and the demand is still re-checked on every row.
// Other columns, or keys that are not of the column's own type, keep
// unionQuery's terms.
func integerRunUnionQuery(cm columnMeta, values []Value, z tzZone) (string, bool) {
	if !cm.Type.Kind.isInteger() {
		return unionQuery(cm, values, z)
	}
	keys := make([]int64, 0, len(values))
	for _, v := range values {
		if v.Null {
			continue
		}
		if v.T != cm.Type {
			return unionQuery(cm, values, z)
		}
		keys = append(keys, v.I)
	}
	if len(keys) == 0 {
		return unionQuery(cm, values, z)
	}
	slices.Sort(keys)
	keys = slices.Compact(keys)
	var parts []string
	for i := 0; i < len(keys); {
		j := i
		for j+1 < len(keys) && keys[j+1] == keys[j]+1 {
			j++
		}
		parts = append(parts, fmt.Sprintf("@%s:[%d %d]", cm.field(), keys[i], keys[j]))
		i = j + 1
	}
	q, _ := widenMissing("("+strings.Join(parts, " | ")+")", cm, equalsAny(values, z))
	return q, true
}

// widenMissing widens an index term on a column that has a missing value
// (see "Missing values" in defaults.go) to every row that may read it, the
// rows with __rowid <= MissingThrough, which the index can't tell apart from
// rows with a NULL, if the value satisfies the term's predicate (holds).
// widened reports whether it did; the predicate must then be re-checked on
// the rows.
func widenMissing(term string, col columnMeta, holds func(Value) bool) (string, bool) {
	if col.MissingThrough == 0 {
		return term, false
	}
	if m, err := decodeStored(col.Missing, col.Type); err == nil && !holds(m) {
		return term, false
	}
	return fmt.Sprintf("(%s | @%s:[-inf %d])", term, rowIDField, col.MissingThrough), true
}

// likePrefixTerm turns `col LIKE 'abc%'` on an indexed string column into a
// TAG prefix query `@col:{abc*}` (RediSearch needs at least two characters),
// on the prefix's tag (see tags.go). The caller re-checks the predicate.
func likePrefixTerm(c Expr, meta *tableMeta, env *evalEnv) (string, bool) {
	f, ok := c.(*Func)
	if !ok || f.Name != "LIKE" || len(f.Args) != 2 {
		return "", false
	}
	ref, ok := f.Args[0].(*ColumnRef)
	if !ok || ref.Outer != 0 || !isConstant(f.Args[1]) {
		return "", false
	}
	col, ok := meta.column(ref.Name)
	if !ok || !col.Indexed || col.Type.Kind != KindString || !simpleName(col.field()) {
		return "", false
	}
	pv, err := env.eval(f.Args[1])
	if err != nil || pv.Null {
		return "", false
	}
	pat := pv.Text()
	if !strings.HasSuffix(pat, "%") {
		return "", false
	}
	prefix := strings.TrimSuffix(pat, "%")
	if strings.ContainsAny(prefix, "%_") || strings.Contains(prefix, col.tagSep()) {
		return "", false
	}
	lit, ok := prefixLookup(prefix, col.tagSep())
	if !ok {
		return "", false
	}
	term, _ := widenMissing(fmt.Sprintf("@%s:{%s*}", col.field(), lit), col, func(m Value) bool {
		return strings.HasPrefix(m.S, prefix)
	})
	return term, true
}
