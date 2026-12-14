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

import (
	"context"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"strings"
	"unicode/utf8"

	"github.com/apache/arrow-adbc/go/adbc"
)

// evalEnv supplies column values (keyed by canonical column name) and bound
// parameters to expression evaluation.
type evalEnv struct {
	ctx       context.Context
	exec      *executor
	setValues map[*Func]Value
	outer     *evalEnv // enclosing query's row, for correlated references

	row    map[string]Value
	types  map[string]ColType
	params []Value
	// aggs holds the reduced value of each aggregate call when evaluating
	// over a group (SELECT items, HAVING and ORDER BY of grouped queries).
	aggs map[*Func]Value
	// win holds the value of each window function call for every row of
	// the window input; winRow is the current row's position in it.
	win    map[*WindowFunc][]Value
	winRow int
	// action is merge_action() while MERGE … RETURNING evaluates a row.
	action string
	// joinedScalarMemo is private to the owner of this residual evaluator.
	joinedScalarMemo *joinedScalarAverageMemo
}

func isAggregate(e Expr) bool {
	return exprContains(e, func(x Expr) bool {
		f, ok := x.(*Func)
		return ok && aggregateFuncs[f.Name]
	})
}

// exprContains reports whether pred holds for e or any expression walkExpr
// visits under it. It stops walking at the first match; pred must not have
// side effects.
func exprContains(e Expr, pred func(Expr) bool) bool {
	found := false
	walkExprPruned(e, func(x Expr) bool {
		if !found && pred(x) {
			found = true
		}
		return !found
	})
	return found
}

func walkExpr(e Expr, fn func(Expr)) {
	walkExprPruned(e, func(x Expr) bool {
		fn(x)
		return true
	})
}

// walkExprPruned is walkExpr, where fn returns whether to visit the
// children of a node.
func walkExprPruned(e Expr, fn func(Expr) bool) {
	walkExprResolved(e, fn, true)
}

// Binding visits the written reference again; other visitors see its row
// expansion so projection, grouping and correlation fetch the actual fields.
func walkExprResolved(e Expr, fn func(Expr) bool, expand bool) {
	if c, ok := e.(*ColumnRef); ok && expand && c.whole != nil {
		e = c.whole
	}
	if e == nil || !fn(e) {
		return
	}
	switch x := e.(type) {
	case *Unary:
		walkExprResolved(x.X, fn, expand)
	case *Binary:
		walkExprResolved(x.L, fn, expand)
		walkExprResolved(x.R, fn, expand)
	case *IsNull:
		walkExprResolved(x.X, fn, expand)
	case *Cast:
		walkExprResolved(x.X, fn, expand)
		walkExprResolved(x.OnError, fn, expand)
	case *Func:
		for _, a := range x.Args {
			walkExprResolved(a, fn, expand)
		}
		for _, o := range x.OrderBy {
			walkExprResolved(o.Expr, fn, expand)
		}
		walkExprResolved(x.Filter, fn, expand)
	case *Case:
		walkExprResolved(x.Operand, fn, expand)
		for _, w := range x.Whens {
			walkExprResolved(w.When, fn, expand)
			walkExprResolved(w.Then, fn, expand)
		}
		walkExprResolved(x.Else, fn, expand)
	case *Subquery:
		// The body is a separate scope; only the IN operand belongs here. A
		// row operand's items are visited, not the row: a *RowExpr is
		// visited only where it is an error.
		for _, it := range subqueryOperands(x) {
			walkExprResolved(it, fn, expand)
		}
	case *RowColumn:
		walkExprResolved(x.Sub, fn, expand)
	case *RowExpr:
		for _, it := range x.Items {
			walkExprResolved(it, fn, expand)
		}
	case *FieldSelect:
		walkExprResolved(x.X, fn, expand)
	case *WindowFunc:
		// The call itself is not visited as a *Func: SUM(x) OVER (…) is not
		// an aggregate, but aggregates in its arguments (SUM(COUNT(*))) are.
		for _, c := range x.children() {
			walkExprResolved(c, fn, expand)
		}
	}
}

// walkOutsideAggregates uses the same child and query/window scope boundaries
// as walkExpr. Aggregate calls themselves and their children are excluded.
func walkOutsideAggregates(e Expr, fn func(Expr)) {
	walkExprPruned(e, func(x Expr) bool {
		if f, ok := x.(*Func); ok && aggregateFuncs[f.Name] {
			return false
		}
		fn(x)
		return true
	})
}

// columnRefs returns the distinct column names referenced by an expression.
func columnRefs(e Expr, out map[string]bool) {
	walkExpr(e, func(x Expr) {
		if r, ok := x.(*RowExpr); ok && r.up == 0 && r.presence != "" {
			out[r.presence] = true
		}
		if c, ok := x.(*ColumnRef); ok && c.Outer == 0 {
			out[c.Name] = true
		}
	})
}

func truthy(v Value) (bool, bool) {
	if v.Null {
		return false, false
	}
	switch v.T.Kind {
	case KindBool, KindInt16, KindInt32, KindInt64:
		return v.I != 0, true
	}
	return false, false
}

func (env *evalEnv) eval(e Expr) (Value, error) {
	if env.exec == nil || env.exec.retained == nil {
		return env.evalUnbudgeted(e)
	}
	if err := cancelled(env.ctx); err != nil {
		return Value{}, err
	}
	if err := env.exec.retained.working.reserve(512); err != nil {
		return Value{}, err
	}
	value, err := env.evalUnbudgeted(e)
	if err == nil {
		err = env.exec.retained.value(value)
	}
	return value, err
}

