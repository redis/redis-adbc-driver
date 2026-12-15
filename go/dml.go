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

// UPDATE … FROM, DELETE … USING and MERGE.
//
// All three join the target table with other relations through the join
// executor (join.go), then act on target rows by their HASH key, which the
// target's scan adds to every joined row (joinItem.tag):
//
//   - UPDATE t SET … FROM items WHERE … and DELETE FROM t USING items WHERE
//     …: the FROM / USING items are joined as in a SELECT, and the target is
//     cross-joined with them, so WHERE predicates linking it to them become
//     join conditions (a hash join, or an index lookup join on an indexed
//     target column), and WHERE predicates on the target alone run in its
//     index scan.
//   - MERGE INTO t USING src ON cond: src LEFT JOIN t ON cond, so ON
//     predicates on the target alone run in its index scan. With WHEN NOT
//     MATCHED BY SOURCE clauses it is a FULL JOIN instead, since those need
//     every target row.
//
// Every change is decided and checked before anything is written: SET and
// VALUES are evaluated and cast to the column types, NOT NULL and the CHECK
// constraints are checked (check.go), and so is the rule that MERGE changes
// a target row at most once. A RETURNING list is evaluated for each change
// then too (returning.go). The writes then go through the same paths as
// UPDATE, DELETE and INSERT (see exec.go): updates, then deletes, then
// inserts.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/apache/arrow-adbc/go/adbc"
)

// Names of the values the join adds to joined rows; they can't clash with
// column names, which are "alias.column".
const (
	targetTag = "\x00target" // the target row's HASH key
	sourceTag = "\x00source" // set when the row has a MERGE source row
)

// dmlJoin is the target table of a DML statement joined with other
// relations.
type dmlJoin struct {
	meta   *tableMeta // the target table
	target *joinItem
	jp     *joinPlan
	joined *tableMeta  // the joined relation (columns alias.column)
	rels   []relation  // every item, for name resolution
	sel    *SelectStmt // the join clauses, for bindJoin
}

// planDMLJoin resolves the target table and the other FROM items (from, the
// first with an empty Kind) and joins the target to them last, with kind and
// condition on. The target must be a table (not a view or CTE), as for
// UPDATE and DELETE.
func (e *executor) planDMLJoin(ctx context.Context, table TableName, alias string, from []JoinClause, kind string, on Expr) (*dmlJoin, error) {
	meta, err := e.loadTable(ctx, table)
	if err != nil {
		return nil, err
	}
	if meta.MaterializedSQL != "" {
		return nil, matViewWriteError(meta)
	}
	rel := tableRel(meta, alias)
	if alias == "" {
		rel.name = table.Name
	}
	// As in Postgres, the FROM items can't read the target. UPDATE and
	// DELETE (which join it CROSS, MERGE LEFT or FULL) have it in their
	// namespace: a LATERAL item that reads it is wrong.
	jp := &joinPlan{unseen: []unseenRel{{relation: rel, noHint: true, forbidden: kind == "CROSS"}}}
	for _, jc := range from {
		if err := e.addFromItem(ctx, jp, jc); err != nil {
			return nil, err
		}
	}
	target, err := jp.add(kind, rel)
	if err != nil {
		return nil, err
	}
	// UPDATE's and DELETE's target isn't part of the FROM items' joins.
	target.tag, target.comma = targetTag, kind == "CROSS"
	joined, rels := jp.finish()
	joins := append(slices.Clone(from[1:]), JoinClause{Kind: kind, On: on})
	return &dmlJoin{meta: meta, target: target, jp: jp, joined: joined, rels: rels, sel: &SelectStmt{Joins: joins}}, nil
}

// rows runs the join and returns the joined rows that satisfy where (bound
// in the join's scope). need lists the columns the statement reads.
func (dj *dmlJoin) rows(ctx context.Context, e *executor, where Expr, need map[string]bool, params []Value) ([]map[string]Value, error) {
	dj.jp.planPushdown(ctx, where)
	wp := wherePlan{residual: where, none: e.neverTrue(ctx, where)}
	_, rows, err := e.scan(ctx, scanRequest{meta: dj.joined, where: wp, need: need}, params)
	return rows, err
}

