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
	"fmt"
	"slices"

	"github.com/apache/arrow-adbc/go/adbc"
)

// A declared type for unconstrained NUMERIC results (#857).
//
// An unconstrained NUMERIC result column (a division involving NUMERIC,
// EXTRACT, a variance, or arithmetic over them) takes its Arrow precision
// and scale from the values it returns (resolveNumericColumns), so
// ExecuteSchema refuses to describe it (#824) and its rows materialize before
// the schema is published. OptionStringUnconstrainedNumeric names a
// NUMERIC(p,s) that every such top-level column gets instead, as if the
// outermost select list cast it: ExecuteSchema reports it, and the batches,
// empty results and partitions use it. Values convert as CAST converts them,
// rounding to the scale, and one with more than p digits fails with 22003.
//
// Only what a connection returns changes. Stored tables and views, CREATE
// TABLE … AS, INSERT … SELECT, nested fields (#844's exact fallback) and the
// SQL catalogs are unchanged.

// OptionStringUnconstrainedNumeric (database or connection): a NUMERIC(p,s)
// for top-level result columns of unconstrained NUMERIC type; empty, the
// default, leaves them value-dependent.
const OptionStringUnconstrainedNumeric = "adbc.redis.unconstrained_numeric"

// parseUnconstrainedNumeric reads the option's value: a NUMERIC, DECIMAL or
// DEC type name with an explicit precision, as a CAST takes it, or "" to
// unset it (a zero ColType). Bare NUMERIC, which CAST reads as
// NUMERIC(38,9), is refused as ambiguous here.
func parseUnconstrainedNumeric(value string) (ColType, error) {
	if value == "" {
		return ColType{}, nil
	}
	bad := func(detail string) (ColType, error) {
		return ColType{}, errorf(adbc.StatusInvalidArgument, "invalid %s %q: %s (want NUMERIC(p,s) with a precision from 1 to 76, or empty to unset)",
			OptionStringUnconstrainedNumeric, value, detail)
	}
	toks, err := lex(value)
	if err != nil {
		return bad(err.Error())
	}
	p := &parser{src: value, toks: toks}
	spec, err := p.parseTypeSpec()
	if err != nil {
		return bad(err.Error())
	}
	if p.peek().kind != tokEOF {
		return bad(fmt.Sprintf("unexpected %q", p.peek().text))
	}
	switch spec.Name {
	case "NUMERIC", "DECIMAL", "DEC":
	default:
		return bad("not a NUMERIC type")
	}
	if spec.Array {
		return bad("not a NUMERIC type")
	}
	if len(spec.Params) == 0 {
		return bad("the precision is required")
	}
	t, err := colTypeFromSQL(spec)
	if err != nil {
		return bad(err.Error())
	}
	if t.Kind != KindDecimal || t.Precision == 0 {
		return bad("not a NUMERIC(p,s) type")
	}
	return t, nil
}

// formatUnconstrainedNumeric is the option's value for t: NUMERIC(p,s), or
// "" when unset.
func formatUnconstrainedNumeric(t ColType) string {
	if t.Kind != KindDecimal {
		return ""
	}
	return fmt.Sprintf("NUMERIC(%d,%d)", t.Precision, t.Scale)
}

// valueDependentType reports whether a result column of type t takes its
// Arrow precision and scale from its values (see valueDependentColumn).
func valueDependentType(t ColType) bool {
	return t.Kind == KindDecimal && t.Precision == 0
}

// declareNumericResult gives the top-level plan's unconstrained NUMERIC
// output columns the declared type e.numericResult, if one is set. Each such
// item's expression is wrapped in a CAST, so every execution path (streams,
// partitions, materialized rows) evaluates it. GROUP BY, ORDER BY and
// DISTINCT ON were resolved while planning, so they keep the exact
// expression. A set operation's items have no expression: its branches'
// rows are coerced to the item types (runSetOp, unionRows), which converts
// them as a CAST does.
//
// Call it only on the plan whose rows a statement returns, never on a
// derived table, CTE, view, subquery or set-operation branch.
func (e *executor) declareNumericResult(plan *selectPlan) {
	t := e.numericResult
	if t.Kind != KindDecimal || !slices.ContainsFunc(plan.items, func(it planItem) bool { return valueDependentType(it.typ) }) {
		return
	}
	// The items are the plan's own; cloning keeps any other holder of the
	// slice unchanged.
	plan.items = slices.Clone(plan.items)
	for i, it := range plan.items {
		if !valueDependentType(it.typ) {
			continue
		}
		plan.items[i].typ = t
		if it.expr != nil {
			plan.items[i].expr = &Cast{X: it.expr, T: t}
		}
	}
}

// declareNumericColumns is declareNumericResult for result columns that are
// not a plan's items (RETURNING): a copy of cols with the declared type, and
// whether any column changed.
func (e *executor) declareNumericColumns(cols []resultColumn) ([]resultColumn, bool) {
	t := e.numericResult
	if t.Kind != KindDecimal || !slices.ContainsFunc(cols, func(c resultColumn) bool { return valueDependentType(c.Type) }) {
		return cols, false
	}
	cols = slices.Clone(cols)
	for i := range cols {
		if valueDependentType(cols[i].Type) {
			cols[i].Type = t
		}
	}
	return cols, true
}

// declareNumericRows converts the values of a materialized result's
// unconstrained NUMERIC columns to the declared type, as CAST does, and
// gives the columns that type. A SELECT's plan is already declared
// (declareNumericResult), so this converts RETURNING results.
func (e *executor) declareNumericRows(res *execResult) error {
	cols, changed := e.declareNumericColumns(res.cols)
	if !changed {
		return nil
	}
	z := e.zone()
	for _, row := range res.rows {
		for j, c := range res.cols {
			if j >= len(row) || !valueDependentType(c.Type) {
				continue
			}
			v, err := castValue(row[j], cols[j].Type, z)
			if err != nil {
				return invalidArg(err)
			}
			row[j] = v
		}
	}
	res.cols = cols
	return nil
}
