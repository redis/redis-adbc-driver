// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// flexMembershipField names the one attribute of the membership index that
// unmanaged Arrow creation and replacement build in Flex mode. Search on Flex
// refuses NOINDEX ("Disk index does not support NOINDEX fields"), so the
// attribute is a TAG on a field that no row has: unmanaged creation rejects
// column names beginning with "__". Search still counts every HASH under the
// prefix as a document, and no application value is indexed.
const flexMembershipField = "__adbc_membership"

// unmanagedMembershipSchema returns the SCHEMA arguments of the membership
// index that unmanaged Arrow creation and replacement build: the first
// column's field as a NOINDEX TAG, or flexMembershipField in Flex mode.
func (s *store) unmanagedMembershipSchema(meta *tableMeta) []any {
	if s.flexEnabled() {
		return []any{flexMembershipField, "TAG"}
	}
	return []any{meta.Columns[0].field(), "TAG", "NOINDEX"}
}

// unmanagedMembershipAttr reports whether attrs describe exactly the index
// unmanagedMembershipSchema builds, and whether its options are unchanged.
func (s *store) unmanagedMembershipAttr(meta *tableMeta, attrs []indexAttr) (shape, options bool) {
	field, flag := meta.Columns[0].field(), "NOINDEX"
	if s.flexEnabled() {
		field, flag = flexMembershipField, ""
	}
	if len(attrs) != 1 || attrs[0].identifier != field || attrs[0].name != field || attrs[0].typ != "TAG" ||
		flag != "" && !slices.Contains(attrs[0].options, flag) {
		return false, false
	}
	for _, option := range attrs[0].options {
		if option != "SEPARATOR ," && (flag == "" || option != flag) {
			return true, false
		}
	}
	return true, true
}

// Flex has no driver-owned row-ID directory for unmanaged data. Enumerate HASH
// candidates with SCAN, but let the application index decide membership using
// singleton INKEYS counts. A large bounded proof can replace the rest of
// an ordinary scan with the complete Search key inventory. Source values
// remain live and do not acquire snapshots.
type flexUnmanagedScan struct {
	partition      *unmanagedPartitionBucket
	pointRead      *unmanagedProjectionRead
	store          *store
	meta           *tableMeta
	scan           *keyScan
	prefix         int
	pending        []string
	seen           map[string]bool
	direct, closed bool
	membersReady   bool
}

func (d *flexUnmanagedScan) close() {
	d.closed = true
	d.scan = nil
	d.pending = nil
	d.seen = nil
}

const flexUnmanagedBatchRows = 128
const flexUnmanagedBatchBytes = 1 << 20
const flexUnmanagedKeyTerms = 4 * flexUnmanagedBatchRows

func unmanagedExactKeyType(t ColType) bool {
	// SQL equality can ignore CHAR padding or normalize typed aliases.
	return t.Kind == KindString && !t.isChar() && t.Alias == "" && !t.taggedNested()
}

func unmanagedKeyInScope(meta *tableMeta, key string) bool {
	if !unmanagedSourceKey(key) {
		return false
	}
	if !meta.UnmanagedForeign {
		return isRowKey(meta.prefix(), key)
	}
	return slices.ContainsFunc(meta.UnmanagedPrefixes, func(prefix string) bool {
		return strings.HasPrefix(key, prefix)
	})
}

func localUnmanagedKey(expr Expr) bool {
	// Unbounded text casts preserve the physical key. A length modifier
	// can truncate a key, so the cast result need not name the source HASH.
	for {
		cast, ok := expr.(*Cast)
		if !ok {
			break
		}
		if !unboundedKeyCast(cast) {
			return false
		}
		expr = cast.X
	}
	ref, ok := expr.(*ColumnRef)
	return ok && ref.Name == keyField && flexLocalColumn(ref)
}

func unboundedKeyCast(cast *Cast) bool {
	return cast.OnError == nil && cast.T.Length == 0 && unmanagedExactKeyType(cast.T)
}

func flexLocalColumn(ref *ColumnRef) bool {
	return ref.Name != "*" && ref.Outer == 0 && ref.item == "" && ref.whole == nil && ref.outerAgg == nil
}

// Keep only row operands that can be evaluated without running an expression
// on rows that the projected key proof will skip.
func flexMembershipKeyColumn(env *evalEnv, operand Expr) (keyColumn, width int, affixes []flexKeyAffix, ok bool) {
	if parts, ok := keyAffixes(env, operand); ok {
		return 0, 1, parts, true
	}
	row, ok := operand.(*RowExpr)
	if !ok {
		return 0, 0, nil, false
	}
	keyColumn = -1
	for i, item := range row.Items {
		if parts, ok := keyAffixes(env, item); ok {
			if keyColumn < 0 {
				keyColumn = i
				affixes = parts
			}
			continue
		}
		switch x := item.(type) {
		case *ColumnRef:
			if !flexLocalColumn(x) {
				return 0, 0, nil, false
			}
		case *Literal:
		default:
			return 0, 0, nil, false
		}
	}
	return keyColumn, len(row.Items), affixes, keyColumn >= 0
}