func (env *evalEnv) evalUnbudgeted(e Expr) (Value, error) {
	switch x := e.(type) {
	case *Literal:
		return x.V, nil
	case *Param:
		if x.Index >= len(env.params) {
			return Value{}, fmt.Errorf("parameter %d is not bound", x.Index+1)
		}
		return env.params[x.Index], nil
	case *ColumnRef:
		if x.whole != nil {
			return env.eval(x.whole)
		}
		if x.Outer > 0 {
			return env.lookupUp(x.Name, x.Outer)
		}
		if v, ok := env.row[x.Name]; ok {
			return v, nil
		}
		if t, ok := env.types[x.Name]; ok {
			return nullValue(t), nil
		}
		return Value{}, fmt.Errorf("unknown column %q", x.Name)
	case *Cast:
		v, err := env.eval(x.X)
		if err != nil {
			return Value{}, err
		}
		if x.T.Alias != "" && x.T.Alias != "uuid" {
			return env.castOID(v, x.T)
		}
		if v.T.Alias != "" && v.T.Alias != "uuid" && x.T.Kind.isInteger() {
			return intValue(x.T, v.I), nil
		}

		if !v.Null && v.T.Kind == KindString && (x.T.Kind == KindDate || x.T.Kind == KindTimestamp) {
			word := strings.ToLower(strings.TrimSpace(v.S))
			if word == "today" || word == "tomorrow" || word == "yesterday" {
				d, err := currentTime(env.zone().localTime(env.now()), typeDate)
				if err != nil {
					return Value{}, err
				}
				if word == "tomorrow" {
					d.I++
				} else if word == "yesterday" {
					d.I--
				}
				v = d
			} else if word == "now" {
				t := typeTimestamp
				if x.T.TZ != "" {
					t = typeTimestampTZ
				}
				tm := env.now()
				if t.TZ == "" {
					tm = env.zone().localTime(tm)
				}
				v, err = currentTime(tm, t)
				if err != nil {
					return Value{}, err
				}
			}
		}
		c, err := castValue(v, x.T, env.zone())
		if err != nil && x.OnError != nil && castable(v.T, x.T) {
			// TRY_CAST and DEFAULT … ON CONVERSION ERROR: a value that
			// cannot be converted gives the fallback, but types that never
			// convert (DATE to BOOLEAN) are still an error.
			d, err := env.eval(x.OnError)
			if err != nil {
				return Value{}, err
			}
			return castValue(d, x.T, env.zone())
		}
		return c, err
	case *IsNull:
		v, err := env.eval(x.X)
		if err != nil {
			return Value{}, err
		}
		if v.T.Kind == KindRecord && !x.field {
			return boolValue(recordIsNull(v, x.Not)), nil
		}
		return boolValue(v.Null != x.Not), nil
	case *Unary:
		v, err := env.eval(x.X)
		if err != nil {
			return Value{}, err
		}
		if strings.HasPrefix(x.Op, "IS ") {
			if !v.Null && v.T.Kind == KindString {
				v, err = Coerce(v, typeBool)
				if err != nil {
					return Value{}, err
				}
			}
			if v.T.Kind != KindBool && v.T.Kind != KindNull {
				return Value{}, stateErr(stateDatatypeMismatch, "argument of %s must be type boolean, not type %s", x.Op, sigTypeName(v.T))
			}
			switch x.Op {
			case "IS TRUE":
				return boolValue(!v.Null && v.I != 0), nil
			case "IS FALSE":
				return boolValue(!v.Null && v.I == 0), nil
			default:
				return boolValue(v.Null), nil
			}
		}
		if x.Op == "NOT" {
			b, ok := truthy(v)
			if !ok {
				return nullValue(typeBool), nil
			}
			return boolValue(!b), nil
		}
		if o, ok := operatorLiteral(x); ok {
			_, _, err := o.typeNext(typeNull) // - unknown
			return Value{}, err
		}
		return negate(v)
	case *Binary:
		switch x.Op {
		case "AND", "OR":
			if x.Op == "OR" {
				if v, ok, err := env.evalInList(x); ok {
					return v, err
				}
			}
			l, err := env.eval(x.L)
			if err != nil {
				return Value{}, err
			}
			lb, lok := truthy(l)
			if x.Op == "AND" && lok && !lb {
				return boolValue(false), nil
			}
			if x.Op == "OR" && lok && lb {
				return boolValue(true), nil
			}
			r, err := env.eval(x.R)
			if err != nil {
				return Value{}, err
			}
			rb, rok := truthy(r)
			if x.Op == "AND" {
				if rok && !rb {
					return boolValue(false), nil
				}
				if lok && rok {
					return boolValue(true), nil
				}
				return nullValue(typeBool), nil
			}
			if rok && rb {
				return boolValue(true), nil
			}
			if lok && rok {
				return boolValue(false), nil
			}
			return nullValue(typeBool), nil
		}
		l, err := env.eval(x.L)
		if err != nil {
			return Value{}, err
		}
		r, err := env.eval(x.R)
		if err != nil {
			return Value{}, err
		}
		if lr, lok := x.L.(*RowExpr); lok && !x.nested && isRowComparison(x.Op) {
			if rr, rok := x.R.(*RowExpr); rok && (rowHasStar(lr) || rowHasStar(rr)) {
				if isDistinctOp(x.Op) {
					distinct := false
					for i := range l.fields() {
						v, err := binaryOp("IS DISTINCT FROM", l.fields()[i], r.fields()[i], env.zone())
						if err != nil {
							return Value{}, err
						}
						if v.I != 0 {
							distinct = true
							break
						}
					}
					return boolValue(distinct == (x.Op == "IS DISTINCT FROM")), nil
				}
				op := x.Op
				if op == "!=" {
					op = "<>"
				}
				return rowCompareValues(op, l.fields(), r.fields(), env.zone())
			}
		}
		if o, ok := operatorLiteral(x); ok {
			if l, r, err = env.literalOperands(x, o, l, r); err != nil {
				return Value{}, err
			}
		}
		if x.Op == "||" && (isJSONExpr(x.L) || isJSONExpr(x.R)) {
			return jsonConcat(l, r)
		}
		if x.Op == "-" && l.T.Kind == KindJSONB {
			return jsonbDelete(env.ctx, l, r)
		}
		if x.Op == "||" && (l.T.Kind == KindJSONB || r.T.Kind == KindJSONB) {
			return jsonConcat(l, r)
		}
		return binaryOp(x.Op, l, r, env.zone())
	case *RowExpr:
		if x.presence != "" {
			cur := env
			for i := 0; i < x.up; i++ {
				if cur.outer == nil {
					return Value{}, fmt.Errorf("whole-row reference has no enclosing row")
				}
				cur = cur.outer
			}
			if v, ok := cur.row[x.presence]; !ok || v.Null {
				return nullValue(x.typ), nil
			}
		}
		items, err := env.evalItems(x.Items)
		if err != nil {
			return Value{}, err
		}
		v := recordValue(items)
		if x.typ.Kind == KindRecord {
			v.T = x.typ
		}
		return v, nil
	case *FieldSelect:
		return env.evalFieldSelect(x)
	case *Func:
		return env.evalFunc(x)
	case *Case:
		return env.evalCase(x)
	case *Subquery:
		return env.evalSubquery(x)
	case *RowColumn:
		return env.evalRowColumn(x)
	case *WindowFunc:
		vals, ok := env.win[x]
		if !ok {
			return Value{}, fmt.Errorf("window function %s is not allowed here", x.Func.Name)
		}
		return vals[env.winRow], nil
	}
	return Value{}, fmt.Errorf("unsupported expression %T", e)
}

