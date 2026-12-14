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

// Set operations: UNION [ALL], INTERSECT [ALL], EXCEPT [ALL].
//
// Each branch is planned and run as its own query (so each still uses its
// table's index); the driver combines the results. Branch columns are
// matched by position and widened to a common type. Duplicates are detected
// with the hash-join equality rules (1 = 1.0 = 1.00), and NULLs count as
// equal to each other, as SQL requires for set operations. ORDER BY on the
// combined result may use output column names (the first branch's, as
// Postgres names them) or positions.

import (
	"context"
	"os"
	"strconv"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
)

type setOpPlan struct {
	op          string
	all         bool
	left, right *selectPlan
	order       []setOrderKey
}

type setOrderKey struct {
	col                   int
	desc                  bool
	nullsFirst, nullsLast bool
}

// setOpType is the common type of two branch columns.
func setOpType(a, b ColType) (ColType, bool) {
	switch {
	case a.Kind == KindNull:
		return b, true
	case b.Kind == KindNull || a == b:
		return a, true
	case a.Kind.isNumeric() && b.Kind.isNumeric():
		return commonType(a, b), true
	case a.Kind == b.Kind && (a.isTimeOfDay() || a.Kind == KindTimestamp):
		t := finerTime(a, b)
		if a.TZ != "" || b.TZ != "" {
			t.TZ = "UTC"
		}
		return t, true
	case a.isTimeOfDay() && b.isTimeOfDay():
		// A TIME and a time with time zone: a time with time zone, as in
		// Postgres.
		t := finerTime(a, b)
		t.Kind = KindTimeTZ
		return t.withFracDigits(t.fracDigits()), true
	case a.Kind == KindDate && b.Kind == KindTimestamp:
		return b, true
	case a.Kind == KindTimestamp && b.Kind == KindDate:
		return a, true
	case a.Kind == b.Kind:
		return commonType(a, b), true
	}
	return ColType{}, false
}

func (e *executor) planSetOp(ctx context.Context, sel *SelectStmt, plan *selectPlan) (*selectPlan, error) {
	op := sel.SetOp
	// Both branches are the body of the same subquery (if any), so outer
	// references from either one mark it correlated.
	sq := e.pendingSq
	e.pendingSq = sq
	left, err := e.planSelect(ctx, op.Left, e.paramTypes)
	if err != nil {
		return nil, err
	}
	e.pendingSq = sq
	right, err := e.planSelect(ctx, op.Right, e.paramTypes)
	e.pendingSq = nil
	if err != nil {
		return nil, err
	}
	if len(left.items) != len(right.items) {
		return nil, errorf(adbc.StatusInvalidArgument, "each %s query must have the same number of columns (%d and %d)",
			op.Op, len(left.items), len(right.items))
	}
	for i := range left.items {
		l, r := left.items[i], right.items[i]
		lt, rt := l.typ, r.typ
		// A quoted string literal takes the other branch's type, as in
		// Postgres: SELECT '1' UNION SELECT 1 is an integer (see unknown.go).
		lu, ru := unknownLiteral(l.expr), unknownLiteral(r.expr)
		switch {
		case lu && !ru && rt.Kind != KindNull:
			lt = literalType(l.expr, rt)
		case ru && !lu && lt.Kind != KindNull:
			rt = literalType(r.expr, lt)
		}
		t, ok := setOpType(lt, rt)
		if !ok {
			return nil, stateErrorf(stateDatatypeMismatch, "%s column %d: types %s and %s cannot be matched",
				op.Op, i+1, lt.SQLName(), rt.SQLName())
		}
		// Resolve an all-unknown column at this pairwise boundary. Keeping
		// NULL here would let (SELECT NULL UNION SELECT NULL) adopt the type
		// of a later branch, where Postgres has already resolved it to text.
		if t.Kind == KindNull {
			t = typeString
		}
		for _, it := range []planItem{l, r} {
			if unknownLiteral(it.expr) {
				if err := checkLiteral(it.expr, t); err != nil {
					return nil, invalidArg(err)
				}
			}
		}
		if (op.Op != "UNION" || !op.All) && containsPlainJSON(t) {
			return nil, jsonEqualityError()
		}
		plan.items = append(plan.items, planItem{name: l.name, typ: t})
	}
	sp := &setOpPlan{op: op.Op, all: op.All, left: left, right: right}
	for _, o := range sel.OrderBy {
		col := -1
		switch x := o.Expr.(type) {
		case *Literal:
			if x.V.T.Kind.isInteger() && !x.V.Null && x.V.I >= 1 && int(x.V.I) <= len(plan.items) {
				col = int(x.V.I) - 1
			}
		case *ColumnRef:
			// The columns are named by the first branch's.
			if x.Qualifier == "" {
				for i, it := range plan.items {
					if it.name == x.Name {
						if col >= 0 {
							return nil, stateErrorf(stateAmbiguousColumn, "ORDER BY %q is ambiguous", x.Name)
						}
						col = i
					}
				}
			}
		}
		if col < 0 {
			return nil, errorf(adbc.StatusInvalidArgument, "ORDER BY on a %s result must use output column names or positions", op.Op)
		}
		if containsPlainJSON(plan.items[col].typ) {
			return nil, jsonEqualityError()
		}
		sp.order = append(sp.order, setOrderKey{col: col, desc: o.Desc, nullsFirst: o.Nulls == NullsFirst, nullsLast: o.Nulls == NullsLast})
	}
	plan.setop = sp
	return plan, nil
}