// Accept literal or bound values, text casts, concatenation and array
// constructors. Do not start a function call or subquery to discover keys.
func flexKeyConstant(expr Expr) bool {
	switch x := expr.(type) {
	case *Literal, *Param:
		return true
	case *Cast:
		return x.OnError == nil &&
			(unmanagedExactKeyType(x.T) || x.T.Kind == KindArray && unmanagedExactKeyType(x.T.element())) &&
			flexKeyConstant(x.X)
	case *Binary:
		return x.Op == "||" && flexKeyConstant(x.L) && flexKeyConstant(x.R)
	case *Func:
		if x.Name != "__ARRAY" || len(x.Args) > flexUnmanagedKeyTerms {
			return false
		}
		for _, arg := range x.Args {
			if !flexKeyConstant(arg) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

type flexKeyAffix struct {
	text   string
	prefix bool
}

// keyAffixes describes a physical key surrounded by exact, non-NULL text.
// Walk the concatenations from the outside in so they can be removed in order.
func keyAffixes(env *evalEnv, expr Expr) ([]flexKeyAffix, bool) {
	var parts []flexKeyAffix
	bytes := 0
	for {
		if cast, ok := expr.(*Cast); ok && unboundedKeyCast(cast) {
			expr = cast.X
			continue
		}
		if localUnmanagedKey(expr) {
			return parts, true
		}
		b, ok := expr.(*Binary)
		if !ok || b.Op != "||" || len(parts) >= flexUnmanagedKeyTerms {
			return nil, false
		}
		constant, next := b.R, b.L
		prefix := flexKeyConstant(b.L)
		if prefix {
			if flexKeyConstant(b.R) {
				return nil, false
			}
			constant, next = b.L, b.R
		} else if !flexKeyConstant(constant) {
			return nil, false
		}
		v, err := env.eval(constant)
		if err != nil || v.Null || !unmanagedExactKeyType(v.T) || len(v.S) > flexUnmanagedBatchBytes-bytes {
			return nil, false
		}
		bytes += len(v.S)
		parts = append(parts, flexKeyAffix{text: v.S, prefix: prefix})
		expr = next
	}
}

func (set *flexUnmanagedKeySet) arrayKeys(env *evalEnv, f *Func, negated bool) (bool, bool) {
	if f.Name != "__ARRAY_COMPARE" || len(f.Args) != 4 {
		return false, false
	}
	op, opOK := f.Args[2].(*Literal)
	quantifier, quantifierOK := f.Args[3].(*Literal)
	if !opOK || !quantifierOK || !flexKeyConstant(f.Args[1]) {
		return false, false
	}
	if (!negated && op.V.S != "=") || (negated && op.V.S != "<>" && op.V.S != "!=") {
		return false, false
	}
	parts, ok := keyAffixes(env, f.Args[0])
	if !ok {
		return false, false
	}
	// NOT (k <> ANY(a)) has the same truth value as k = ALL(a),
	// and NOT (k <> ALL(a)) has the same truth value as k = ANY(a).
	all := (quantifier.V.I != 0) != negated
	set.orderedGuard = set.orderedGuard || negated || all || len(parts) > 0
	v, err := env.eval(f.Args[1])
	if err != nil {
		return false, false
	}
	if v.Null {
		return true, true
	}
	if v.T.Kind != KindArray || !unmanagedExactKeyType(v.T.element()) {
		return false, false
	}
	return set.addAffixedValues(v.fields(), parts, all, false)
}

func (set *flexUnmanagedKeySet) addAllValues(values []Value) (bool, bool) {
	if len(values) == 0 || len(values) > flexUnmanagedKeyTerms {
		return false, false // ALL over an empty input is true for every key.
	}
	// A non-NULL equality rules out every other key, even if another
	// element makes the result NULL or false for the candidate itself.
	first := -1
	for i, value := range values {
		if value.Null {
			continue
		}
		if !unmanagedExactKeyType(value.T) {
			return false, false
		}
		if first < 0 {
			first = i
		}
	}
	if first < 0 {
		return true, true
	}
	return set.addValues(values[first:first+1], false)
}

// flexLiteralLikeKey recognizes a case-sensitive pattern that matches one
// byte string. LIKE works on runes, so a replacement rune could also match
// invalid UTF-8 bytes in an application-owned Redis key.
func flexLiteralLikeKey(env *evalEnv, f *Func) (Value, bool) {
	if len(f.Args) < 2 || len(f.Args) > 3 || !flexKeyConstant(f.Args[1]) {
		return Value{}, false
	}
	pattern, err := env.eval(f.Args[1])
	if err != nil || !unmanagedExactKeyType(pattern.T) {
		return Value{}, false
	}
	escape := rune(-1)
	if len(f.Args) == 3 {
		if !flexKeyConstant(f.Args[2]) {
			return Value{}, false
		}
		v, err := env.eval(f.Args[2])
		if err != nil || !unmanagedExactKeyType(v.T) {
			return Value{}, false
		}
		if v.Null {
			return nullValue(typeString), true
		}
		if v.S != "" {
			r, size := utf8.DecodeRuneInString(v.S)
			if r == utf8.RuneError || size != len(v.S) {
				return Value{}, false
			}
			escape = r
		}
	}
	if pattern.Null {
		return nullValue(typeString), true
	}
	if len(pattern.S) > flexUnmanagedBatchBytes {
		return Value{}, false
	}
	var key strings.Builder
	escaped := false
	for _, r := range pattern.S {
		if r == utf8.RuneError {
			return Value{}, false
		}
		if !escaped {
			switch r {
			case escape:
				escaped = true
				continue
			case '%', '_':
				return Value{}, false
			}
		}
		key.WriteRune(r)
		escaped = false
	}
	return stringValue(key.String()), !escaped
}

func (set *flexUnmanagedKeySet) keyBound(env *evalEnv, expr Expr) (string, string, bool) {
	b, ok := expr.(*Binary)
	if !ok || b.nested || b.keyDemand {
		return "", "", false
	}
	switch b.Op {
	case ">=", "<=":
		return set.keyComparison(env, b)
	case "OR":
		return set.rowKeyBound(env, b)
	default:
		return "", "", false
	}
}

// The row comparison rewrite has the form k > bound OR
// (k = bound AND tail), or the corresponding '<' form. The tail
// can affect the result only for the boundary key.
func (set *flexUnmanagedKeySet) rowKeyBound(env *evalEnv, b *Binary) (string, string, bool) {
	order, ok := b.L.(*Binary)
	if !ok || !order.nested || order.keyDemand || (order.Op != "<" && order.Op != ">") {
		return "", "", false
	}
	tie, ok := b.R.(*Binary)
	if !ok || tie.Op != "AND" || tie.nested || tie.keyDemand {
		return "", "", false
	}
	equal, ok := tie.L.(*Binary)
	if !ok || !equal.nested || equal.keyDemand || equal.Op != "=" {
		return "", "", false
	}
	op, key, ok := set.keyComparison(env, order)
	if !ok {
		return "", "", false
	}
	_, equalKey, ok := set.keyComparison(env, equal)
	if !ok || equalKey != key {
		return "", "", false
	}
	return op + "=", key, true
}

func (set *flexUnmanagedKeySet) keyComparison(env *evalEnv, b *Binary) (string, string, bool) {
	op, ref, bound := b.Op, b.L, b.R
	if localUnmanagedKey(bound) {
		op, ref, bound = flipOp[op], bound, ref
	}
	if !localUnmanagedKey(ref) {
		return "", "", false
	}
	value, ok := set.keyValue(env, bound)
	if !ok || value.Null || !unmanagedExactKeyType(value.T) {
		return "", "", false
	}
	return op, value.S, true
}

// Two leading, inclusive, opposing bounds on the same byte string prove
// that only that key can reach the rest of the AND expression.
func (set *flexUnmanagedKeySet) singletonRange(env *evalEnv, first, second Expr) (Value, bool) {
	firstOp, firstKey, ok := set.keyBound(env, first)
	if !ok {
		return Value{}, false
	}
	secondOp, secondKey, ok := set.keyBound(env, second)
	if !ok || firstOp == secondOp || firstKey != secondKey {
		return Value{}, false
	}
	return stringValue(firstKey), true
}

type flexUnmanagedKeySet struct {
	values       []Value
	nodes        int
	probeRows    int
	orderedGuard bool
}

// collect proves that the expression cannot match outside the collected keys.
// It also reports whether the predicate could be NULL outside those keys, in
// which case a leading AND operand cannot safely short-circuit its right side.
func (set *flexUnmanagedKeySet) collect(env *evalEnv, expr Expr) (nullable, ok bool) {
	set.nodes++
	if set.nodes >= 3*flexUnmanagedKeyTerms {
		return false, false
	}
	switch x := expr.(type) {
	case *Case:
		set.orderedGuard = true
		return set.caseKeys(env, x)
	case *Unary:
		switch x.Op {
		case "IS TRUE":
			_, ok := set.collect(env, x.X)
			return false, ok
		case "IS FALSE":
			set.orderedGuard = true
			_, ok := set.negatedKeys(env, x.X)
			return false, ok
		case "NOT":
			return set.negatedKeys(env, x.X)
		default:
			return false, false
		}
	case *Binary:
		nullSafe := false
		// Row comparisons can mark their scalar items as nested. A leading
		// equality on the physical key still bounds that row comparison.
		// The checks below require a scalar key and a byte-exact value.
		if x.keyDemand || (x.nested && x.Op != "=" && x.Op != "IS NOT DISTINCT FROM") {
			return false, false
		}
		switch x.Op {
		case "OR":
			leftNull, ok := set.collect(env, x.L)
			if !ok {
				return false, false
			}
			rightNull, ok := set.collect(env, x.R)
			return leftNull || rightNull, ok
		case "AND":
			// Follow the leading guard without charging residual conjuncts
			// against the number of key branches we can inspect.
			guard := x
			for b, ok := guard.L.(*Binary); ok && b.Op == "AND" && !b.nested && !b.keyDemand; b, ok = guard.L.(*Binary) {
				guard = b
			}
			second := guard.R
			for b, ok := second.(*Binary); ok && b.Op == "AND" && !b.nested && !b.keyDemand; b, ok = second.(*Binary) {
				second = b.L
			}
			if key, ok := set.singletonRange(env, guard.L, second); ok {
				if len(set.values) >= flexUnmanagedKeyTerms {
					return false, false
				}
				set.values = append(set.values, key)
				return false, true
			}
			leftNull, ok := set.collect(env, guard.L)
			return false, ok && !leftNull
		case "IS NOT DISTINCT FROM":
			nullSafe = true
		case "=", "IS DISTINCT FROM":
		default:
			return false, false
		}
		key, other := x.L, x.R
		if wantTrue, ok := flexBooleanLiteral(other); ok {
			return set.booleanComparisonKeys(env, x.Op, key, wantTrue)
		}
		if wantTrue, ok := flexBooleanLiteral(key); ok {
			return set.booleanComparisonKeys(env, x.Op, other, wantTrue)
		}
		if x.Op == "IS DISTINCT FROM" {
			return false, false
		}
		parts, ok := keyAffixes(env, key)
		if !ok {
			parts, ok = keyAffixes(env, other)
			other = key
		}
		if !ok {
			return false, false
		}
		v, ok := set.keyValue(env, other)
		if !ok {
			return false, false
		}
		return set.addAffixedValues([]Value{v}, parts, false, nullSafe)
	case *Func:
		switch x.Name {
		case "COALESCE":
			set.orderedGuard = true
			return set.coalesceKeys(env, x)
		case "LIKE":
			v, ok := flexLiteralLikeKey(env, x)
			if !ok {
				return false, false
			}
			parts, ok := keyAffixes(env, x.Args[0])
			if !ok {
				return false, false
			}
			return set.addAffixedValues([]Value{v}, parts, false, false)
		default:
			return set.arrayKeys(env, x, false)
		}
	case *Subquery:
		return set.subqueryKeys(env, x, false)
	default:
		return false, false
	}
}

// Values without the fixed text cannot equal the concatenated key. For ALL,
// one such value makes the predicate false, even when other values are NULL.
func (set *flexUnmanagedKeySet) addAffixedValues(values []Value, parts []flexKeyAffix, all, nullSafe bool) (bool, bool) {
	if len(parts) > 0 {
		set.orderedGuard = true
		if len(values) > flexUnmanagedKeyTerms || (!all && len(values) > flexUnmanagedKeyTerms-len(set.values)) {
			return false, false
		}
		keys := make([]Value, 0, len(values))
		for _, v := range values {
			if v.Null {
				keys = append(keys, v)
				continue
			}
			if !unmanagedExactKeyType(v.T) {
				return false, false
			}
			if key, ok := stripKeyAffixes(v.S, parts); ok {
				keys = append(keys, stringValue(key))
			}
		}
		if all && len(keys) != len(values) {
			return false, true
		}
		values = keys
	}
	if all {
		return set.addAllValues(values)
	}
	return set.addValues(values, nullSafe)
}

func stripKeyAffixes(key string, parts []flexKeyAffix) (string, bool) {
	for _, part := range parts {
		var ok bool
		if part.prefix {
			key, ok = strings.CutPrefix(key, part.text)
		} else {
			key, ok = strings.CutSuffix(key, part.text)
		}
		if !ok {
			return "", false
		}
	}
	return key, true
}

func (set *flexUnmanagedKeySet) keyValue(env *evalEnv, expr Expr) (Value, bool) {
	if flexKeyConstant(expr) {
		value, err := env.eval(expr)
		return value, err == nil
	}
	value, ok := set.scalarKeyValue(env, expr)
	set.orderedGuard = set.orderedGuard || ok
	return value, ok
}

func (set *flexUnmanagedKeySet) negatedKeys(env *evalEnv, expr Expr) (bool, bool) {
	switch x := expr.(type) {
	case *Func:
		return set.arrayKeys(env, x, true)
	case *Subquery:
		return set.subqueryKeys(env, x, true)
	case *Binary:
		positive := *x
		switch x.Op {
		case "<>":
			positive.Op = "="
		case "IS DISTINCT FROM":
			positive.Op = "IS NOT DISTINCT FROM"
		default:
			return false, false
		}
		return set.collect(env, &positive)
	case *Unary:
		set.orderedGuard = true
		switch x.Op {
		case "NOT":
			return set.collect(env, x.X)
		case "IS TRUE":
			nullable, ok := set.collect(env, &Unary{Op: "NOT", X: x.X})
			return false, ok && !nullable
		case "IS FALSE":
			nullable, ok := set.collect(env, x.X)
			return false, ok && !nullable
		}
	}
	return false, false
}

// A Boolean comparison uses the corresponding truth test for key discovery.
// The original expression still runs on every fetched row.
func (set *flexUnmanagedKeySet) booleanComparisonKeys(env *evalEnv, op string, predicate Expr, wantTrue bool) (bool, bool) {
	set.orderedGuard = true
	if op == "IS DISTINCT FROM" {
		wantTrue = !wantTrue
	}
	if !wantTrue {
		predicate = &Unary{Op: "NOT", X: predicate}
	}
	nullable, ok := set.collect(env, predicate)
	switch op {
	case "=":
		return nullable, ok
	case "IS NOT DISTINCT FROM":
		return false, ok
	case "IS DISTINCT FROM":
		// DISTINCT accepts NULL. Use the opposite proof only when there
		// cannot be a NULL outside its candidate keys.
		return false, ok && !nullable
	}
	return false, false
}

func flexBooleanLiteral(expr Expr) (bool, bool) {
	lit, ok := expr.(*Literal)
	if !ok || lit.V.T.Kind != KindBool || lit.V.Null {
		return false, false
	}
	return lit.V.I != 0, true
}

func (set *flexUnmanagedKeySet) addValues(values []Value, nullSafe bool) (nullable, ok bool) {
	if len(values) > flexUnmanagedKeyTerms-len(set.values) {
		return false, false
	}
	for _, v := range values {
		if !v.Null && !unmanagedExactKeyType(v.T) {
			return false, false
		}
		nullable = nullable || v.Null && !nullSafe
	}
	set.values = append(set.values, values...)
	return nullable, true
}

// Outside the keys of all WHEN conditions, CASE skips every THEN branch.
func (set *flexUnmanagedKeySet) caseKeys(env *evalEnv, c *Case) (bool, bool) {
	nullable, ok := flexFalseOrNull(c.Else)
	if !ok || c.Operand != nil && !localUnmanagedKey(c.Operand) {
		return false, false
	}
	for _, branch := range c.Whens {
		guard := branch.When
		if c.Operand != nil {
			guard = &Binary{Op: "=", L: c.Operand, R: guard}
		}
		if _, ok := set.collect(env, guard); !ok {
			return false, false
		}
	}
	return nullable, true
}

// Outside all candidate keys, the first non-NULL COALESCE argument is false.
func (set *flexUnmanagedKeySet) coalesceKeys(env *evalEnv, f *Func) (bool, bool) {
	if len(f.Args) > flexUnmanagedKeyTerms {
		return false, false
	}
	nullable := true
	for _, arg := range f.Args {
		argNull, ok := flexFalseOrNull(arg)
		if !ok {
			argNull, ok = set.collect(env, arg)
			if !ok {
				return false, false
			}
		}
		nullable = nullable && argNull
	}
	return nullable, true
}

func flexFalseOrNull(expr Expr) (nullable, ok bool) {
	if expr == nil { // CASE with no ELSE
		return true, true
	}
	lit, ok := expr.(*Literal)
	if !ok || lit.V.T.Kind != KindBool && lit.V.T.Kind != KindNull {
		return false, false
	}
	return lit.V.Null, lit.V.Null || lit.V.I == 0
}

// subqueryKeys reuses the original subquery's materialized rows. An unread
// body must be safe to evaluate before the ordinary SQL predicate runs.
func (set *flexUnmanagedKeySet) subqueryKeys(env *evalEnv, sq *Subquery, negated bool) (bool, bool) {
	e := env.exec
	if e == nil || e.cache == nil || e.planOnly {
		return false, false
	}
	if sq.Kind == SubqueryExists {
		if sq.Not || negated {
			return false, false
		}
		values, ok := set.existsKeys(env, sq)
		if !ok {
			return false, false
		}
		return set.addValues(values, false)
	}
	if sq.correlated || sq.semi != nil || sq.rowCompare {
		return false, false
	}
	all := false
	switch sq.Kind {
	case SubqueryIn:
		// Negating NOT IN also covers negated <> ALL, represented as NOT IN.
		if sq.Not != negated {
			return false, false
		}
	case SubqueryAll:
		if sq.Not || negated || sq.Op != "=" {
			return false, false
		}
		all = true
	case SubqueryAny:
		if sq.Not || !negated || sq.Op != "<>" {
			return false, false
		}
		all = true // NOT (key <> ANY (...)) has the same truth value as equality ALL.
	default:
		return false, false
	}
	keyColumn, width, parts, ok := flexMembershipKeyColumn(env, sq.X)
	if !ok || all && width != 1 {
		return false, false
	}
	set.orderedGuard = set.orderedGuard || negated || all
	rows, ok := set.keySubqueryRows(env, sq, keyColumn)
	if !ok {
		return false, false
	}
	if len(rows) > flexUnmanagedKeyTerms || !all && len(rows) > flexUnmanagedKeyTerms-len(set.values) {
		return false, false
	}
	values := make([]Value, 0, len(rows))
	for _, row := range rows {
		if len(row) != width || (width > 1 && row[keyColumn].Null) {
			// A NULL key in a tuple can leave the comparison unknown
			// outside the candidate set, where other predicates may run.
			return false, false
		}
		values = append(values, row[keyColumn])
	}
	return set.addAffixedValues(values, parts, all, false)
}

// A scalar subquery supplies a key only after its row count is known.
// The ordinary predicate still owns cardinality errors.
func (set *flexUnmanagedKeySet) scalarKeyValue(env *evalEnv, expr Expr) (Value, bool) {
	var sq *Subquery
	column, width := 0, 1
	switch x := expr.(type) {
	case *Subquery:
		sq = x
		if sq.Width != 0 || sq.rowCompare {
			return Value{}, false
		}
	case *RowColumn:
		sq = x.Sub
		if !sq.rowCompare {
			return Value{}, false
		}
		column, width = x.Index, sq.Width
	default:
		return Value{}, false
	}
	if sq.Kind != SubqueryScalar || sq.Not || sq.semi != nil || sq.plan == nil ||
		len(sq.plan.items) != width || column < 0 || column >= width {
		return Value{}, false
	}
	typ := sq.plan.items[column].typ
	if !unmanagedExactKeyType(typ) {
		return Value{}, false
	}
	rows, ok := set.keySubqueryRows(env, sq, column)
	if !ok || len(rows) > 1 {
		return Value{}, false
	}
	if len(rows) == 0 {
		return nullValue(typ), true
	}
	if len(rows[0]) != width {
		return Value{}, false
	}
	return rows[0][column], true
}

func (set *flexUnmanagedKeySet) keySubqueryRows(env *evalEnv, sq *Subquery, keyColumn int) ([][]Value, bool) {
	e := env.exec
	if e == nil || e.cache == nil || e.planOnly || sq.correlated {
		return nil, false
	}
	if rows, ok := e.cache.sub[sq]; ok {
		return rows, true
	}
	if !set.allowSubquery(env.ctx, sq.plan, keyColumn) {
		return nil, false
	}
	rows, err := e.subqueryRows(env.ctx, sq, env)
	if err != nil {
		return nil, false // only the ordinary residual decides if the branch reports an error
	}
	return rows, true
}

// existsKeys uses the complete key set of a single equality correlation to
// the physical key. The semi-join planner has checked the correlation and
// the residual still evaluates EXISTS on every fetched row.
func (set *flexUnmanagedKeySet) existsKeys(env *evalEnv, sq *Subquery) ([]Value, bool) {
	sj := sq.semi
	if sj == nil || len(sj.outer) != 1 || sj.outer[0].name != keyField || len(sj.resid) != 0 ||
		!unmanagedExactKeyType(sj.types[0]) {
		return nil, false
	}
	e := env.exec
	r := e.cache.semi[sq]
	if r == nil || !r.built {
		if r != nil && (r.failed || r.projectedErr != nil) || !set.allowSubquery(env.ctx, sj.plan, 0) {
			return nil, false
		}
		// Only build this bounded body. The shared semi-join path may
		// evaluate other predicates, which this disjunction need not visit.
		r = &semiResult{eager: true}
		b := newSemiBuilder(e, sq, r)
		subqueryStats.semiJoins.Add(1)
		if err := e.isolatedChild().visitSelectRows(env.ctx, sj.plan, e.params, b.add); err != nil {
			return nil, false
		}
		b.finish()
		e.cache.semi[sq] = r
	}
	if len(r.distinct) != 1 || len(r.distinct[0]) > flexUnmanagedKeyTerms-len(set.values) {
		return nil, false
	}
	return r.distinct[0], true
}

// allowSubquery bounds speculative reads across all arms using materialized
// rows or immutable snapshot counts. Limit speculation to a plain projection
// and predicates that cannot touch session state or execute another query.
func (set *flexUnmanagedKeySet) allowSubquery(ctx context.Context, p *selectPlan, keyColumn int) bool {
	if p == nil || p.sel == nil || p.meta == nil || keyColumn < 0 || keyColumn >= len(p.items) || !unmanagedExactKeyType(p.items[keyColumn].typ) ||
		p.setop != nil || p.recursive != nil || p.aggregate || p.grouping != nil || p.windowed() ||
		len(p.order) != 0 || p.having != nil || p.distinct || len(p.distinctOn) != 0 || len(p.sel.With) != 0 {
		return false
	}
	for _, expr := range []Expr{p.sel.LimitExpr, p.sel.OffsetExpr} {
		switch expr.(type) {
		case nil, *Literal, *Param:
		default:
			return false
		}
	}
	columns := make(map[string]bool, len(p.items))
	projectedBytes := int64(0)
	boundedWidth := true
	for _, item := range p.items {
		col, ok := item.expr.(*ColumnRef)
		if !ok || !flexLocalColumn(col) {
			return false
		}
		columns[col.Name] = true
		switch {
		case item.typ.Kind.isInteger():
			projectedBytes += 20 // sign and decimal digits of a stored int64
		case unmanagedExactKeyType(item.typ) && item.typ.Length > 0:
			projectedBytes += int64(item.typ.Length) * utf8.UTFMax
		default:
			boundedWidth = false
		}
	}
	readsOtherColumn := false
	if exprContains(p.sel.Where, func(x Expr) bool {
		switch n := x.(type) {
		case *Literal, *IsNull:
			return false
		case *ColumnRef:
			readsOtherColumn = readsOtherColumn || !columns[n.Name]
			return !flexLocalColumn(n)
		case *Binary:
			switch n.Op {
			case "AND", "OR", "=", "IS NOT DISTINCT FROM":
				return false
			default:
				return true
			}
		default:
			return true
		}
	}) {
		return false
	}
	m := p.meta
	if m.lazy != nil || m.join != nil || m.group != nil || m.view != nil {
		return false
	}
	remaining := int64(flexUnmanagedKeyTerms - set.probeRows)
	rows := int64(0)
	if m.isMem {
		rows = int64(m.memLen())
	} else {
		// With several projected columns, require a bound on their combined
		// size and keep filters within the same projection. Unbounded scalar
		// reads keep their existing one-batch speculative read budget.
		if readsOtherColumn || !boundedWidth || projectedBytes > flexUnmanagedBatchBytes/flexUnmanagedKeyTerms {
			if len(p.items) > 1 {
				return false
			}
			remaining = int64(flexUnmanagedBatchRows - set.probeRows)
		}
		scope := snapshotOf(ctx)
		if scope == nil || scope.pin == nil || !managedRowIDTable(m) || m.SnapshotRows == nil ||
			snapshotOwns(ctx, m.prefix()) || validateSnapshotDescriptor(ctx, m) != nil {
			return false
		}
		for _, seg := range m.snapshotSegments() {
			if seg.Rows > remaining-rows {
				return false
			}
			rows += seg.Rows
		}
	}
	if rows > remaining {
		return false
	}
	set.probeRows += int(rows)
	return true
}

// Find the bounded set of byte-exact keys for an explicit key predicate.
// The application index still proves membership and the full SQL predicate
// still runs on fetched rows.
func flexExplicitUnmanagedKeys(meta *tableMeta, env *evalEnv, expr Expr) ([]string, bool) {
	return flexUnmanagedKeysForConjunct(meta, env, expr, true, true)
}

func flexUnmanagedKeysForConjunct(meta *tableMeta, env *evalEnv, expr Expr, first, last bool) ([]string, bool) {
	var set flexUnmanagedKeySet
	nullable, ok := set.collect(env, expr)
	// A guard sensitive to conjunct order needs to come first. A NULL
	// outside its keys still allows the evaluator to visit later conjuncts.
	if !ok || set.orderedGuard && (!first || nullable && !last) {
		return nil, false
	}
	return flexUnmanagedKeysInScope(meta, set.values)
}

func flexPlanUnmanagedKeys(meta *tableMeta, env *evalEnv, parts []Expr) ([]string, bool) {
	if len(parts) == 1 {
		return flexExplicitUnmanagedKeys(meta, env, parts[0])
	}
	// The planner has flattened top-level conjunctions. Only the first
	// two can restrict a range without skipping an earlier SQL predicate.
	if len(parts) >= 2 {
		var set flexUnmanagedKeySet
		if key, ok := set.singletonRange(env, parts[0], parts[1]); ok {
			return flexUnmanagedKeysInScope(meta, []Value{key})
		}
	}
	for i, part := range parts {
		if keys, ok := flexUnmanagedKeysForConjunct(meta, env, part, i == 0, i == len(parts)-1); ok {
			return keys, true
		}
	}
	return nil, false
}

func flexUnmanagedKeysInScope(meta *tableMeta, values []Value) ([]string, bool) {
	var keys []string
	seen := make(map[string]bool)
	bytes := 0
	for _, value := range values {
		if value.Null || seen[value.S] || !unmanagedKeyInScope(meta, value.S) {
			continue
		}
		bytes += len(value.S) + len(meta.index()) + 128
		if bytes > flexUnmanagedBatchBytes {
			return nil, false
		}
		seen[value.S] = true
		keys = append(keys, value.S)
	}
	return keys, true
}

func (d *flexUnmanagedScan) next(ctx context.Context) (keys []string, rows []aggRow, err error) {
	defer func() {
		if err != nil {
			d.close()
		}
	}()
	if d.closed {
		return nil, nil, io.EOF
	}
	if err := cancelled(ctx); err != nil {
		return nil, nil, err
	}
	if err := d.store.checkKeys(ctx, d.meta, false); err != nil {
		return nil, nil, err
	}
	if err := d.checkIndex(ctx); err != nil {
		return nil, nil, err
	}
	if d.direct {
		if len(d.pending) == 0 {
			return nil, nil, io.EOF
		}
		if !d.membersReady {
			// Prove all explicit candidates before emitting any page. A single
			// complete index reply can resolve misses from every request batch.
			d.pending, err = d.store.flexUnmanagedMembers(ctx, d.meta, d.pending, true)
			if err != nil {
				return nil, nil, err
			}
			d.membersReady = true
		}
	}
	for !d.direct && len(d.pending) == 0 {
		if d.scan == nil {
			if d.prefix >= len(d.meta.UnmanagedPrefixes) {
				return nil, nil, io.EOF
			}
			prefix := d.meta.UnmanagedPrefixes[d.prefix]
			client := d.store.client
			if d.partition != nil {
				client = d.store.redis(ctx)
			}
			d.scan, err = (&hashConn{client: client}).scanKeys(ctx, prefix, "hash")
			if err != nil {
				return nil, nil, err
			}
			d.scan.match = retainedByteGlob(prefix)
		}
		page, done, err := d.scan.next(ctx)
		if err != nil {
			return nil, nil, err
		}
		if d.partition != nil {
			if err := d.partition.scanPage(len(page)); err != nil {
				return nil, nil, err
			}
		}
		prefix := d.meta.UnmanagedPrefixes[d.prefix]
		for _, key := range page {
			if !strings.HasPrefix(key, prefix) || !unmanagedSourceKey(key) {
				return nil, nil, errorf(adbc.StatusInvalidData, "unmanaged source SCAN returned an out-of-scope key")
			}
			if d.partition != nil {
				if len(key) > unmanagedPartitionMaxKeyBytes {
					return nil, nil, stateErrorf("53200", "unmanaged partition source key exceeds 1 MiB")
				}
				if !d.partition.owns(key) {
					continue
				}
			}
			if _, seen := d.seen[key]; seen {
				continue
			}
			if d.partition != nil {
				if err := d.partition.retainKey(key, len(d.seen)); err != nil {
					return nil, nil, err
				}
			}
			d.seen[key] = false
			if !d.meta.UnmanagedForeign && !isRowKey(d.meta.prefix(), key) {
				continue
			}
			d.pending = append(d.pending, key)
		}
		if done {
			d.scan = nil
			d.prefix++
		}
	}
	// Bound both command count and request bytes. Redis SCAN COUNT is a hint;
	// consume a potentially larger scan reply in small membership/fetch batches.
	end, err := flexUnmanagedBatchLen(d.meta.index(), d.pending)
	if err != nil {
		return nil, nil, err
	}
	keys = d.pending[:end]
	d.pending = d.pending[end:]
	if !d.direct {
		var inventory []string
		var inventoryTarget *[]string
		if d.partition == nil {
			inventoryTarget = &inventory
		}
		keys, err = d.store.flexUnmanagedMembersWithInventory(ctx, d.meta, keys, false, inventoryTarget)
		if err != nil {
			return nil, nil, err
		}
		if inventory != nil {
			d.useIndexInventory(inventory)
			if len(d.pending) == 0 {
				return nil, nil, io.EOF
			}
			end, err = flexUnmanagedBatchLen(d.meta.index(), d.pending)
			if err != nil {
				return nil, nil, err
			}
			keys, d.pending = d.pending[:end], d.pending[end:]
		} else if inventoryTarget != nil {
			for _, key := range keys {
				d.seen[key] = true
			}
		}
	}
	if d.partition != nil {
		rows, err = d.store.fetchUnmanagedPartitionRows(ctx, keys)
	} else if d.pointRead != nil {
		rows, err = d.pointRead.read(ctx, keys)
	} else {
		rows, err = d.store.fetchKeyRows(ctx, keys, nil)
	}
	if err != nil {
		return nil, nil, err
	}
	// No page may escape after the source definition or catalog lease failed.
	if err := d.checkIndex(ctx); err != nil {
		return nil, nil, err
	}
	if err := d.store.checkKeys(ctx, d.meta, false); err != nil {
		return nil, nil, err
	}
	return keys, rows, nil
}

func (d *flexUnmanagedScan) useIndexInventory(keys []string) {
	// A seen value of false identifies a key that was discovered by SCAN
	// but has not been returned. Include it if the index lists it now.
	pending := keys[:0]
	for _, key := range keys {
		if unmanagedKeyInScope(d.meta, key) && !d.seen[key] {
			pending = append(pending, key)
			d.seen[key] = true
		}
	}
	d.pending = pending
	d.scan = nil
	d.seen = nil
	d.direct = true
	d.membersReady = true
}

func (d *flexUnmanagedScan) checkIndex(ctx context.Context) error {
	if d.partition == nil {
		return d.store.checkUnmanagedIndex(ctx, d.meta)
	}
	info, err := d.store.unmanagedIndexInfo(ctx, d.meta)
	if err != nil {
		return err
	}
	if retainedSourceIdentity(d.meta, info) != d.partition.target {
		return errorf(adbc.StatusInvalidState, "unmanaged partition source definition changed; regenerate partitions")
	}
	return nil
}

func flexUnmanagedBatchLen(index string, keys []string) (int, error) {
	end, bytes := 0, 0
	for end < len(keys) && end < flexUnmanagedBatchRows {
		size := len(keys[end]) + len(index) + 128
		if size > 64<<20 {
			return 0, errorf(adbc.StatusInvalidData, "unmanaged source key exceeds 64 MiB request limit")
		}
		if end > 0 && bytes+size > flexUnmanagedBatchBytes {
			break
		}
		bytes += size
		end++
	}
	return end, nil
}

func (s *store) flexUnmanagedMembers(ctx context.Context, meta *tableMeta, keys []string, explicitKeys bool) ([]string, error) {
	return s.flexUnmanagedMembersWithInventory(ctx, meta, keys, explicitKeys, nil)
}

func (s *store) flexUnmanagedMembersWithInventory(ctx context.Context, meta *tableMeta, keys []string, explicitKeys bool, inventory *[]string) ([]string, error) {
	if len(keys) == 0 {
		return nil, nil
	}
	node, err := s.search(ctx, meta.index())
	if err != nil {
		return nil, err
	}
	var members, misses []string
	for len(keys) > 0 {
		end, err := flexUnmanagedBatchLen(meta.index(), keys)
		if err != nil {
			return nil, err
		}
		matched, unmatched, err := flexUnmanagedInkeys(ctx, node, meta.index(), keys[:end])
		if err != nil {
			return nil, err
		}
		members = append(members, matched...)
		misses = append(misses, unmatched...)
		keys = keys[end:]
	}
	// Unmanaged partitions also use this check in RAM mode, where a zero
	// INKEYS count is sufficient.
	if !s.flexEnabled() || len(misses) == 0 {
		return members, nil
	}
	return s.resolveFlexInkeysMisses(ctx, node, meta.index(), members, misses, explicitKeys, inventory)
}

func flexUnmanagedInkeys(ctx context.Context, node searchConn, index string, keys []string) (members, misses []string, err error) {
	client, ok := node.c.(interface{ Pipeline() goredis.Pipeliner })
	if !ok {
		return nil, nil, errorf(adbc.StatusIO, "unmanaged membership requires a pipeline-capable Search client")
	}
	pipe := client.Pipeline()
	commands := make([]*goredis.Cmd, len(keys))
	for i, key := range keys {
		if !unmanagedSourceKey(key) {
			return nil, nil, errorf(adbc.StatusInvalidArgument, "unmanaged row overlaps driver storage")
		}
		commands[i] = goredis.NewCmd(ctx, "FT.SEARCH", index, "*", "INKEYS", 1, key, "LIMIT", 0, 0, "TIMEOUT", 0, "DIALECT", 2)
		_ = pipe.Process(ctx, onceCmd{commands[i]})
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, nil, wrapRedis(err, "Flex unmanaged membership check failed")
	}
	for i, command := range commands {
		reply, err := command.Result()
		if err != nil {
			return nil, nil, wrapRedis(err, "Flex unmanaged membership check failed")
		}
		if snapshotReplyWarning(reply) {
			return nil, nil, errorf(adbc.StatusIO, "Flex unmanaged membership returned a partial-result warning")
		}
		n, err := parseSearchCount(reply)
		if err != nil {
			return nil, nil, err
		}
		switch n {
		case 0:
			misses = append(misses, keys[i])
		case 1:
			members = append(members, keys[i])
		default:
			return nil, nil, errorf(adbc.StatusIO, "invalid Flex unmanaged singleton membership count")
		}
	}
	return members, misses, nil
}