func (env *evalEnv) evalCase(c *Case) (Value, error) {
	var operand Value
	if c.Operand != nil {
		v, err := env.eval(c.Operand)
		if err != nil {
			return Value{}, err
		}
		operand = v
	}
	for _, w := range c.Whens {
		v, err := env.eval(w.When)
		if err != nil {
			return Value{}, err
		}
		if c.Operand != nil {
			if v, err = binaryOp("=", operand, v, env.zone()); err != nil {
				return Value{}, err
			}
		}
		if b, ok := truthy(v); ok && b {
			return env.branchValue(c, w.Then)
		}
	}
	if c.Else != nil {
		return env.branchValue(c, c.Else)
	}
	return nullValue(typeNull), nil
}

// branchValue evaluates the chosen branch of a CASE or IIF (e). A quoted
// string literal is a value of the result's type (literalAs): '1' is the
// integer 1 in CASE WHEN … THEN '1' ELSE 2 END. A date, time or timestamp
// is converted to the result's type when that is another date or time
// type: a TIMESTAMP or DATE branch of a TIMESTAMP WITH TIME ZONE result is
// read as a local time in the session time zone, and a TIME branch of a
// TIME WITH TIME ZONE result takes the session time zone's offset, as
// Postgres converts a CASE's branches, so that sorting, grouping and text
// see the result's values. (Other types keep their branch's value, which
// the result's type holds.)
func (env *evalEnv) branchValue(e, branch Expr) (Value, error) {
	v, err := env.eval(branch)
	if err == nil && unknownLiteral(branch) {
		return env.literalAs(v, e)
	}
	k := v.T.Kind
	if err != nil || v.Null || (k != KindTimestamp && k != KindDate && k != KindTime) || env.exec == nil {
		return v, err
	}
	t, _ := env.resultType(e)
	if k == KindTime {
		if t.Kind != KindTimeTZ {
			return v, nil
		}
		return coerceIn(v, t.withFracDigits(max(t.fracDigits(), v.T.fracDigits())), env.zone())
	}
	if t.Kind != KindTimestamp || (v.T.Kind == KindTimestamp && v.T.TZ == t.TZ) {
		return v, nil
	}
	if v.T.Kind == KindTimestamp {
		t = finerTime(t, v.T) // nothing is rounded
	}
	return coerceIn(v, t, env.zone())
}

// resultType returns the type of e, a CASE, IIF or call whose value is one
// of its parts, as inferType gives it (cached for the statement); ok is
// false if it isn't known.
func (env *evalEnv) resultType(e Expr) (ColType, bool) {
	ex := env.exec
	if ex == nil {
		t, err := inferType(e, env.types, nil)
		return t, err == nil && t.Kind != KindNull
	}
	ex.ensureCache()
	t, ok := ex.cache.branchTypes[e]
	if !ok {
		t, _ = inferType(e, env.types, ex.paramTypes) // the zero type on error
		ex.cache.branchTypes[e] = t
	}
	return t, t.Kind != KindNull
}

// literalAs returns v, the text of a quoted string literal that is a value
// of e (see commonExprType), as a value of e's type, in the session time
// zone: a timestamp with time zone without an offset is a local time.
// Without a known type it stays text.
func (env *evalEnv) literalAs(v Value, e Expr) (Value, error) {
	t, ok := env.resultType(e)
	if v.Null || !ok || v.T == t {
		return v, nil
	}
	return coerceIn(v, t, env.zone())
}

// literalOperands returns l and r, the values of the operands of x, an
// arithmetic operator with the quoted string literal o (operatorLiteral),
// with the literal read as the type it takes there (literalOperandType), in
// the session time zone: in id + '1', '1' is an integer. Next to an operand
// whose type isn't known (a parameter without a value), it takes the type
// of the other value, and the result is NULL if that is NULL.
func (env *evalEnv) literalOperands(x Expr, o opLiteral, l, r Value) (Value, Value, error) {
	v, ov := &r, l
	if o.left {
		v, ov = &l, r
	}
	t, ok, err := env.literalOperandType(x, o)
	if err != nil {
		return Value{}, Value{}, err
	}
	if !ok {
		if ov.Null {
			*v = nullValue(typeNull)
			return l, r, nil
		}
		if t, _, err = o.typeNext(ov.T); err != nil {
			return Value{}, Value{}, err
		}
	}
	if *v, err = coerceIn(*v, t, env.zone()); err != nil {
		return Value{}, Value{}, err
	}
	return l, r, nil
}

// literalOperandType returns the type of o, the quoted string literal of
// x, an arithmetic operator, as inferType gives it (typeNext, cached for
// the statement); ok is false if it isn't known.
func (env *evalEnv) literalOperandType(x Expr, o opLiteral) (ColType, bool, error) {
	typed := func() (ColType, bool, error) {
		var params []ColType
		if env.exec != nil {
			params = env.exec.paramTypes
		}
		t, err := inferType(o.other, env.types, params)
		if err != nil {
			return ColType{}, false, nil // taken from the value
		}
		return o.typeNext(t)
	}
	ex := env.exec
	if ex == nil {
		return typed()
	}
	ex.ensureCache()
	if t, ok := ex.cache.literalTypes[x]; ok {
		return t, t.Kind != KindNull, nil
	}
	t, ok, err := typed()
	if err != nil {
		return ColType{}, false, err
	}
	if !ok {
		t = typeNull
	}
	ex.cache.literalTypes[x] = t
	return t, ok, nil
}

// concatValues joins the text of the non-NULL values with sep, in the
// session time zone z.
func concatValues(sep string, args []Value, z tzZone) Value {
	var b strings.Builder
	first := true
	for _, a := range args {
		if a.Null {
			continue
		}
		if !first {
			b.WriteString(sep)
		}
		b.WriteString(a.textIn(z))
		first = false
	}
	return stringValue(b.String())
}