// bindFromJoins binds the join conditions of the FROM items of UPDATE …
// FROM or DELETE … USING (see bindJoin) and returns the columns their
// correlated subqueries read. As in Postgres, a join's ON clause reads only
// that join's sides, so not the target, which is joined to the items last:
// the conditions are bound in a scope of the other items, where the target
// is only found for errors (see unseenRel). WHERE reads it, and so does
// MERGE's ON, the target's own join condition.
func (e *executor) bindFromJoins(ctx context.Context, dj *dmlJoin) (map[string]bool, error) {
	target := dj.target.rel()
	rels := slices.DeleteFunc(slices.Clone(dj.rels), func(rel relation) bool { return rel.prefix == target.prefix })
	sc := e.pushScope(rels, "JOIN conditions")
	defer e.popScope()
	sc.unseen = []unseenRel{{relation: target, noHint: true}}
	if err := e.bindJoin(ctx, dj.sel, dj.jp); err != nil {
		return nil, err
	}
	return sc.needs, nil
}

// bindWhere binds the WHERE clause of UPDATE … FROM / DELETE … USING in
// the current scope.
func (e *executor) bindWhere(ctx context.Context, where Expr) error {
	if where == nil {
		return nil
	}
	if containsWindow(where) {
		return errWindowPlacement()
	}
	return e.bindClause(ctx, where, "WHERE")
}

// bindClause binds an expression of a statement's clause in the current
// scope; clause names it in the error for an aggregate in it.
func (e *executor) bindClause(ctx context.Context, x Expr, clause string) error {
	sc := e.scopes[len(e.scopes)-1]
	saved := sc.aggClause
	sc.aggClause = clause
	defer func() { sc.aggClause = saved }()
	if err := e.bind(ctx, x); err != nil {
		return err
	}
	if clause == "WHERE" || clause == "JOIN conditions" {
		return e.conditionTypeError(x, clause)
	}
	return nil
}

// runUpdateFrom implements UPDATE t SET … FROM items [WHERE …].
//
// A target row that matches several FROM rows is updated once. PostgreSQL
// then uses one of the matches, without saying which; here the matches must
// agree on the new values, and it is an error if they don't.
func (e *executor) runUpdateFrom(ctx context.Context, st *UpdateStmt, params []Value) (int64, error) {
	// With a WHERE that is never true, nothing is read (see empty.go).
	defer e.planningOnly(e.neverTrue(ctx, st.Where))()
	dj, err := e.planDMLJoin(ctx, st.Table, st.Alias, st.From, "CROSS", nil)
	if err != nil {
		return 0, err
	}
	cols, err := setTargets(dj.meta, dj.target.alias, st.Sets)
	if err != nil {
		return 0, err
	}
	need, err := e.bindFromJoins(ctx, dj)
	if err != nil {
		return 0, err
	}
	sc := e.pushScope(dj.rels, "UPDATE")
	defer e.popScope()
	for i, s := range st.Sets {
		if containsWindow(s.Expr) {
			return 0, errWindowPlacement()
		}
		if err := e.bind(ctx, s.Expr); err != nil {
			return 0, err
		}
		if err := recordWriteError(dj.meta.Columns[cols[i]], s.Expr); err != nil {
			return 0, err
		}
		columnRefs(s.Expr, need)
	}
	if err := e.bindWhere(ctx, st.Where); err != nil {
		return 0, err
	}
	maps.Copy(need, sc.needs)
	checks, err := e.tableChecks(ctx, dj.meta)
	if err != nil {
		return 0, err
	}
	checks.need(need, dj.target.prefix)
	ret, err := e.planReturning(ctx, st.Returning, dj.rels, dj.targetFirst(), false, need)
	if err != nil {
		return 0, err
	}
	rows, err := dj.rows(ctx, e, st.Where, need, params)
	if err != nil {
		return 0, err
	}
	env := e.newEnv(ctx, dj.joined.types(), params)
	var changes []rowChange
	var values [][]Value
	seen := map[string]int{}
	for _, row := range rows {
		if err := cancelled(ctx); err != nil {
			return 0, err
		}
		key := row[targetTag].S
		env.row = row
		vals, err := setValues(env, dj.meta, cols, st.Sets)
		if err != nil {
			return 0, err
		}
		if err := checks.checkChanged(row, dj.target.prefix, cols, vals); err != nil {
			return 0, err
		}
		if i, ok := seen[key]; ok {
			for j, v := range vals {
				if !sameValue(values[i][j], v) {
					return 0, errorf(adbc.StatusInvalidArgument,
						"a row of %q matches more than one FROM row, and they set column %q to different values (%s and %s)",
						dj.meta.Name, dj.meta.Columns[cols[j]].Name, valueText(values[i][j]), valueText(v))
				}
			}
			continue
		}
		seen[key] = len(changes)
		values = append(values, vals)
		changes = append(changes, newRowChange(dj.meta, key, cols, vals))
		if err := ret.addChanged(row, dj.meta, dj.target.prefix, cols, vals, ""); err != nil {
			return 0, err
		}
	}
	if err := e.writeUpdates(ctx, dj.meta, changes); err != nil {
		return 0, err
	}
	return int64(len(changes)), nil
}