// rowKey identifies a row for duplicate elimination (NULLs are equal).
func rowKey(row []Value) string {
	var b strings.Builder
	for _, v := range row {
		writeKey(&b, v)
	}
	return b.String()
}

// writeKey appends v's part of a row key, as rowKey, GROUP BY and DISTINCT
// aggregates build them: values that compare equal have the same part
// (joinKey: 1 and 1.0, 0.0 and -0.0, '1 mon' and '30 days'), and so do
// NULLs. Each part starts with its length, so the parts of two rows can't
// run into each other, whatever bytes their strings hold.
func writeKey(b *strings.Builder, v Value) {
	if v.Null {
		b.WriteByte('N')
		return
	}
	k, _ := joinKey(v)
	b.WriteString(strconv.Itoa(len(k)))
	b.WriteByte(':')
	b.WriteString(k)
}

// setOpDistinctBranches lets tests compare set operations with and without
// streaming each branch's distinct rows (runSetOp).
var setOpDistinctBranches = true

func (e *executor) runSetOp(ctx context.Context, plan *selectPlan, params []Value) ([][]Value, error) {
	sp := plan.setop
	if !sp.all && (sp.op == "INTERSECT" || sp.op == "EXCEPT") &&
		ctx.Value(compactJoinedSetKey{}) == nil && os.Getenv("REDIS_ARROW_COMPACT_JOINED_SET") == "1" {
		ctx = context.WithValue(ctx, compactJoinedSetKey{}, &compactJoinedSetCache{})
	}
	if sp.op == "UNION" && !sp.all && !e.gpuRequested && setOpDistinctBranches &&
		arrowReadOptimizationEnabled("REDIS_ARROW_SHARED_UNION_DISTINCT") {
		if leaves := sharedUnionDistinctLeaves(plan); len(leaves) >= 3 {
			return e.runSharedUnionDistinct(ctx, plan, leaves, params)
		}
	}
	observer, observing := cteNativePhaseFrom(ctx)
	observing = observing && plan.sel == observer.union
	branch := func(p *selectPlan, position int) ([][]Value, error) {
		readCtx := ctx
		var report func(int)
		if observing {
			readCtx, report = e.startCTENativePhase(ctx, observer, position)
		}
		var rows [][]Value
		handled := false
		var err error
		if !sp.all && setOpDistinctBranches {
			// UNION, INTERSECT and EXCEPT read each branch as a set: keep its
			// distinct rows as they stream (TPC-DS Q14's cross_items
			// intersects three years of each channel's joined rows, a few
			// thousand distinct tuples). Exact duplicates convert alike, and
			// the combined rows are still made distinct after conversion.
			rows, handled, err = e.distinctSetRows(readCtx, p, params)
			if err != nil {
				return nil, err
			}
		}
		if !handled {
			if rows, err = e.runSelect(readCtx, p, params); err != nil {
				return nil, err
			}
		}
		for _, row := range rows {
			if err := e.coerceSetRow(readCtx, row, plan.items); err != nil {
				return nil, err
			}
		}
		if report != nil {
			report(len(rows))
		}
		return rows, nil
	}
	left, err := branch(sp.left, 4)
	if err != nil {
		return nil, err
	}
	right, err := branch(sp.right, 5)
	if err != nil {
		return nil, err
	}

	var out [][]Value
	seen := map[string]bool{}
	keyFor := setKeyEncoder()
	distinct := func(k string, row []Value) {
		if !seen[k] {
			seen[k] = true
			out = append(out, row)
		}
	}
	counts := func(rows [][]Value) map[string]int {
		m := make(map[string]int, len(rows))
		for _, r := range rows {
			m[keyFor(r)]++
		}
		return m
	}
	switch sp.op {
	case "UNION":
		if sp.all {
			out = append(left, right...)
		} else {
			for _, r := range left {
				if err := cancelled(ctx); err != nil {
					return nil, err
				}
				distinct(keyFor(r), r)
			}
			for _, r := range right {
				if err := cancelled(ctx); err != nil {
					return nil, err
				}
				distinct(keyFor(r), r)
			}
		}
	case "INTERSECT":
		inRight := counts(right)
		for _, r := range left {
			if err := cancelled(ctx); err != nil {
				return nil, err
			}
			k := keyFor(r)
			if inRight[k] == 0 {
				continue
			}
			if sp.all {
				inRight[k]--
				out = append(out, r)
			} else {
				distinct(k, r)
			}
		}
	case "EXCEPT":
		inRight := counts(right)
		for _, r := range left {
			if err := cancelled(ctx); err != nil {
				return nil, err
			}
			k := keyFor(r)
			if inRight[k] > 0 {
				if sp.all {
					inRight[k]--
				}
				continue
			}
			if sp.all {
				out = append(out, r)
			} else {
				distinct(k, r)
			}
		}
	default:
		return nil, errorf(adbc.StatusNotImplemented, "unsupported set operation %s", sp.op)
	}

	if len(sp.order) > 0 {
		order := make([]planOrder, len(sp.order))
		keys := make([][]Value, len(out))
		for i, k := range sp.order {
			order[i] = planOrder{desc: k.desc, nullsFirst: k.nullsFirst, nullsLast: k.nullsLast}
		}
		for r, row := range out {
			for _, k := range sp.order {
				keys[r] = append(keys[r], row[k.col])
			}
		}
		idx := make([]int, len(out))
		for i := range idx {
			idx[i] = i
		}
		if err := cancelled(ctx); err != nil {
			return nil, err
		}
		if err := sortSlice(ctx, idx, func(a, b int) bool { return lessKeys(keys[idx[a]], keys[idx[b]], order) }); err != nil {
			return nil, err
		}
		sorted := make([][]Value, len(out))
		for i, j := range idx {
			sorted[i] = out[j]
		}
		out = sorted
	}
	return applyLimit(out, plan.sel.Offset, plan.sel.Limit), nil
}

func (e *executor) coerceSetRow(ctx context.Context, row []Value, items []planItem) error {
	if err := cancelled(ctx); err != nil {
		return err
	}
	for i, value := range row {
		converted, err := coerceIn(value, items[i].typ, e.zone())
		if err != nil {
			return invalidArg(err)
		}
		row[i] = converted
	}
	return nil
}