// evalFunc evaluates a call. The registry (funcs.go) says which code
// evaluates it; binding has checked its name and arguments.
func (env *evalEnv) evalFunc(f *Func) (Value, error) {
	if sequenceFunction(f.Name) {
		if err := checkArity(f); err != nil {
			return Value{}, err
		}
		v, _, err := env.evalSequence(f)
		return v, err
	}
	if v, ok := env.setValues[f]; ok {
		return v, nil
	}

	if v, ok, err := env.evalCatalogFunc(f); ok {
		return v, err
	}
	if v, ok, err := env.evalArrayFunc(f); ok {
		return v, err
	}
	d, ok := callee(f)
	if !ok {
		return Value{}, fmt.Errorf("unsupported function %s", f.Name)
	}
	switch d.kind {
	case aggregateKind:
		if v, ok := env.aggs[f]; ok {
			return v, nil
		}
		return Value{}, fmt.Errorf("aggregate %s is not allowed here", f.Name)
	case windowKind:
		return Value{}, fmt.Errorf("window function %s requires an OVER clause", f.Name)
	case tableKind:
		return Value{}, fmt.Errorf("%s is only supported in FROM", strings.ToLower(f.Name))
	}
	if err := checkArity(f); err != nil {
		return Value{}, err
	}
	switch d.impl {
	case implCoalesce:
		t, ok := env.resultType(f)
		if !ok {
			params := make([]ColType, len(env.params))
			for i, v := range env.params {
				params[i] = v.T
			}
			var err error
			t, err = inferType(f, env.types, params)
			if err != nil {
				return Value{}, err
			}
		}
		for _, expr := range f.Args {
			v, err := env.eval(expr)
			if err != nil {
				return Value{}, err
			}
			if !v.Null {
				return coerceIn(v, t, env.zone())
			}
		}
		return nullValue(t), nil
	case implMergeAction:
		return env.mergeAction()
	case implIIF:
		return env.evalIIF(f)
	case implJSON:
		return env.evalJSONFunc(f)
	case implGrouping:
		return Value{}, fmt.Errorf("GROUPING is only allowed with GROUP BY")
	}
	args := make([]Value, len(f.Args))
	for i, a := range f.Args {
		v, err := env.eval(a)
		if err != nil {
			return Value{}, err
		}
		args[i] = v
	}
	if randomFunction(f.Name) {
		return env.evalRandom(f, args)
	}
	if d.impl == implPostgres {
		return pg18Scalar(f, args, env.zone())
	}
	if o, ok := operatorLiteral(f); ok {
		// MOD (%) reads a quoted literal as an operator does.
		var err error
		if args[0], args[1], err = env.literalOperands(f, o, args[0], args[1]); err != nil {
			return Value{}, err
		}
	}
	if d.impl != implConditional && !seesPadding[f.Name] {
		// Functions take CHAR values as text, without their padding.
		for i, a := range args {
			if a.T.isChar() {
				args[i] = Value{T: typeString, Null: a.Null, S: a.Text()}
			}
		}
	}
	switch d.impl {
	case implConditional:
		t, ok := env.resultType(f)
		if !ok {
			t, _ = scalarFuncType(f, argTypes(args))
		}
		return evalConditional(f, args, t, env.zone())
	case implConcat:
		// NULL arguments are skipped, as in Postgres (|| propagates NULL).
		if f.Name == "CONCAT" {
			return concatValues("", args, env.zone()), nil
		}
		if args[0].Null {
			return nullValue(typeString), nil
		}
		return concatValues(args[0].textIn(env.zone()), args[1:], env.zone()), nil
	}
	if f.Name == "PG_TYPEOF" && (unknownLiteral(f.Args[0]) || args[0].T.Kind == KindNull) {
		return stringValue("unknown"), nil
	}
	if f.Name == "PG_TYPEOF" {
		name, _ := postgresTypeNames(args[0].T)
		return str(name), nil
	}
	for _, a := range args {
		if a.Null {
			return nullValue(inferFuncType(f, argTypes(args))), nil
		}
	}
	switch d.impl {
	case implDateTime:
		if v, ok, err := env.evalDateTimeFunc(f, args); ok {
			return v, err
		}
		return Value{}, fmt.Errorf("unsupported function %s", f.Name)
	case implScalar:
		return scalarFunc(f, args, env.zone())
	}
	switch f.Name {
	case "VERSION":
		return stringValue("PostgreSQL " + postgresCompatibilityVersion + " (Redis ADBC driver)"), nil
	case "CURRENT_DATABASE":
		return stringValue(env.exec.currentCatalog()), nil
	case "CURRENT_SCHEMA":
		if env.exec == nil || env.exec.sess == nil {
			return stringValue(defaultSchema), nil
		}
		return stringValue(env.exec.sess.currentSchema()), nil
	case "CURRENT_USER", "SESSION_USER", "CURRENT_ROLE", "USER":
		if env.exec == nil || env.exec.sess == nil || env.exec.sess.user == "" {
			return stringValue("default"), nil
		}
		return stringValue(env.exec.sess.user), nil
	case "PG_TYPEOF":
		if args[0].T.Alias != "" {
			return stringValue(args[0].T.Alias), nil
		}
		name, _ := postgresTypeNames(args[0].T)
		return stringValue(name), nil
	case "CURRENT_SETTING":
		name := strings.ToLower(args[0].Text())
		def, ok := settings[name]
		if !ok {
			if len(args) == 2 && args[1].T.Kind == KindBool && args[1].I != 0 {
				return nullValue(typeString), nil
			}
			return Value{}, unrecognizedParam(name)
		}
		if env.exec == nil || env.exec.sess == nil {
			return stringValue(def.initial(newSession(defaultSchema)).text), nil
		}
		return stringValue(env.exec.sess.value(name).text), nil
	case "SET_CONFIG":
		name := strings.ToLower(args[0].Text())
		def, ok := settings[name]
		if !ok {
			return Value{}, unrecognizedParam(name)
		}
		if def.parse == nil {
			return Value{}, errorf(adbc.StatusInvalidArgument, "parameter %q cannot be changed", name)
		}
		if args[2].T.Kind != KindBool {
			return Value{}, fmt.Errorf("SET_CONFIG's third argument must be boolean")
		}
		if env.exec == nil {
			return Value{}, fmt.Errorf("SET_CONFIG requires a connection")
		}
		if env.exec.sess == nil {
			env.exec.sess = newSession(defaultSchema)
		}
		v, err := def.parse([]SetValue{{Text: args[1].Text(), Kind: SetString}}, env.exec.sess.value(name))
		if err != nil {
			return Value{}, err
		}
		if args[2].I != 0 {
			if env.exec.sess.local == nil {
				env.exec.sess.local = map[string]paramValue{}
			}
			env.exec.sess.local[name] = v
		} else {
			env.exec.sess.vals[name] = v
			delete(env.exec.sess.local, name)
		}
		return stringValue(v.text), nil
	case "FROM_HEX", "UNHEX", "DECODE_HEX":
		b, err := hex.DecodeString(args[0].S)
		if err != nil {
			return Value{}, stateErr(stateInvalidParameter, "invalid hex string %q", args[0].S)
		}
		return binaryValue(string(b)), nil
	case "TO_HEX", "HEX":
		return stringValue(hex.EncodeToString([]byte(args[0].S))), nil
	case "LOWER", "LCASE":
		return stringValue(strings.ToLower(args[0].textIn(env.zone()))), nil
	case "UPPER", "UCASE":
		return stringValue(strings.ToUpper(args[0].textIn(env.zone()))), nil
	case "OCTET_LENGTH", "BIT_LENGTH":
		if !argBytes.accepts(args[0].T) {
			return Value{}, noSuchFunction(f.Name, false, argTypes(args))
		}
		n := int64(len(args[0].S))
		if f.Name == "BIT_LENGTH" {
			n *= 8
		}
		return intValue(typeInt64, n), nil
	case "LENGTH", "CHAR_LENGTH", "CHARACTER_LENGTH", "LEN":
		if args[0].T.Kind == KindBinary {
			return intValue(typeInt64, int64(len(args[0].S))), nil
		}
		return intValue(typeInt64, int64(utf8.RuneCountInString(args[0].textIn(env.zone())))), nil
	case "LIKE", "ILIKE":
		esc := ""
		if len(args) == 3 {
			esc = args[2].Text()
			if utf8.RuneCountInString(esc) > 1 {
				return Value{}, stateErr(stateEscape, "ESCAPE must be a single character")
			}
		}
		s, pat := args[0].paddedIn(env.zone()), args[1].textIn(env.zone())
		if f.Name == "ILIKE" {
			s, pat, esc = strings.ToLower(s), strings.ToLower(pat), strings.ToLower(esc)
		}
		return boolValue(likeMatch(s, pat, esc)), nil
	case "ABS":
		v := args[0]
		switch {
		case v.T.Kind.isInteger():
			if v.I < 0 {
				return negate(v)
			}
			return v, nil
		case v.T.Kind.isFloat():
			return floatValue(v.T, math.Abs(v.F)), nil
		case v.T.Kind == KindDecimal:
			return decimalValue(new(big.Int).Abs(v.D), v.T.Precision, v.T.Scale), nil
		}
		return Value{}, fmt.Errorf("ABS of %s", v.T.Kind)
	}
	return Value{}, fmt.Errorf("unsupported function %s", f.Name)
}