// runDeleteUsing implements DELETE FROM t USING items [WHERE …]. A target
// row that matches several USING rows is deleted once.
func (e *executor) runDeleteUsing(ctx context.Context, st *DeleteStmt, params []Value) (int64, error) {
	// With a WHERE that is never true, nothing is read (see empty.go).
	defer e.planningOnly(e.neverTrue(ctx, st.Where))()
	dj, err := e.planDMLJoin(ctx, st.Table, st.Alias, st.Using, "CROSS", nil)
	if err != nil {
		return 0, err
	}
	need, err := e.bindFromJoins(ctx, dj)
	if err != nil {
		return 0, err
	}
	sc := e.pushScope(dj.rels, "WHERE")
	defer e.popScope()
	if err := e.bindWhere(ctx, st.Where); err != nil {
		return 0, err
	}
	maps.Copy(need, sc.needs)
	ret, err := e.planReturning(ctx, st.Returning, dj.rels, dj.targetFirst(), false, need)
	if err != nil {
		return 0, err
	}
	rows, err := dj.rows(ctx, e, st.Where, need, params)
	if err != nil {
		return 0, err
	}
	var keys []string
	seen := map[string]bool{}
	for _, row := range rows {
		if err := cancelled(ctx); err != nil {
			return 0, err
		}
		if key := row[targetTag].S; !seen[key] {
			seen[key] = true
			keys = append(keys, key)
			if err := ret.add(row, ""); err != nil {
				return 0, err
			}
		}
	}
	if err := e.deleteKeys(ctx, dj.meta, keys); err != nil {
		return 0, err
	}
	return int64(len(keys)), nil
}

// mergeClause is a bound WHEN clause.
type mergeClause struct {
	*MergeClause
	cols    []int // UPDATE: the target column of each SET
	targets []int // INSERT: the target column of each value
}