// seesPadding are the functions (operators) that take a CHAR value with its
// padding, as Postgres's pattern matching does.
var seesPadding = map[string]bool{"LIKE": true, "ILIKE": true, "~": true, "~*": true, "SIMILAR TO": true}

// keepsTypmod are the functions whose result keeps the type modifier of
// their arguments, as in Postgres: the length of a string type they share,
// or the fractional digits of their times or timestamps (commonType).
var keepsTypmod = map[string]bool{"COALESCE": true, "IFNULL": true, "NVL": true, "NULLIF": true,
	"GREATEST": true, "LEAST": true, "IIF": true}

// padded is the text of a value, with a CHAR value's padding.
func (v Value) padded() string { return v.paddedIn(utcZone) }

// paddedIn is padded in the session time zone z.
func (v Value) paddedIn(z tzZone) string {
	if v.T.Kind == KindString {
		return v.S
	}
	return v.textIn(z)
}

func argTypes(args []Value) []ColType {
	out := make([]ColType, len(args))
	for i, a := range args {
		out[i] = a.T
	}
	return out
}

func negate(v Value) (Value, error) {
	if v.Null {
		return v, nil
	}
	switch {
	case v.T.Kind.isInteger():
		lo, _ := intRange(v.T.Kind)
		if v.I == lo {
			return Value{}, stateErr(stateNumericRange, "%s out of range", sigTypeName(v.T))
		}
		return intValue(v.T, -v.I), nil
	case v.T.Kind.isFloat():
		return floatValue(v.T, -v.F), nil
	case v.T.Kind == KindDecimal:
		return decimalValue(new(big.Int).Neg(v.D), v.T.Precision, v.T.Scale), nil
	case v.T.Kind == KindInterval:
		return negateInterval(v)
	}
	return Value{}, fmt.Errorf("cannot negate %s", v.T.Kind)
}

func isComparison(op string) bool {
	switch op {
	case "=", "<>", "<", "<=", ">", ">=":
		return true
	}
	return false
}

// binaryOp evaluates an operator in the session time zone z.
func binaryOp(op string, l, r Value, z tzZone) (Value, error) {
	if isDistinctOp(op) {
		return distinctFrom(op, l, r, z)
	}
	if isComparison(op) {
		if l.Null || r.Null {
			return nullValue(typeBool), nil
		}
		c, ok := compareIn(l, r, z)
		if !ok {
			if err := recordCompareError(l, r); err != nil {
				return Value{}, err
			}
			if err := textOperandError(l, r, z); err != nil {
				return Value{}, err
			}
			return Value{}, fmt.Errorf("cannot compare %s with %s", l.T.Kind, r.T.Kind)
		}
		switch op {
		case "=":
			return boolValue(c == 0), nil
		case "<>":
			return boolValue(c != 0), nil
		case "<":
			return boolValue(c < 0), nil
		case "<=":
			return boolValue(c <= 0), nil
		case ">":
			return boolValue(c > 0), nil
		default:
			return boolValue(c >= 0), nil
		}
	}
	if op == "||" && (l.T.Kind == KindArray || r.T.Kind == KindArray) {
		return concatArrays(l, r, z)
	}
	if op == "||" {
		if l.Null || r.Null {
			return nullValue(typeString), nil
		}
		return stringValue(l.textIn(z) + r.textIn(z)), nil
	}
	if rt, ok, err := temporalType(op, l.T, r.T); ok {
		if err != nil {
			return Value{}, err
		}
		if l.Null || r.Null {
			return nullValue(rt), nil
		}
		return temporalOp(op, l, r, rt, z)
	}
	rt, err := arithmeticType(op, l.T, r.T)
	if err != nil {
		return Value{}, err
	}
	if l.Null || r.Null {
		return nullValue(rt), nil
	}
	switch rt.Kind {
	case KindInt16, KindInt32, KindInt64:
		switch op {
		case "+", "-", "*", "/":
			v, err := integerArithmetic(op[0], l.I, r.I)
			if err != nil {
				return Value{}, err
			}
			lo, hi := intRange(rt.Kind)
			if v < lo || v > hi {
				return Value{}, stateErr(stateNumericRange, "%s out of range", sigTypeName(rt))
			}
			return intValue(rt, v), nil
		}
	case KindFloat64:
		a, _ := l.asFloat()
		b, _ := r.asFloat()
		switch op {
		case "+":
			return floatValue(rt, a+b), nil
		case "-":
			return floatValue(rt, a-b), nil
		case "*":
			return floatValue(rt, a*b), nil
		case "/":
			if math.IsNaN(a) || math.IsNaN(b) {
				return floatValue(rt, math.NaN()), nil
			}
			if b == 0 {
				return Value{}, stateErr(stateDivisionByZero, "division by zero")
			}
			return floatValue(rt, a/b), nil
		}
	case KindDecimal:
		ad, as, _ := asDecimal(l)
		bd, bs, _ := asDecimal(r)
		switch op {
		case "+", "-":
			// Operands at the result scale are only read, so they need no
			// copy; the sum goes to a fresh value (#652).
			s := max(as, bs)
			x, y := ad, bd
			if as != s {
				x = rescaleDecimal(ad, as, s)
			}
			if bs != s {
				y = rescaleDecimal(bd, bs, s)
			}
			z := new(big.Int)
			if op == "+" {
				return decimalValue(z.Add(x, y), rt.Precision, s), nil
			}
			return decimalValue(z.Sub(x, y), rt.Precision, s), nil
		case "*":
			return decimalValue(new(big.Int).Mul(ad, bd), rt.Precision, as+bs), nil
		case "/":
			return divideDecimal(ad, as, bd, bs)
		}
	}
	return Value{}, fmt.Errorf("unsupported operator %s for %s and %s", op, l.T.Kind, r.T.Kind)
}

// arithmeticType returns the result type of an arithmetic operator.
func arithmeticType(op string, a, b ColType) (ColType, error) {
	if op == "-" && a.Kind == KindJSONB {
		if b.Kind == KindNull || b.Kind == KindString || b.Kind.isInteger() {
			return typeJSONB, nil
		}
		return ColType{}, stateErr(stateUndefinedFunction, "operator does not exist: jsonb - %s", sigTypeName(b))
	}
	if rt, ok, err := temporalType(op, a, b); ok {
		return rt, err
	}
	if a.Kind == KindNull {
		a = b
	}
	if b.Kind == KindNull {
		b = a
	}
	if a.Kind == KindNull {
		return typeInt64, nil
	}
	num := func(k Kind) bool { return k.isNumeric() || k == KindBool }
	if a.Kind == KindRecord || b.Kind == KindRecord {
		return ColType{}, stateErr(stateUndefinedFunction, "operator does not exist: %s %s %s", sigTypeName(a), op, sigTypeName(b))
	}
	if !num(a.Kind) || !num(b.Kind) {
		return ColType{}, fmt.Errorf("operator %s is not supported for %s and %s", op, a.Kind, b.Kind)
	}
	switch {
	case a.Kind.isFloat() || b.Kind.isFloat():
		return typeFloat64, nil
	case a.Kind == KindDecimal || b.Kind == KindDecimal:
		if op == "/" {
			// Decimal division must not lose integer digits or significant
			// fractional digits through float64. Resolve Arrow scale from rows.
			return decimalType(0, 0), nil
		}
		if a.Kind == KindDecimal && a.Precision == 0 || b.Kind == KindDecimal && b.Precision == 0 {
			return decimalType(0, 0), nil
		}
		ap, as := numericShape(a)
		bp, bs := numericShape(b)
		precision, scale := max(ap-as, bp-bs)+max(as, bs)+1, max(as, bs)
		if op == "*" {
			precision, scale = ap+bp+1, as+bs
		}
		precision = min(int32(76), max(int32(38), precision))
		if scale > maxNumericScale || int64(precision)-int64(scale) > maxNumericIntDigits {
			return ColType{}, stateErr(stateNumericRange, "numeric result scale is outside the SQL range")
		}
		return decimalType(precision, scale), nil
	}
	if a.Kind.isInteger() && b.Kind.isInteger() {
		if a.Kind == KindInt64 || b.Kind == KindInt64 {
			return typeInt64, nil
		}
		if a.Kind == KindInt32 || b.Kind == KindInt32 {
			return typeInt32, nil
		}
		return typeInt16, nil
	}
	return typeInt64, nil
}

func numericShape(t ColType) (int32, int32) {
	if t.Kind == KindDecimal {
		return t.Precision, t.Scale
	}
	switch t.Kind {
	case KindInt16:
		return 5, 0
	case KindInt32:
		return 10, 0
	case KindInt64:
		return 19, 0
	}
	return 1, 0
}

// avgNumericType is AVG's NUMERIC type for an integer or decimal input t:
// scale at least 16, as exactSum.meanValue computes it, and the integer
// digits of t. A mean is never larger in magnitude than the largest input,
// which is representable at the result scale, so rounding to that scale
// can't pass it. An unconstrained input keeps the widest precision.
func avgNumericType(t ColType) ColType {
	scale := max(16, t.Scale)
	if t.Kind == KindDecimal && t.Precision == 0 {
		return decimalType(76, scale)
	}
	p, s := numericShape(t)
	return decimalType(min(int32(76), max(int32(1), p-s+scale)), scale)
}

// inferFuncType is the result type of a call: without a type modifier,
// except for the functions that keep their arguments' (keepsTypmod) and the
// current times, whose precision argument is one (CURRENT_TIMESTAMP(p)).
func inferFuncType(f *Func, args []ColType) ColType {
	t := funcType(f, args)
	if !keepsTypmod[f.Name] && !currentTimeFuncs[f.Name] {
		t = t.withoutTypmod()
	}
	return t
}

func funcType(f *Func, args []ColType) ColType {
	if ts, ok := jsonSRFTypes(f.Name); ok {
		if len(ts) == 1 {
			return ts[0]
		}
		return queryRecordOf([]structField{{Name: "key", Type: ts[0], Nullable: true}, {Name: "value", Type: ts[1], Nullable: true}})
	}
	if pgRegrName(f.Name) {
		if f.Name == "REGR_COUNT" {
			return typeInt64
		}
		return typeFloat64
	}
	if (f.Name == "BIT_AND" || f.Name == "BIT_OR" || f.Name == "BIT_XOR") && len(args) > 0 {
		return args[0]
	}
	if t, ok := pg18ScalarType(f.Name, args); ok {
		return t
	}
	if sequenceFunction(f.Name) {
		return typeInt64
	}
	if t, ok := catalogFuncType(f.Name); ok {
		return t
	}
	if t, ok := extraArrayType(f, args); ok {
		return t
	}
	switch f.Name {
	case "__ARRAY":
		t, _ := arrayElementType(f.Args, args)
		return arrayOf(t)
	case "ARRAY_AGG":
		t := typeNull
		for _, a := range args {
			t = commonType(t, a)
		}
		return arrayOf(t)
	case "__ARRAY_COMPARE":
		return typeBool
	case "UNNEST":
		if len(args) > 0 {
			return args[0].element()
		}
		return typeNull
	case "GENERATE_SUBSCRIPTS", "ARRAY_LENGTH", "CARDINALITY":
		return typeInt32
	}
	if t, ok := dateTimeFuncType(f, args); ok {
		return t
	}
	if t, ok := scalarFuncType(f, args); ok {
		return t
	}
	if t, ok := jsonFuncType(f); ok {
		if (f.Name == "->" || f.Name == "#>") && len(args) > 0 && args[0].Kind == KindJSONB {
			return typeJSONB
		}
		return t
	}
	switch f.Name {
	case "COUNT":
		return typeInt64
	case "OCTET_LENGTH", "BIT_LENGTH", "LENGTH", "CHAR_LENGTH", "CHARACTER_LENGTH", "LEN":
		return typeInt32
	case "LIKE", "ILIKE":
		return typeBool
	case "FROM_HEX", "UNHEX", "DECODE_HEX":
		return typeBinary
	case "TO_HEX", "HEX", "LOWER", "LCASE", "UPPER", "UCASE", "CONCAT", "CONCAT_WS",
		"VERSION", "CURRENT_DATABASE", "CURRENT_SCHEMA", "CURRENT_USER", "SESSION_USER", "CURRENT_ROLE", "USER",
		"PG_TYPEOF", "CURRENT_SETTING", "SET_CONFIG", "FORMAT_TYPE", "OBJ_DESCRIPTION", "TO_REGCLASS":
		return typeString
	case "MERGE_ACTION":
		return typeString
	case "AVG":
		if len(args) == 1 {
			if args[0].Kind == KindInterval {
				return typeInterval
			}
			if args[0].Kind.isInteger() || args[0].Kind == KindDecimal {
				return avgNumericType(args[0])
			}
		}
		return typeFloat64
	case "SUM":
		if len(args) == 1 {
			switch {
			case args[0].Kind == KindInt64:
				// Fewer than 2^63 values of at most 2^63 in magnitude sum to
				// less than 2^126 < 10^38: the decimal rule below for 19 digits.
				return decimalType(38, 0)
			case args[0].Kind == KindFloat32:
				return typeFloat32
			case args[0].Kind.isInteger() || args[0].Kind == KindBool:
				return typeInt64
			case args[0].Kind == KindDecimal:
				if args[0].Precision == 0 {
					return decimalType(0, 0)
				}
				// An int64 row count can add at most 19 coefficient digits.
				return decimalType(min(int32(76), max(int32(38), args[0].Precision+19)), args[0].Scale)
			case args[0].Kind == KindInterval:
				return typeInterval
			}
		}
		return typeFloat64
	case "MIN", "MAX", "ABS":
		if len(args) == 1 {
			return args[0]
		}
	case "COALESCE", "IFNULL", "NVL":
		return unifiedType(f, args)
	}
	return typeNull
}