// runMerge implements MERGE. Each joined row is either matched (a source row
// and a target row), not matched (a source row only) or not matched by
// source (a target row only); the first WHEN clause of that kind whose
// condition holds decides what happens to it. The result is the number of
// rows inserted, updated or deleted.
func (e *executor) runMerge(ctx context.Context, st *MergeStmt, params []Value) (int64, error) {
	pop, err := e.pushCTEs(st.With)
	if err != nil {
		return 0, err
	}
	defer pop()
	kind := "LEFT"
	for _, c := range st.Clauses {
		if c.Match == MergeNotMatchedBySource {
			kind = "FULL"
		}
	}
	if err := checkMergeNames(st); err != nil {
		return 0, err
	}
	dj, err := e.planDMLJoin(ctx, st.Table, st.Alias, []JoinClause{st.Source}, kind, st.On)
	if err != nil {
		return 0, err
	}
	dj.jp.items[0].tag = sourceTag

	// ON and WHEN MATCHED clauses see the source and the target, WHEN NOT
	// MATCHED clauses only the source (there is no target row), and WHEN
	// NOT MATCHED BY SOURCE clauses only the target.
	need := map[string]bool{}
	inScope := func(rels []relation, fn func() error) error {
		sc := e.pushScope(rels, "MERGE WHEN conditions")
		defer e.popScope()
		if err := fn(); err != nil {
			return err
		}
		maps.Copy(need, sc.needs)
		return nil
	}
	if err := inScope(dj.rels, func() error { return e.bindJoin(ctx, dj.sel, dj.jp) }); err != nil {
		return 0, err
	}
	im := insertMeta(dj.meta)
	clauses := make([]mergeClause, len(st.Clauses))
	for i := range st.Clauses {
		c := &mergeClause{MergeClause: &st.Clauses[i]}
		rels := dj.rels
		switch c.Match {
		case MergeNotMatched:
			rels = dj.rels[:1]
		case MergeNotMatchedBySource:
			rels = dj.rels[1:]
		}
		if err := inScope(rels, func() error { return e.bindMergeClause(ctx, c.MergeClause, need) }); err != nil {
			return 0, mergeScopeHint(err, c.Match)
		}
		switch c.Action {
		case MergeUpdate:
			if c.cols, err = setTargets(dj.meta, dj.target.alias, c.Sets); err != nil {
				return 0, err
			}
		case MergeInsert:
			if c.targets, err = insertTargets(im, c.Columns); err != nil {
				return 0, err
			}
			if c.Values != nil && len(c.Values) != len(c.targets) {
				return 0, errorf(adbc.StatusInvalidArgument, "INSERT has %d target columns but %d values", len(c.targets), len(c.Values))
			}
		}
		clauses[i] = *c
	}
	ret, err := e.planReturning(ctx, st.Returning, dj.rels, dj.joined, true, need)
	if err != nil {
		return 0, err
	}
	checks, err := e.tableChecks(ctx, dj.meta)
	if err != nil {
		return 0, err
	}
	if slices.ContainsFunc(clauses, func(c mergeClause) bool { return c.Action == MergeUpdate }) {
		checks.need(need, dj.target.prefix)
	}
	defs := e.columnDefaults(ctx, im)
	for _, c := range clauses {
		if c.Action == MergeInsert {
			if err := defs.planInsert(c.targets, c.Values, false, ""); err != nil {
				return 0, err
			}
		}
	}
	rows, err := dj.rows(ctx, e, nil, need, params)
	if err != nil {
		return 0, err
	}

	// Decide and check every change before writing any.
	env := e.newEnv(ctx, dj.joined.types(), params)
	var updates []rowChange
	var deletes []string
	var inserts [][]Value
	changed := map[string]bool{}
	for _, row := range rows {
		if err := cancelled(ctx); err != nil {
			return 0, err
		}
		env.row = row
		target, matched := row[targetTag]
		match := MergeMatched
		if !matched {
			match = MergeNotMatched
		} else if _, ok := row[sourceTag]; !ok {
			match = MergeNotMatchedBySource
		}
		c, err := firstMergeClause(env, clauses, match)
		if err != nil {
			return 0, err
		}
		if c == nil || c.Action == MergeDoNothing {
			continue
		}
		if c.Action == MergeInsert {
			r, err := insertRow(env, im, defs, checks, c.targets, c.Values)
			if err != nil {
				return 0, err
			}
			inserts = append(inserts, r)
			if err := ret.addChanged(row, im, dj.target.prefix, nil, r, "INSERT"); err != nil {
				return 0, err
			}
			continue
		}
		key := target.S
		if changed[key] {
			return 0, errorf(adbc.StatusInvalidArgument,
				"MERGE command cannot affect row a second time: a row of %q matches more than one source row", dj.meta.Name)
		}
		changed[key] = true
		if c.Action == MergeDelete {
			deletes = append(deletes, key)
			if err := ret.add(row, "DELETE"); err != nil {
				return 0, err
			}
			continue
		}
		vals, err := setValues(env, dj.meta, c.cols, c.Sets)
		if err != nil {
			return 0, err
		}
		if err := checks.checkChanged(row, dj.target.prefix, c.cols, vals); err != nil {
			return 0, err
		}
		updates = append(updates, newRowChange(dj.meta, key, c.cols, vals))
		if err := ret.addChanged(row, dj.meta, dj.target.prefix, c.cols, vals, "UPDATE"); err != nil {
			return 0, err
		}
	}
	if im.Adopted && len(inserts) > 0 {
		if err := e.store.prepareKeyRows(ctx, im, inserts); err != nil {
			return 0, err
		}
	}
	if err := e.writeUpdates(ctx, dj.meta, updates); err != nil {
		return 0, err
	}
	if err := e.deleteKeys(ctx, dj.meta, deletes); err != nil {
		return 0, err
	}
	if _, err := e.store.insertRows(ctx, im, inserts); err != nil {
		return 0, err
	}
	return int64(len(updates) + len(deletes) + len(inserts)), nil
}