// inferType determines the static type of an expression.
func inferType(e Expr, cols map[string]ColType, params []ColType) (ColType, error) {
	switch x := e.(type) {
	case *Literal:
		return x.V.T, nil
	case *Param:
		if x.Index < len(params) {
			return params[x.Index], nil
		}
		return typeNull, nil
	case *ColumnRef:
		if x.whole != nil {
			return inferType(x.whole, cols, params)
		}
		if x.Outer > 0 {
			return x.OuterType, nil
		}
		if t, ok := cols[x.Name]; ok {
			return t, nil
		}
		return ColType{}, fmt.Errorf("unknown column %q", x.Name)
	case *Cast:
		if from, err := inferType(x.X, cols, params); err == nil && from.Alias == "void" && (x.T.Kind != KindString || x.T.Alias != "") {
			return ColType{}, stateErr(stateCannotCoerce, "cannot cast type void to %s", x.T.SQLName())
		}
		if x.T.Kind == KindRecord {
			// CAST(r AS RECORD) keeps r's fields.
			if t, err := inferType(x.X, cols, params); err == nil && t.Kind == KindRecord {
				return t, nil
			}
		}
		return x.T, nil
	case *IsNull:
		return typeBool, nil
	case *Unary:
		if strings.HasPrefix(x.Op, "IS ") {
			t, err := inferType(x.X, cols, params)
			if err != nil {
				return ColType{}, err
			}
			if lit, ok := x.X.(*Literal); ok && lit.Unknown {
				t = typeBool
			}
			if t.Kind != KindBool && t.Kind != KindNull {
				return ColType{}, stateErr(stateDatatypeMismatch, "argument of %s must be type boolean, not type %s", x.Op, sigTypeName(t))
			}
			return typeBool, nil
		}
		if x.Op == "NOT" {
			return typeBool, nil
		}
		if o, ok := operatorLiteral(x); ok {
			_, _, err := o.typeNext(typeNull) // - unknown
			return ColType{}, err
		}
		return inferType(x.X, cols, params)
	case *Binary:
		switch {
		case x.Op == "AND" || x.Op == "OR" || isComparison(x.Op) || isDistinctOp(x.Op):
			return typeBool, nil
		case x.Op == "||":
			l, err := inferType(x.L, cols, params)
			if err != nil {
				return ColType{}, err
			}
			r, err := inferType(x.R, cols, params)
			if err != nil {
				return ColType{}, err
			}
			if l.Kind == KindArray || r.Kind == KindArray {
				if l.Kind == KindArray && r.Kind == KindArray {
					return commonType(l, r), nil
				}
				if l.Kind == KindArray {
					return arrayOf(commonType(l.element(), r)), nil
				}
				return arrayOf(commonType(r.element(), l)), nil
			}
			return typeString, nil
		}
		l, err := inferType(x.L, cols, params)
		if err != nil {
			return ColType{}, err
		}
		r, err := inferType(x.R, cols, params)
		if err != nil {
			return ColType{}, err
		}
		if o, ok := operatorLiteral(x); ok {
			// A quoted string literal takes a type from the operator and
			// the other operand.
			other := r
			if !o.left {
				other = l
			}
			t, ok, err := o.typeNext(other)
			if err != nil {
				return ColType{}, err
			}
			if !ok {
				return typeNull, nil // next to a parameter without a value
			}
			if o.left {
				l = t
			} else {
				r = t
			}
		}
		return arithmeticType(x.Op, l, r)
	case *Func:
		if _, ok := callee(x); !ok {
			return ColType{}, noSuchFunction(x.Name, x.Star, inferArgTypes(x.Args, cols, params))
		}
		if err := checkArity(x); err != nil {
			return ColType{}, err
		}
		if t, ok, err := aggregateType(x, cols, params, false); ok {
			return t, err
		}
		args := make([]ColType, len(x.Args))
		for i, a := range x.Args {
			t, err := inferType(a, cols, params)
			if err != nil {
				return ColType{}, err
			}
			args[i] = t
		}
		if gcdLCMFunction(x.Name) {
			t, _, err := gcdLCMTypes(x, args)
			return t, err
		}
		if err := voidCallError(x, args); err != nil {
			return ColType{}, err
		}
		if err := randomCallError(x, args); err != nil {
			return ColType{}, err
		}
		if err := unicodeCallError(x, args); err != nil {
			return ColType{}, err
		}
		if err := factorialCallError(x, args); err != nil {
			return ColType{}, err
		}
		if err := minScaleCallError(x, args); err != nil {
			return ColType{}, err
		}
		if err := temporalInputCallError(x, args); err != nil {
			return ColType{}, err
		}
		if err := jsonNativeCallError(x, args); err != nil {
			return ColType{}, err
		}
		if (x.Name == "OCTET_LENGTH" || x.Name == "BIT_LENGTH") && !argBytes.accepts(args[0]) {
			return ColType{}, noSuchFunction(x.Name, false, args)
		}
		if x.Name == "__ARRAY" {
			t, err := arrayElementType(x.Args, args)
			return arrayOf(t), err
		}
		if x.Name == "__PG_DATE_ADD" || x.Name == "DATE_SUBTRACT" {
			for i, t := range args {
				valid := t.Kind == KindNull || unknownLiteral(x.Args[i])
				switch i {
				case 0:
					valid = valid || t.Kind == KindDate || t.Kind == KindTimestamp
				case 1:
					valid = valid || t.Kind == KindInterval
				case 2:
					valid = valid || t.Kind == KindString
				}
				if !valid {
					name := x.Name
					if name == "__PG_DATE_ADD" {
						name = "DATE_ADD"
					}
					return ColType{}, noSuchFunction(name, false, args)
				}
			}
		}
		if parts, numLits := matchedParts(x); parts != nil {
			// Values of types that don't match are an error.
			if _, err := commonExprType(x.Name, parts, args[len(args)-len(parts):], numLits); err != nil {
				return ColType{}, err
			}
		}
		if o, ok := operatorLiteral(x); ok {
			// MOD (%) of a quoted literal: as an operator's.
			i, j := 0, 1
			if !o.left {
				i, j = 1, 0
			}
			t, ok, err := o.typeNext(args[j])
			if err != nil {
				return ColType{}, err
			}
			if !ok {
				return typeNull, nil
			}
			args[i] = t
		}
		return inferFuncType(x, args), nil
	case *Subquery:
		if x.Kind == SubqueryScalar && x.plan != nil {
			return x.plan.items[0].typ, nil
		}
		return typeBool, nil
	case *WindowFunc:
		return windowType(x, cols, params)
	case *RowExpr:
		if x.typ.Kind == KindRecord {
			return x.typ, nil
		}
		fields := make([]ColType, len(x.Items))
		for i, it := range x.Items {
			t, err := inferType(it, cols, params)
			if err != nil {
				return ColType{}, err
			}
			fields[i] = t
		}
		return recordOf(fields), nil
	case *FieldSelect:
		t, err := inferType(x.X, cols, params)
		if err != nil {
			return ColType{}, err
		}
		return fieldSelectType(x, t)
	case *Case:
		return exprsType("CASE", caseResults(x), cols, params, false)
	}
	return ColType{}, fmt.Errorf("unsupported expression %T", e)
}

// caseResults are the results of a CASE: its ELSE and its THEN values, in
// the order Postgres matches their types (for its errors).
func caseResults(c *Case) []Expr {
	results := make([]Expr, 0, len(c.Whens)+1)
	if c.Else != nil {
		results = append(results, c.Else)
	}
	for _, w := range c.Whens {
		results = append(results, w.Then)
	}
	return results
}

// commonType is the type that can hold values of both a and b, text for
// types that have none (see matchTypes).
func commonType(a, b ColType) ColType {
	if t, ok := matchTypes(a, b); ok {
		return t
	}
	return typeString
}

// matchTypes is the type that can hold values of both a and b (used for
// the results of CASE and the arguments of COALESCE, GREATEST and LEAST);
// ok is false for types that have none, such as an INTEGER and a VARCHAR,
// or a DATE and an INTERVAL, which Postgres doesn't match either.
func matchTypes(a, b ColType) (ColType, bool) {
	if a.Alias == "void" || b.Alias == "void" {
		if a.Kind == KindNull || b.Kind == KindNull || a.Alias == b.Alias {
			return typeVoid, true
		}
		return ColType{}, false
	}
	switch {
	case a.Kind == KindArray && b.Kind == KindArray:
		t, ok := matchTypes(a.element(), b.element())
		return arrayOf(t), ok
	case a.Kind == KindNull:
		return b, true
	case b.Kind == KindNull || a == b:
		return a, true
	case a.Kind == KindRecord && b.Kind == KindRecord:
		return commonRecord(a, b), true
	case (a.Kind.isNumeric() || a.Kind == KindBool) && (b.Kind.isNumeric() || b.Kind == KindBool):
		if a.Kind.isInteger() && b.Kind.isInteger() {
			if a.Kind > b.Kind {
				return a, true
			}
			return b, true
		}
		t, err := arithmeticType("+", a, b)
		if err != nil {
			return ColType{}, false
		}
		if t.Kind == KindDecimal {
			// Keep enough scale for both sides.
			t.Scale = max(a.Scale, b.Scale)
			if t.Precision != 0 {
				ap, as := numericShape(a)
				bp, bs := numericShape(b)
				t.Precision = min(int32(76), max(int32(38), max(ap-as, bp-bs)+t.Scale))
			}
		}
		return t, true
	case a.Kind == KindTimestamp && b.Kind == KindTimestamp, a.Kind == KindTime && b.Kind == KindTime,
		a.Kind == KindTimeTZ && b.Kind == KindTimeTZ:
		// The more fractional digits, so that no value is rounded; with a
		// time zone if either has one, as in Postgres.
		t := finerTime(a, b)
		if b.TZ != "" {
			t.TZ = b.TZ
		}
		return t, true
	case a.isTimeOfDay() && b.isTimeOfDay():
		// A TIME and a time with time zone: a time with time zone (Postgres
		// converts the TIME).
		t := finerTime(a, b)
		t.Kind = KindTimeTZ
		return t.withFracDigits(t.fracDigits()), true
	case a.Kind == KindDate && b.Kind == KindTimestamp:
		return b, true
	case a.Kind == KindTimestamp && b.Kind == KindDate:
		return a, true
	case a.Kind == KindString && b.Kind == KindString:
		// Different lengths: no length; CHAR only if both are.
		return ColType{Kind: KindString, Fixed: a.Fixed && b.Fixed}, true
	case a.Kind == b.Kind:
		return a, true
	}
	return ColType{}, false
}

// likeMatch implements SQL LIKE: '%' matches any run of characters, '_' one
// character, and esc (if set) makes the next character literal.
func likeMatch(s, pat, esc string) bool {
	sr, pr := []rune(s), []rune(pat)
	var escR rune = -1
	if esc != "" {
		escR = []rune(esc)[0]
	}
	// Iterative matching with backtracking on the last '%'.
	si, pi, star, mark := 0, 0, -1, 0
	for si < len(sr) {
		if pi < len(pr) {
			c, literal := pr[pi], false
			if c == escR && pi+1 < len(pr) {
				c, literal = pr[pi+1], true
			}
			switch {
			case !literal && c == '%':
				star, mark = pi, si
				pi++
				continue
			case (!literal && c == '_') || c == sr[si]:
				si++
				if literal {
					pi += 2
				} else {
					pi++
				}
				continue
			}
		}
		if star < 0 {
			return false
		}
		mark++
		si, pi = mark, star+1
	}
	for pi < len(pr) && pr[pi] == '%' && rune('%') != escR {
		pi++
	}
	return pi == len(pr)
}