// bindMergeClause binds a WHEN clause's condition and values in the current
// scope, adding the columns they read to need.
func (e *executor) bindMergeClause(ctx context.Context, c *MergeClause, need map[string]bool) error {
	type part struct {
		x      Expr
		clause string // for the error of an aggregate in it
	}
	var parts []part
	for _, v := range c.Values {
		parts = append(parts, part{v, "VALUES"})
	}
	if c.Cond != nil {
		parts = append(parts, part{c.Cond, "MERGE WHEN conditions"})
	}
	for _, s := range c.Sets {
		parts = append(parts, part{s.Expr, "UPDATE"})
	}
	for _, p := range parts {
		if containsWindow(p.x) {
			return errWindowPlacement()
		}
		if err := e.bindClause(ctx, p.x, p.clause); err != nil {
			return err
		}
		columnRefs(p.x, need)
	}
	return nil
}

// checkMergeNames is Postgres's error for a MERGE source with the target's
// name, even when they are tables of different schemas (which a join
// allows).
func checkMergeNames(st *MergeStmt) error {
	target, source := st.Alias, st.Source.Alias
	if target == "" {
		target = st.Table.Name
	}
	if source == "" && st.Source.Table != nil {
		source = st.Source.Table.Name
	}
	if !(target == source) {
		return nil
	}
	return errorf(adbc.StatusInvalidArgument,
		"name %q specified more than once; the name is used both as MERGE target table and data source", target)
}

// mergeScopeHint explains an unknown column or table in a WHEN NOT MATCHED
// clause, which may refer to the source only (or, BY SOURCE, the target
// only).
func mergeScopeHint(err error, m MergeMatch) error {
	var ae adbc.Error
	if m == MergeMatched || !errors.As(err, &ae) || !(strings.HasPrefix(ae.Msg, "[redis] column ") ||
		strings.HasPrefix(ae.Msg, "[redis] missing FROM-clause entry ") || strings.HasPrefix(ae.Msg, "[redis] invalid reference to FROM-clause entry ")) {
		return err
	}
	if m == MergeNotMatched {
		ae.Msg += " (WHEN NOT MATCHED clauses can only refer to the source)"
	} else {
		ae.Msg += " (WHEN NOT MATCHED BY SOURCE clauses can only refer to the target)"
	}
	return ae
}

// firstMergeClause returns the first clause for rows of kind m whose
// condition holds for the row in env, or nil.
func firstMergeClause(env *evalEnv, clauses []mergeClause, m MergeMatch) (*mergeClause, error) {
	for i := range clauses {
		c := &clauses[i]
		if c.Match != m {
			continue
		}
		if c.Cond == nil {
			return c, nil
		}
		v, err := env.eval(c.Cond)
		if err != nil {
			return nil, invalidArg(err)
		}
		if b, ok := truthy(v); ok && b {
			return c, nil
		}
	}
	return nil, nil
}

// sameValue reports whether two values of the same column type are equal,
// with NULL equal to NULL.
func sameValue(a, b Value) bool {
	if a.Null || b.Null {
		return a.Null == b.Null
	}
	return encodeStored(a) == encodeStored(b)
}

func valueText(v Value) string {
	if v.Null {
		return "NULL"
	}
	return fmt.Sprintf("%q", v.Text())
}
