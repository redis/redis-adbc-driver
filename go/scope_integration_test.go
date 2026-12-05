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

// Name resolution across query levels (#102). As in Postgres, a FROM item
// with an alias is visible only by its alias, so in a subquery that reads
// a table under an alias, the table's own name means an enclosing query's
// item: in `SELECT … FROM t WHERE EXISTS (SELECT 1 FROM t x WHERE x.v >
// t.v)`, t.v is the outer row's.
//
// Schema-qualified references (#111): s.t.col names only the table t of
// schema s read without an alias, and two such tables of different schemas
// may be FROM items together.

import (
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/array"
)

// setupScope creates it_sc.t (the issue's table) and it_sc.e (keyed
// events: v grows within each k).
func (h *sqlHarness) setupScope() {
	h.t.Helper()
	h.exec(`DROP SCHEMA IF EXISTS it_sc CASCADE`)
	h.exec(`CREATE SCHEMA it_sc`)
	h.t.Cleanup(func() { h.exec(`DROP SCHEMA IF EXISTS it_sc CASCADE`) })
	h.exec(`CREATE TABLE it_sc.t (id INTEGER, v INTEGER)`)
	h.exec(`INSERT INTO it_sc.t VALUES (1, 10), (2, 20)`)
	h.exec(`CREATE TABLE it_sc.e (id INTEGER, k INTEGER, v INTEGER)`)
	h.exec(`INSERT INTO it_sc.e VALUES (1, 1, 10), (2, 1, 20), (3, 1, 30), (4, 2, 5), (5, 2, 15)`)
}

// expectScopeError runs a query (or, with exec, a statement) and checks that
// it fails with an error containing substr. Unlike expectError, it goes on
// after a mismatch.
func (h *sqlHarness) expectScopeError(sql, substr string, exec bool) {
	h.t.Helper()
	var err error
	if exec {
		err = h.execErr(sql)
	} else {
		var st adbc.StatementWithContext
		if st, err = h.conn.NewStatement(h.ctx); err != nil {
			h.t.Fatal(err)
		}
		defer st.Close(h.ctx)
		if err := st.SetSqlQuery(h.ctx, sql); err != nil {
			h.t.Fatal(err)
		}
		var rdr array.RecordReader
		if rdr, _, err = st.ExecuteQuery(h.ctx); err == nil {
			rdr.Release()
		}
	}
	if err == nil {
		h.t.Errorf("%s: expected an error containing %q", sql, substr)
	} else if !strings.Contains(err.Error(), substr) {
		h.t.Errorf("%s: error %q does not contain %q", sql, err, substr)
	}
}

// The issue's queries.
func TestSQLAliasScopeIssue(t *testing.T) {
	h := newSQLHarness(t)
	h.setupScope()
	h.expectRows(`select id from it_sc.t where exists (select 1 from it_sc.t x where x.v > t.v)`, "1")
	h.expectRows(`select id, (select count(*) from it_sc.t x where x.v < t.v) from it_sc.t order by id`, "1|0", "2|1")
	h.expectRows(`select id from it_sc.t o where exists (select 1 from it_sc.t x where x.v > o.v)`, "1")
}

// The rule at every level and in every kind of subquery.
func TestSQLAliasScopeForms(t *testing.T) {
	h := newSQLHarness(t)
	h.setupScope()

	// Nested two levels deep: t.v is the outermost row's, x.v the middle
	// one's.
	h.expectRows(`SELECT id FROM it_sc.t WHERE EXISTS (SELECT 1 FROM it_sc.t x
			WHERE EXISTS (SELECT 1 FROM it_sc.t y WHERE y.v > x.v AND y.v > t.v)) ORDER BY id`, "1")
	h.expectRows(`SELECT id FROM it_sc.t WHERE EXISTS (SELECT 1 FROM it_sc.t x
			WHERE x.id = t.id AND EXISTS (SELECT 1 FROM it_sc.t y WHERE y.v > t.v)) ORDER BY id`, "1")
	// The same table three times: the previous event of each key.
	h.expectRows(`SELECT id, (SELECT x.id FROM it_sc.e x WHERE x.k = e.k AND x.v < e.v
			AND NOT EXISTS (SELECT 1 FROM it_sc.e y WHERE y.k = e.k AND y.v > x.v AND y.v < e.v)) AS prev
		FROM it_sc.e ORDER BY id`,
		"1|NULL", "2|1", "3|2", "4|NULL", "5|4")
	// The outer query is a join: e.k is its item e.
	h.expectRows(`SELECT t.id, e.id FROM it_sc.t JOIN it_sc.e ON e.v = t.v
		WHERE EXISTS (SELECT 1 FROM it_sc.e x WHERE x.k = e.k AND x.v > e.v) ORDER BY 1`, "1|1", "2|2")
	// A join in the subquery.
	h.expectRows(`SELECT id FROM it_sc.t WHERE EXISTS (SELECT 1 FROM it_sc.t x JOIN it_sc.e y ON y.v = x.v
		WHERE x.v > t.v) ORDER BY id`, "1")

	// A CTE named like the table, outside and inside the subquery.
	h.expectRows(`WITH t AS (SELECT id, v - 5 AS v FROM it_sc.t)
		SELECT id FROM t WHERE EXISTS (SELECT 1 FROM it_sc.t x WHERE x.v > t.v) ORDER BY id`, "1", "2")
	h.expectRows(`WITH t AS (SELECT id, v + 5 AS v FROM it_sc.t)
		SELECT id FROM it_sc.t WHERE EXISTS (SELECT 1 FROM t x WHERE x.v < t.v) ORDER BY id`, "2")

	// LATERAL.
	h.expectRows(`SELECT t.id, l.n FROM it_sc.t, LATERAL (SELECT COUNT(*) AS n FROM it_sc.t x WHERE x.v < t.v) l
		ORDER BY t.id`, "1|0", "2|1")

	// Scalar subqueries in WHERE, HAVING and ORDER BY (and in the SELECT list,
	// above).
	h.expectRows(`SELECT id FROM it_sc.t WHERE (SELECT COUNT(*) FROM it_sc.t x WHERE x.v < t.v) = 1`, "2")
	h.expectRows(`SELECT v, COUNT(*) FROM it_sc.t GROUP BY v
		HAVING (SELECT COUNT(*) FROM it_sc.t x WHERE x.v < t.v) = 1`, "20|1")
	h.expectRows(`SELECT id FROM it_sc.t ORDER BY (SELECT COUNT(*) FROM it_sc.t x WHERE x.v > t.v), id`, "2", "1")

	// IN, NOT IN, ALL and ANY.
	h.expectRows(`SELECT id FROM it_sc.t WHERE v - 10 IN (SELECT x.v FROM it_sc.t x WHERE x.v < t.v) ORDER BY id`, "2")
	h.expectRows(`SELECT id FROM it_sc.t WHERE v - 10 NOT IN (SELECT x.v FROM it_sc.t x WHERE x.v < t.v) ORDER BY id`, "1")
	h.expectRows(`SELECT id FROM it_sc.t WHERE v > ALL (SELECT x.v FROM it_sc.t x WHERE x.id <> t.id) ORDER BY id`, "2")
	h.expectRows(`SELECT id FROM it_sc.t WHERE v < ANY (SELECT x.v FROM it_sc.t x WHERE x.id <> t.id) ORDER BY id`, "1")

	// A derived table, a view and set operations.
	h.expectRows(`SELECT id FROM (SELECT id FROM it_sc.t WHERE EXISTS (SELECT 1 FROM it_sc.t x WHERE x.v > t.v)) d`, "1")
	h.exec(`CREATE VIEW it_sc.later AS SELECT id FROM it_sc.t WHERE EXISTS (SELECT 1 FROM it_sc.t x WHERE x.v > t.v)`)
	h.expectRows(`SELECT id FROM it_sc.later`, "1")
	h.expectRows(`SELECT id FROM it_sc.t WHERE EXISTS (SELECT 1 FROM it_sc.t x WHERE x.v > t.v)
		UNION ALL SELECT id + 10 FROM it_sc.t WHERE EXISTS (SELECT 1 FROM it_sc.t x WHERE x.v < t.v) ORDER BY 1`, "1", "12")
	h.expectRows(`SELECT id FROM it_sc.t WHERE EXISTS (SELECT x.id FROM it_sc.t x WHERE x.v > t.v
		UNION SELECT y.id FROM it_sc.t y WHERE y.v < t.v - 5) ORDER BY id`, "1", "2")

	// What doesn't change: an item without an alias is visible by its name
	// (the innermost one), also schema-qualified, and an unqualified column
	// is the innermost level's.
	h.expectRows(`SELECT id FROM it_sc.t WHERE EXISTS (SELECT 1 FROM it_sc.t WHERE t.v > 15) ORDER BY id`, "1", "2")
	h.expectRows(`SELECT id FROM it_sc.t o WHERE EXISTS (SELECT 1 FROM it_sc.t WHERE t.v > o.v) ORDER BY id`, "1")
	h.expectRows(`SELECT id FROM it_sc.t WHERE EXISTS (SELECT 1 FROM it_sc.t x WHERE x.v > it_sc.t.v) ORDER BY id`, "1")
	h.expectRows(`SELECT it_sc.t.id FROM it_sc.t WHERE it_sc.t.v > 15`, "2")
	h.expectRows(`SELECT id FROM it_sc.t WHERE EXISTS (SELECT 1 FROM it_sc.t x WHERE v > 15) ORDER BY id`, "1", "2")
}

// A subquery correlated through the outer table's name still runs as a
// semi-join when its correlation is `inner = outer`, and otherwise per
// distinct outer value; an uncorrelated one still runs once.
func TestSQLAliasScopeSubqueryPaths(t *testing.T) {
	h := newSQLHarness(t)
	h.setupScope()
	semi := func(w subqueryWork, what string) {
		t.Helper()
		if w.semiJoins != 1 || w.runs != 0 {
			t.Errorf("%s: %+v, want 1 semi-join and no per-row runs", what, w)
		}
	}
	semi(h.expectWork(`SELECT id FROM it_sc.t WHERE EXISTS (SELECT 1 FROM it_sc.t x WHERE x.id - 1 = t.id)`, "1"), "EXISTS")
	semi(h.expectWork(`SELECT id FROM it_sc.t WHERE NOT EXISTS (SELECT 1 FROM it_sc.t x WHERE x.id - 1 = t.id)`, "2"), "NOT EXISTS")
	semi(h.expectWork(`SELECT id FROM it_sc.t WHERE id + 1 IN (SELECT x.id FROM it_sc.t x WHERE x.v - 10 = t.v)`, "1"), "IN")
	semi(h.expectWork(`SELECT id FROM it_sc.e WHERE k IN (SELECT x.k FROM it_sc.e x WHERE x.id - 1 = e.id) ORDER BY id`,
		"1", "2", "4"), "IN on the same column")
	semi(h.expectWork(`SELECT id FROM it_sc.e WHERE (k, v) IN (SELECT x.k, x.v - 10 FROM it_sc.e x WHERE x.id - 1 = e.id)
		ORDER BY id`, "1", "2", "4"), "row IN")

	// x.v > e.v compares an inner column with an outer one of the same class:
	// the semi-join evaluates it on the group of x.k = e.k (semiResidual).
	semi(h.expectWork(`SELECT id FROM it_sc.e WHERE EXISTS (SELECT 1 FROM it_sc.e x WHERE x.k = e.k AND x.v > e.v) ORDER BY id`,
		"1", "2", "4"), "EXISTS with a residual comparison")
	// x.v > e.v + 0 keeps it per row: once per distinct (k, v) of the outer rows.
	w := h.expectWork(`SELECT id FROM it_sc.e WHERE EXISTS (SELECT 1 FROM it_sc.e x WHERE x.k = e.k AND x.v > e.v + 0) ORDER BY id`,
		"1", "2", "4")
	if w.semiJoins != 0 || w.runs != 5 {
		t.Errorf("per-row EXISTS: %+v, want 5 runs and no semi-join", w)
	}
	w = h.expectWork(`SELECT id, (SELECT COUNT(*) FROM it_sc.t x WHERE x.v < t.v) FROM it_sc.t ORDER BY id`, "1|0", "2|1")
	if w.semiJoins != 0 || w.runs != 2 {
		t.Errorf("per-row scalar subquery: %+v, want 2 runs", w)
	}
	// Uncorrelated (x.v is the subquery's own column): one run for all the
	// rows.
	w = h.expectWork(`SELECT id, v IN (SELECT x.v FROM it_sc.t x WHERE x.v > 15) FROM it_sc.t ORDER BY id`, "1|false", "2|true")
	if w.runs != 1 || w.semiJoins != 0 {
		t.Errorf("uncorrelated IN: %+v, want 1 run", w)
	}
}

// UPDATE, DELETE, UPDATE … FROM, DELETE … USING and MERGE, whose target's
// name is visible in their subqueries.
func TestSQLAliasScopeDML(t *testing.T) {
	h := newSQLHarness(t)
	h.setupScope()
	h.exec(`CREATE TABLE it_sc.w (id INTEGER, v INTEGER, n INTEGER)`)
	reset := func() {
		h.exec(`DELETE FROM it_sc.w`)
		h.exec(`INSERT INTO it_sc.w VALUES (1, 10, NULL), (2, 20, NULL), (3, 30, NULL)`)
	}

	reset()
	h.expectAffected(`UPDATE it_sc.w SET n = 1 WHERE EXISTS (SELECT 1 FROM it_sc.w x WHERE x.v > w.v)`, 2)
	h.expectRows(`SELECT id, n FROM it_sc.w ORDER BY id`, "1|1", "2|1", "3|NULL")
	h.expectAffected(`UPDATE it_sc.w SET n = (SELECT COUNT(*) FROM it_sc.w x WHERE x.v < w.v)`, 3)
	h.expectRows(`SELECT id, n FROM it_sc.w ORDER BY id`, "1|0", "2|1", "3|2")
	h.expectRows(`UPDATE it_sc.w SET n = 9 WHERE id = 3 RETURNING id, (SELECT COUNT(*) FROM it_sc.w x WHERE x.v < w.v)`, "3|2")
	h.expectAffected(`UPDATE it_sc.w o SET n = 7 WHERE EXISTS (SELECT 1 FROM it_sc.w x WHERE x.v > o.v)`, 2)
	h.expectRows(`SELECT id, n FROM it_sc.w ORDER BY id`, "1|7", "2|7", "3|9")
	h.expectAffected(`DELETE FROM it_sc.w WHERE EXISTS (SELECT 1 FROM it_sc.w x WHERE x.v < w.v)`, 2)
	h.expectRows(`SELECT id FROM it_sc.w ORDER BY id`, "1")

	// A semi-join.
	reset()
	h.expectAffected(`DELETE FROM it_sc.w WHERE EXISTS (SELECT 1 FROM it_sc.w x WHERE x.id - 1 = w.id)`, 2)
	h.expectRows(`SELECT id FROM it_sc.w ORDER BY id`, "3")

	// UPDATE … FROM and DELETE … USING.
	reset()
	h.expectAffected(`UPDATE it_sc.w SET n = s.v FROM it_sc.t s
		WHERE s.id = w.id AND EXISTS (SELECT 1 FROM it_sc.w x WHERE x.v < w.v)`, 1)
	h.expectRows(`SELECT id, n FROM it_sc.w ORDER BY id`, "1|NULL", "2|20", "3|NULL")
	h.expectAffected(`DELETE FROM it_sc.w USING it_sc.t s
		WHERE s.id = w.id AND EXISTS (SELECT 1 FROM it_sc.w x WHERE x.v < w.v)`, 1)
	h.expectRows(`SELECT id FROM it_sc.w ORDER BY id`, "1", "3")

	// MERGE.
	reset()
	h.expectAffected(`MERGE INTO it_sc.w USING it_sc.t s ON s.id = w.id
		WHEN MATCHED AND EXISTS (SELECT 1 FROM it_sc.w x WHERE x.v < w.v) THEN UPDATE SET n = s.v + 100
		WHEN MATCHED THEN UPDATE SET n = -1`, 2)
	h.expectRows(`SELECT id, n FROM it_sc.w ORDER BY id`, "1|-1", "2|120", "3|NULL")
}

// Postgres's errors.
func TestSQLAliasScopeErrors(t *testing.T) {
	h := newSQLHarness(t)
	h.setupScope()
	h.exec(`CREATE TABLE it_sc.w (id INTEGER, v INTEGER, n INTEGER)`)
	h.exec(`INSERT INTO it_sc.w VALUES (1, 10, NULL)`)

	// The table's name where only its alias is visible.
	const hintX = `invalid reference to FROM-clause entry for table "t"; perhaps you meant to reference the table alias "x"`
	h.expectScopeError(`SELECT t.id FROM it_sc.t x`, hintX, false)
	h.expectScopeError(`SELECT t.* FROM it_sc.t x`, hintX, false)
	h.expectScopeError(`SELECT id FROM it_sc.t o WHERE EXISTS (SELECT 1 FROM it_sc.t x WHERE x.v > t.v)`, hintX, false)
	h.expectScopeError(`SELECT x.id FROM it_sc.t x JOIN it_sc.e y ON y.id = t.id`, hintX, false)
	h.expectScopeError(`UPDATE it_sc.w o SET n = 1 WHERE w.id = 1`,
		`invalid reference to FROM-clause entry for table "w"; perhaps you meant to reference the table alias "o"`, true)
	h.expectScopeError(`DELETE FROM it_sc.w o WHERE EXISTS (SELECT 1 FROM it_sc.w x WHERE x.v > w.v)`,
		`invalid reference to FROM-clause entry for table "w"; perhaps you meant to reference the table alias "x"`, true)
	h.expectRows(`SELECT id, n FROM it_sc.w`, "1|NULL")

	// A name no level has.
	h.expectScopeError(`SELECT z.id FROM it_sc.t`, `missing FROM-clause entry for table "z"`, false)
	h.expectScopeError(`SELECT id FROM it_sc.t WHERE EXISTS (SELECT 1 FROM it_sc.t x WHERE x.v > z.v)`,
		`missing FROM-clause entry for table "z"`, false)
	h.expectScopeError(`UPDATE it_sc.w SET n = z.v`, `missing FROM-clause entry for table "z"`, true)

	// The innermost item of a name hides the outer ones, also for a column
	// only an outer one has.
	h.expectScopeError(`SELECT id FROM it_sc.e WHERE EXISTS (SELECT 1 FROM it_sc.t e WHERE e.k = 1)`,
		`column "e.k" does not exist in table "t"`, false)

	// Ambiguous names, at the innermost level that has them.
	h.expectScopeError(`SELECT id FROM it_sc.t, it_sc.e`, `column reference "id" is ambiguous`, false)
	h.expectScopeError(`SELECT id FROM it_sc.t WHERE EXISTS (SELECT 1 FROM it_sc.t x, it_sc.e y WHERE id = 1)`,
		`column reference "id" is ambiguous`, false)
	h.expectScopeError(`SELECT 1 FROM it_sc.t, it_sc.e t`, `table name "t" specified more than once`, false)
}

// A join's ON clause among the FROM items of UPDATE … FROM or DELETE …
// USING reads only that join's sides, not the target, as in Postgres;
// WHERE reads the target, and so does MERGE's ON. The messages are pg16's
// for the same statements.
func TestSQLJoinConditionScopeDML(t *testing.T) {
	h := newSQLHarness(t)
	h.exec(`DROP SCHEMA IF EXISTS it_scj CASCADE`)
	h.exec(`CREATE SCHEMA it_scj`)
	t.Cleanup(func() { h.exec(`DROP SCHEMA IF EXISTS it_scj CASCADE`) })
	h.exec(`CREATE TABLE it_scj.t (a INTEGER, b INTEGER)`)
	h.exec(`CREATE TABLE it_scj.u (a INTEGER, c INTEGER)`)
	h.exec(`INSERT INTO it_scj.u VALUES (1, 3), (2, 5), (2, 6)`)
	reset := func() {
		h.exec(`DELETE FROM it_scj.t`)
		h.exec(`INSERT INTO it_scj.t VALUES (1, 2), (2, 3), (3, NULL)`)
	}
	reset()

	// The target's column b, unqualified.
	columnB := func(entry string) string {
		return `column "b" does not exist; there is a column named "b" in table "` + entry +
			`", but it cannot be referenced from this part of the query`
	}
	for _, c := range []struct{ sql, want string }{
		// The issue's statements.
		{`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON v.a = t.a`, invalidEntry("t", "t")},
		{`DELETE FROM it_scj.t USING it_scj.u JOIN it_scj.u AS v ON v.c = t.b`, invalidEntry("t", "t")},
		// The target under an alias: the detail names the alias.
		{`UPDATE it_scj.t AS x SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON v.a = x.a`, invalidEntry("x", "x")},
		{`UPDATE it_scj.t AS x SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON v.a = t.a`, invalidEntry("t", "x")},
		{`DELETE FROM it_scj.t AS x USING it_scj.u JOIN it_scj.u AS v ON v.a = t.a`, invalidEntry("t", "x")},
		{`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON v.a = it_scj.t.a`, invalidEntry("t", "t")},
		{`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON v.a = t.zz`, invalidEntry("t", "t")},
		// The target comes first, before an item that reads its table.
		{`UPDATE it_scj.t SET b = 0 FROM it_scj.t AS y JOIN it_scj.u ON u.a = t.a`, invalidEntry("t", "t")},
		{`UPDATE it_scj.t AS x SET b = 0 FROM it_scj.t AS y JOIN it_scj.u ON u.a = t.a`, invalidEntry("t", "x")},
		// An unqualified column only the target has.
		{`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON v.a = b`, columnB("t")},
		{`DELETE FROM it_scj.t USING it_scj.u JOIN it_scj.u AS v ON v.c = b`, columnB("t")},
		{`UPDATE it_scj.t AS x SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON v.a = b`, columnB("x")},
		// In a subquery of the ON clause, and in a derived table there.
		{`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON EXISTS (SELECT 1 WHERE v.a = t.a)`, invalidEntry("t", "t")},
		{`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON EXISTS (SELECT 1 WHERE v.a = b)`, columnB("t")},
		{`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON EXISTS (SELECT 1 FROM (SELECT t.a) d)`, invalidEntry("t", "t")},
		{`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON EXISTS (SELECT max(t.a))`, invalidEntry("t", "t")},
		// Other joins, and items after the join.
		{`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON v.a = u.a JOIN it_scj.u AS w ON w.a = t.a`, invalidEntry("t", "t")},
		{`UPDATE it_scj.t SET b = 0 FROM it_scj.u LEFT JOIN it_scj.u AS v ON v.a = t.a`, invalidEntry("t", "t")},
		{`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON v.a = t.a, it_scj.u AS w`, invalidEntry("t", "t")},
		{`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON t.b IS NULL AND v.a = u.a`, invalidEntry("t", "t")},
		// Also where nothing is read.
		{`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON v.a = t.a WHERE false`, invalidEntry("t", "t")},
	} {
		h.expectErrorText(c.sql, c.want)
	}
	h.expectRows(`SELECT a, b FROM it_scj.t ORDER BY a`, "1|2", "2|3", "3|NULL")
	// GetParameterSchema binds the statement the same way.
	if _, err := h.paramTypes(`UPDATE it_scj.t SET b = $1 FROM it_scj.u JOIN it_scj.u AS v ON v.a = t.a`); err == nil ||
		errText(err) != invalidEntry("t", "t") {
		t.Errorf("parameter schema: error %v, want %q", err, invalidEntry("t", "t"))
	}

	// WHERE reads the target.
	h.expectAffected(`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v ON v.a = u.a WHERE u.a = t.a`, 2)
	h.expectRows(`SELECT a, b FROM it_scj.t ORDER BY a`, "1|0", "2|0", "3|NULL")
	reset()
	h.expectAffected(`DELETE FROM it_scj.t USING it_scj.u JOIN it_scj.u AS v ON v.c = u.c WHERE v.c = t.b`, 1)
	h.expectRows(`SELECT a, b FROM it_scj.t ORDER BY a`, "1|2", "3|NULL")
	reset()
	h.expectAffected(`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v USING (a) WHERE u.a = t.a`, 2)
	h.expectRows(`SELECT a, b FROM it_scj.t ORDER BY a`, "1|0", "2|0", "3|NULL")
	// An item may have the target's name under an alias.
	reset()
	h.expectAffected(`UPDATE it_scj.t AS x SET b = 0 FROM it_scj.u AS t JOIN it_scj.u AS v ON v.a = t.a WHERE x.a = t.a`, 2)
	h.expectRows(`SELECT a, b FROM it_scj.t ORDER BY a`, "1|0", "2|0", "3|NULL")
	// A merged column of a NATURAL FULL JOIN.
	reset()
	h.expectAffected(`UPDATE it_scj.t SET b = 0 FROM it_scj.u NATURAL FULL JOIN it_scj.u AS v
		JOIN (SELECT 3 AS z) w ON w.z = c WHERE u.a = t.a`, 1)
	h.expectRows(`SELECT a, b FROM it_scj.t ORDER BY a`, "1|0", "2|3", "3|NULL")
	// A correlated subquery in ON reads v.c, which nothing else does.
	reset()
	h.expectRows(`UPDATE it_scj.t SET b = 0 FROM it_scj.u JOIN it_scj.u AS v
		ON v.a = u.a AND EXISTS (SELECT 1 FROM it_scj.u w WHERE w.c = v.c + 1) WHERE u.a = t.a RETURNING t.a, t.b`, "2|0")
	h.expectRows(`DELETE FROM it_scj.t USING it_scj.u JOIN it_scj.u AS v
		ON v.a = u.a AND EXISTS (SELECT 1 FROM it_scj.u w WHERE w.c = v.c + 1) WHERE u.a = t.a RETURNING t.a, t.b`, "2|0")
	h.expectRows(`SELECT a, b FROM it_scj.t ORDER BY a`, "1|2", "3|NULL")

	// MERGE's ON joins the target, so it reads it.
	reset()
	h.expectAffected(`MERGE INTO it_scj.t USING it_scj.u ON u.a = t.a AND u.c = 3 WHEN MATCHED THEN UPDATE SET b = 0`, 1)
	h.expectRows(`SELECT a, b FROM it_scj.t ORDER BY a`, "1|0", "2|3", "3|NULL")
}

// setupCommaJoins creates a(x), b(x) and c(x) holding (1), d(x, y) holding
// (1, 10) and (2, 20), e(y) holding (5) and an empty f(x) in the schema
// it_scc, which becomes the connection's search_path.
func (h *sqlHarness) setupCommaJoins() {
	h.t.Helper()
	h.exec(`DROP SCHEMA IF EXISTS it_scc CASCADE`)
	h.exec(`CREATE SCHEMA it_scc`)
	h.t.Cleanup(func() { h.exec(`DROP SCHEMA IF EXISTS it_scc CASCADE`) })
	h.exec(`SET search_path = it_scc`)
	for _, t := range []string{"a", "b", "c", "f"} {
		h.exec(`CREATE TABLE ` + t + ` (x INTEGER)`)
	}
	h.exec(`INSERT INTO a VALUES (1)`)
	h.exec(`INSERT INTO b VALUES (1)`)
	h.exec(`INSERT INTO c VALUES (1)`)
	h.exec(`CREATE TABLE d (x INTEGER, y INTEGER)`)
	h.exec(`INSERT INTO d VALUES (1, 10), (2, 20)`)
	h.exec(`CREATE TABLE e (y INTEGER)`)
	h.exec(`INSERT INTO e VALUES (5)`)
}

// A join's ON clause reads only its two sides, as in Postgres
// (transformJoinOnClause): the FROM items from the last comma up to it. A
// comma starts a new FROM-list item, while CROSS JOIN joins the items
// before it, so in `FROM a, b JOIN c ON …` the ON can't read a, and in
// `FROM a CROSS JOIN b JOIN c ON …` it can. The messages are pg16's for
// the same statements.
func TestSQLJoinConditionScope(t *testing.T) {
	h := newSQLHarness(t)
	h.setupCommaJoins()

	columnY := `column "y" does not exist; there is a column named "y" in table "d", but it cannot be referenced from this part of the query`
	columnsX := `column "x" does not exist; there are columns named "x", but they are in tables that cannot be referenced ` +
		`from this part of the query; try using a table-qualified name`
	for _, c := range []struct{ sql, want string }{
		// The issue's queries: an item after the join, and one before a comma.
		{`SELECT * FROM a JOIN b ON b.x = c.x JOIN c ON true`, `missing FROM-clause entry for table "c"`},
		{`SELECT * FROM a, b JOIN c ON c.x = a.x`, invalidEntry("a", "a")},
		{`SELECT * FROM a JOIN b ON b.x = c.x, c`, `missing FROM-clause entry for table "c"`},
		{`SELECT * FROM a, b JOIN c ON c.x = b.x JOIN d ON d.x = a.x`, invalidEntry("a", "a")},
		// Under an alias, the detail names the alias.
		{`SELECT * FROM a AS p, b JOIN c ON c.x = p.x`, invalidEntry("p", "p")},
		{`SELECT * FROM a AS p, b JOIN c ON c.x = a.x`, invalidEntry("a", "p")},
		// Unqualified columns.
		{`SELECT * FROM d, b JOIN c ON c.x = y`, columnY},
		{`SELECT * FROM a, b, e JOIN e AS e2 ON e2.y = x`, columnsX},
		{`SELECT * FROM a NATURAL JOIN b, e JOIN e AS e2 ON e2.y = x`, columnsX},
		// From a subquery in the ON clause, from a derived table there, and
		// from a LATERAL item's ON clause.
		{`SELECT * FROM a, b JOIN c ON EXISTS (SELECT 1 WHERE a.x = 1)`, invalidEntry("a", "a")},
		{`SELECT * FROM a, b JOIN c ON EXISTS (SELECT * FROM (SELECT a.x) s)`, invalidEntry("a", "a")},
		{`SELECT * FROM a, b JOIN LATERAL (SELECT a.x AS z) l ON l.z = a.x`, invalidEntry("a", "a")},
		// In a subquery and a derived table. An enclosing query that has
		// no item a doesn't change that.
		{`SELECT (SELECT count(*) FROM a, b JOIN c ON c.x = a.x)`, invalidEntry("a", "a")},
		{`SELECT * FROM c WHERE EXISTS (SELECT 1 FROM a, b JOIN d ON d.x = a.x)`, invalidEntry("a", "a")},
		{`SELECT * FROM (SELECT * FROM a, b JOIN c ON c.x = a.x) s`, invalidEntry("a", "a")},
		// USING and NATURAL: the left side starts at the last comma.
		{`SELECT * FROM a, e JOIN c USING (x)`, `column "x" specified in USING clause does not exist in left table`},
		{`SELECT * FROM a CROSS JOIN b JOIN c USING (x)`, `common column name "x" appears more than once in left table`},
		{`SELECT * FROM a JOIN e USING (x)`, `column "x" specified in USING clause does not exist in right table`},
		{`SELECT * FROM a JOIN b USING (x, x)`, `column name "x" appears more than once in USING clause`},
		// A derived table on the right of a RIGHT join may need LATERAL to
		// read an item before the comma, but not its left side.
		{`SELECT * FROM a, b RIGHT JOIN (SELECT a.x) s ON true`, lateralRef("a", "a")},
		{`SELECT * FROM a, b RIGHT JOIN (SELECT b.x) s ON true`, invalidEntry("b", "b")},
		{`SELECT * FROM a, b RIGHT JOIN LATERAL (SELECT b.x AS z) s ON true`,
			`invalid reference to FROM-clause entry for table "b": the combining JOIN type must be INNER or LEFT for a LATERAL reference`},
		// Postgres runs these; the driver doesn't.
		{`SELECT * FROM a, b RIGHT JOIN LATERAL (SELECT a.x AS z) s ON true`,
			`a LATERAL reference to "a" from a later FROM-list item with a RIGHT or FULL JOIN is not implemented`},
		{`SELECT * FROM a, b RIGHT JOIN d ON d.x = b.x JOIN LATERAL (SELECT a.x AS z) s ON true`,
			`a LATERAL reference to "a" from a later FROM-list item with a RIGHT or FULL JOIN is not implemented`},
		// A recursive reference before the comma isn't in the outer join.
		{`WITH RECURSIVE r(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM b, r RIGHT JOIN c ON true WHERE n < 3) SELECT * FROM r`,
			`recursive reference to query "r" must not appear within an outer join`},
		// UPDATE … FROM and DELETE … USING. The target comes first.
		{`UPDATE d SET y = 0 FROM a, b JOIN c ON c.x = a.x`, invalidEntry("a", "a")},
		{`DELETE FROM d USING a, b JOIN c ON c.x = a.x`, invalidEntry("a", "a")},
		{`UPDATE d AS t SET y = 0 FROM d, b JOIN c ON c.x = d.x`, invalidEntry("d", "t")},
		{`UPDATE d SET y = 0 FROM a, b JOIN c ON c.x = y`, columnY},
	} {
		h.expectErrorText(c.sql, c.want)
	}
	h.expectScopeError(`SELECT * FROM b NATURAL FULL JOIN c, a JOIN d ON d.x = x`, `column reference "x" is ambiguous`, false)
	h.expectScopeError(`CREATE VIEW v AS SELECT * FROM a, b JOIN c ON c.x = a.x`, invalidEntry("a", "a"), true)
	if _, err := h.paramTypes(`SELECT * FROM a, b JOIN c ON c.x = a.x AND c.x = $1`); err == nil || errText(err) != invalidEntry("a", "a") {
		t.Errorf("parameter schema: error %v, want %q", err, invalidEntry("a", "a"))
	}
	h.expectRows(`SELECT * FROM d ORDER BY x`, "1|10", "2|20")

	// What the ON clause may read.
	h.expectRows(`SELECT * FROM a CROSS JOIN b JOIN c ON c.x = a.x`, "1|1|1")
	h.expectRows(`SELECT * FROM a, b JOIN c ON c.x = b.x WHERE a.x = c.x`, "1|1|1")
	h.expectRows(`SELECT * FROM a WHERE EXISTS (SELECT 1 FROM a AS p, b JOIN d ON d.x = a.x)`, "1")
	h.expectRows(`SELECT * FROM a, b JOIN LATERAL (SELECT a.x + b.x AS s) l ON true`, "1|1|2")
	// A merged column, as of the join: x is a's in the ON, c's in SELECT *.
	h.expectRows(`SELECT * FROM a JOIN e ON x = 1 NATURAL RIGHT JOIN c`, "1|5")
	// A recursive CTE in the ON clause reads the enclosing query's y, not
	// e2's.
	h.expectRows(`SELECT * FROM d WHERE EXISTS (SELECT 1 FROM e AS e2, b JOIN c ON EXISTS (
		WITH RECURSIVE r(n) AS (SELECT 1 UNION ALL SELECT n + y FROM r WHERE n < 30) SELECT 1 FROM r WHERE n = 11)) ORDER BY x`,
		"1|10")
	// A correlated subquery in ON reads c.x, which nothing else does, and
	// is evaluated once c is joined.
	h.expectRows(`SELECT a.x FROM a, b JOIN c ON EXISTS (SELECT 1 FROM d WHERE d.y = c.x * 10)`, "1")
	h.expectRows(`SELECT a.x FROM a JOIN b ON true JOIN c ON EXISTS (SELECT 1 FROM d WHERE d.y = c.x * 10)`, "1")

	// USING and NATURAL after a comma. SELECT * lists each FROM-list
	// item's columns in turn.
	h.expectRows(`SELECT a.x, b.x, c.x FROM a, b JOIN c USING (x)`, "1|1|1")
	h.expectRows(`SELECT * FROM d, b NATURAL JOIN c ORDER BY d.x`, "1|10|1", "2|20|1")
	h.expectRows(`SELECT * FROM a, e NATURAL JOIN c`, "1|5|1")
	h.expectRows(`SELECT * FROM a NATURAL JOIN b, d NATURAL JOIN c`, "1|1|10")
	h.expectRows(`SELECT c.x, d.y FROM b NATURAL RIGHT JOIN c JOIN d USING (x)`, "1|10")

	// A RIGHT or FULL join after a comma keeps the rows of the items
	// before it: they are joined to its result, not NULL-extended by it.
	h.expectRows(`SELECT * FROM a, b RIGHT JOIN d ON d.x = b.x ORDER BY d.x`, "1|1|1|10", "1|NULL|2|20")
	h.expectRows(`SELECT * FROM a, b FULL JOIN d ON d.x = b.x ORDER BY d.x`, "1|1|1|10", "1|NULL|2|20")
	h.expectRows(`SELECT * FROM a CROSS JOIN b RIGHT JOIN d ON d.x = b.x ORDER BY d.x`, "1|1|1|10", "NULL|NULL|2|20")
	h.expectRows(`SELECT * FROM a, b NATURAL RIGHT JOIN d ORDER BY d.x`, "1|1|10", "1|2|20")
	h.expectRows(`SELECT * FROM e, b NATURAL FULL JOIN d ORDER BY x`, "5|1|10", "5|2|20")
	h.expectRows(`SELECT * FROM f, b RIGHT JOIN d ON d.x = b.x`)
	h.expectRows(`SELECT * FROM f, b FULL JOIN d ON d.x = b.x`)
	h.expectRows(`SELECT * FROM b RIGHT JOIN d ON d.x = b.x, f`)
	h.expectRows(`SELECT * FROM (SELECT 1 AS z WHERE false) z, b RIGHT JOIN d ON d.x = b.x`)
	h.expectRows(`SELECT * FROM a RIGHT JOIN d ON d.x = a.x, b RIGHT JOIN d AS d2 ON d2.x = b.x ORDER BY d.x, d2.x`,
		"1|1|10|1|1|10", "1|1|10|NULL|2|20", "NULL|2|20|1|1|10", "NULL|2|20|NULL|2|20")
	h.expectRows(`SELECT count(*) FROM d, b RIGHT JOIN d AS d2 ON d2.x = b.x, e RIGHT JOIN c ON true`, "4")
	h.expectRows(`SELECT * FROM a CROSS JOIN b, c RIGHT JOIN d ON d.x = c.x ORDER BY d.x`, "1|1|1|1|10", "1|1|NULL|2|20")
	h.expectRows(`SELECT * FROM a, b JOIN c ON c.x = b.x JOIN e ON e.y = 5 RIGHT JOIN d ON d.x = c.x ORDER BY d.x`,
		"1|1|1|5|1|10", "1|NULL|NULL|NULL|2|20")
	h.expectRows(`SELECT * FROM a, b JOIN e ON false RIGHT JOIN d ON true ORDER BY d.x`, "1|NULL|NULL|1|10", "1|NULL|NULL|2|20")
	// WHERE, on the items before the comma, after it, and both.
	h.expectRows(`SELECT * FROM d, b RIGHT JOIN c ON c.x = b.x WHERE d.y = 20`, "2|20|1|1")
	h.expectRows(`SELECT * FROM e, b RIGHT JOIN d ON d.x = b.x WHERE b.x IS NULL`, "5|NULL|2|20")
	h.expectRows(`SELECT * FROM e, b FULL JOIN d ON d.x = b.x WHERE e.y = 5 AND d.y > 5 ORDER BY d.x`, "5|1|1|10", "5|NULL|2|20")
	h.expectRows(`SELECT * FROM d AS d1, b RIGHT JOIN d ON d.x = b.x WHERE d1.y = d.y ORDER BY d.x`,
		"1|10|1|1|10", "2|20|NULL|2|20")
	// Joins after the RIGHT join, including a LATERAL item that reads it.
	h.expectRows(`SELECT * FROM e, b RIGHT JOIN d ON d.x = b.x JOIN c ON c.x = d.x`, "5|1|1|10|1")
	h.expectRows(`SELECT * FROM e, b RIGHT JOIN d ON d.x = b.x JOIN LATERAL (SELECT d.y * 2 AS w) l ON true ORDER BY d.x`,
		"5|1|1|10|20", "5|NULL|2|20|40")
	h.expectRows(`WITH RECURSIVE r(n) AS (SELECT 1 UNION ALL SELECT n + 1 FROM r, b RIGHT JOIN c ON c.x = b.x WHERE n < 3)
		SELECT * FROM r`, "1", "2", "3")

	// In UPDATE … FROM and DELETE … USING.
	h.expectRows(`UPDATE d SET y = d.y + 1 FROM e, b RIGHT JOIN c ON c.x = b.x WHERE d.x = c.x RETURNING d.x, d.y`, "1|11")
	h.expectRows(`DELETE FROM d USING e, b RIGHT JOIN d AS d2 ON d2.x = b.x WHERE d.x = d2.x AND b.x IS NULL RETURNING d.x, d.y`,
		"2|20")
	h.expectRows(`SELECT * FROM d ORDER BY x`, "1|11")
}

// setupSchemas creates the tables of #111: t in the schemas it_sc1 and
// it_sc2 (where (2, 20) is in both), and a view it_sc2.tv of the latter.
func (h *sqlHarness) setupSchemas() {
	h.t.Helper()
	for _, s := range []string{"it_sc1", "it_sc2"} {
		h.exec(`DROP SCHEMA IF EXISTS ` + s + ` CASCADE`)
		h.exec(`CREATE SCHEMA ` + s)
		h.t.Cleanup(func() { h.exec(`DROP SCHEMA IF EXISTS ` + s + ` CASCADE`) })
	}
	h.exec(`CREATE TABLE it_sc1.t (id INTEGER, v INTEGER)`)
	h.exec(`INSERT INTO it_sc1.t VALUES (1, 10), (2, 20)`)
	h.exec(`CREATE TABLE it_sc2.t (id INTEGER, v INTEGER)`)
	h.exec(`INSERT INTO it_sc2.t VALUES (1, 99), (2, 20), (3, 30)`)
	h.exec(`CREATE VIEW it_sc2.tv AS SELECT id, v FROM it_sc2.t`)
}

// Postgres's error for s2.t.col where s1.t is read (the issue expected
// "missing FROM-clause entry"), with its detail.
func invalidEntry(name, entry string) string {
	return `invalid reference to FROM-clause entry for table "` + name + `"; there is an entry for table "` + entry +
		`", but it cannot be referenced from this part of the query`
}

// Postgres's error for a derived table that reads an earlier FROM item
// without LATERAL (#114): invalidEntry with its hint.
func lateralRef(name, entry string) string {
	return invalidEntry(name, entry) + "; to reference that table, you must mark this subquery with LATERAL"
}

// A derived table that reads an earlier FROM item needs LATERAL; Postgres's
// errors say so (#114). The messages are pg16's for the same statements.
func TestSQLLateralScopeErrors(t *testing.T) {
	h := newSQLHarness(t)
	h.setupScope()

	h.expectErrorText(`SELECT * FROM it_sc.t, (SELECT t.v) s`, lateralRef("t", "t"))
	h.expectErrorText(`SELECT * FROM it_sc.t JOIN (SELECT t.v) s ON true`, lateralRef("t", "t"))
	h.expectErrorText(`SELECT * FROM it_sc.t, (SELECT it_sc.t.v) s`, lateralRef("t", "t"))
	h.expectErrorText(`SELECT * FROM it_sc.t, (SELECT * FROM it_sc.e WHERE e.id = t.id) s`, lateralRef("t", "t"))
	h.expectErrorText(`SELECT * FROM it_sc.t, (SELECT * FROM it_sc.e, (SELECT t.v) s1) s`, lateralRef("t", "t"))
	// An unqualified column, of one earlier item or of several.
	h.expectErrorText(`SELECT * FROM it_sc.e, (SELECT k FROM it_sc.t) s`,
		`column "k" does not exist in table "t"; there is a column named "k" in table "e", but it cannot be referenced `+
			`from this part of the query; to reference that column, you must mark this subquery with LATERAL`)
	h.expectErrorText(`SELECT * FROM it_sc.t, it_sc.e, (SELECT v) s`,
		`column "v" does not exist; there are columns named "v", but they are in tables that cannot be referenced `+
			`from this part of the query; try using a table-qualified name`)
	// LATERAL can't be the right side of a RIGHT join: no hint.
	h.expectErrorText(`SELECT * FROM it_sc.t RIGHT JOIN (SELECT t.v) s ON true`, invalidEntry("t", "t"))
	// UPDATE … FROM and DELETE … USING.
	h.expectScopeError(`UPDATE it_sc.t SET v = 0 FROM it_sc.e, (SELECT e.k) s`, lateralRef("e", "e"), true)
	h.expectScopeError(`DELETE FROM it_sc.t USING it_sc.e, (SELECT e.k) s`, lateralRef("e", "e"), true)
	h.expectRows(`SELECT id, v FROM it_sc.t ORDER BY id`, "1|10", "2|20")

	// With LATERAL, it works.
	h.expectRows(`SELECT t.id, s.v FROM it_sc.t, LATERAL (SELECT t.v) s ORDER BY 1`, "1|10", "2|20")
	// An enclosing query's items it can read, as in Postgres (see
	// TestSQLOuterReferencesFromFrom).
	h.expectRows(`SELECT * FROM it_sc.t WHERE EXISTS (SELECT * FROM it_sc.e, (SELECT t.v) s WHERE s.v = e.v) ORDER BY id`,
		"1|10", "2|20")
}

// The issue's queries (#111).
func TestSQLSchemaScopeIssue(t *testing.T) {
	h := newSQLHarness(t)
	h.setupSchemas()
	h.expectScopeError(`select it_sc2.t.v from it_sc1.t`, invalidEntry("t", "t"), false)
	h.expectRows(`select it_sc1.t.v, it_sc2.t.v from it_sc1.t join it_sc2.t on it_sc1.t.id = it_sc2.t.id order by 1`,
		"10|99", "20|20")
	h.expectRows(`select redis.it_sc1.t.v, redis.it_sc2.t.v from it_sc1.t join it_sc2.t on redis.it_sc1.t.id = it_sc2.t.id
		order by 1`, "10|99", "20|20")
	// What doesn't change: t.col and alias.col.
	h.expectRows(`select t.v from it_sc1.t order by 1`, "10", "20")
	h.expectRows(`select x.v from it_sc2.t x where x.id = 3`, "30")
	h.expectRows(`select it_sc1.t.v from it_sc1.t where it_sc1.t.id = 2`, "20")
}

// Two tables t of different schemas in every kind of query.
func TestSQLSchemaScopeForms(t *testing.T) {
	h := newSQLHarness(t)
	h.setupScope()
	h.setupSchemas()

	// Joins.
	h.expectRows(`select it_sc1.t.v, it_sc2.t.v from it_sc1.t left join it_sc2.t on it_sc1.t.id = it_sc2.t.id
		and it_sc2.t.v > 50 order by 1`, "10|99", "20|NULL")
	h.expectRows(`select it_sc1.t.v, it_sc2.t.v from it_sc1.t right join it_sc2.t on it_sc1.t.id = it_sc2.t.id order by 2`,
		"20|20", "NULL|30", "10|99")
	h.expectRows(`select it_sc1.t.v, it_sc2.t.v from it_sc1.t full join it_sc2.t on it_sc1.t.id = it_sc2.t.id
		and it_sc2.t.v < 50 order by 1, 2`, "10|NULL", "20|20", "NULL|30", "NULL|99")
	h.expectRows(`select it_sc1.t.v, it_sc2.t.v from it_sc1.t, it_sc2.t where it_sc1.t.id = it_sc2.t.id order by 1`,
		"10|99", "20|20")
	h.expectRows(`select it_sc2.t.id from it_sc1.t join it_sc2.t on it_sc1.t.id = it_sc2.t.id where it_sc2.t.v > 50`, "1")
	// Three tables t.
	h.expectRows(`select it_sc.t.v + it_sc1.t.v + it_sc2.t.v from it_sc.t join it_sc1.t on it_sc1.t.id = it_sc.t.id
		join it_sc2.t on it_sc2.t.id = it_sc.t.id order by 1`, "60", "119")

	// USING and NATURAL: their conditions read each side's own columns.
	h.expectRows(`select it_sc1.t.v, it_sc2.t.v from it_sc1.t join it_sc2.t using (id) order by 1`, "10|99", "20|20")
	h.expectRows(`select it_sc1.t.id, it_sc2.t.id, it_sc2.t.v from it_sc1.t left join it_sc2.t using (id, v) order by 1`,
		"1|NULL|NULL", "2|2|20")
	h.expectRows(`select * from it_sc1.t natural join it_sc2.t`, "2|20")
	h.expectRows(`select id, v, it_sc1.t.v, it_sc2.t.v from it_sc1.t natural full join it_sc2.t order by 1, 2`,
		"1|10|10|NULL", "1|99|NULL|99", "2|20|20|20", "3|30|NULL|30")

	// Stars.
	h.expectRows(`select it_sc1.t.*, it_sc2.t.* from it_sc1.t join it_sc2.t on it_sc1.t.id = it_sc2.t.id order by 1`,
		"1|10|1|99", "2|20|2|20")
	h.expectRows(`select it_sc2.t.*, redis.it_sc1.t.* from it_sc1.t, it_sc2.t where it_sc1.t.id = it_sc2.t.id order by 1`,
		"1|99|1|10", "2|20|2|20")
	h.expectRows(`select * from it_sc1.t join it_sc2.t on it_sc1.t.id = it_sc2.t.id order by 1`, "1|10|1|99", "2|20|2|20")

	// GROUP BY and ORDER BY.
	h.expectRows(`select it_sc2.t.v, count(*) from it_sc1.t join it_sc2.t on true group by it_sc2.t.v order by 1`,
		"20|2", "30|2", "99|2")
	h.expectRows(`select it_sc2.t.v, count(*) from it_sc1.t join it_sc2.t on true group by rollup (it_sc2.t.v) order by 1`,
		"20|2", "30|2", "99|2", "NULL|6")
	h.expectRows(`select it_sc1.t.id, it_sc2.t.id from it_sc1.t, it_sc2.t order by it_sc2.t.v desc, it_sc1.t.v limit 2`,
		"1|1", "2|1")

	// Subqueries: an inner t hides the outer one, s.t.col reaches past it.
	semi := h.expectWork(`select it_sc1.t.id from it_sc1.t where exists (select 1 from it_sc2.t
		where it_sc2.t.id = it_sc1.t.id) order by 1`, "1", "2")
	if semi.semiJoins != 1 || semi.runs != 0 {
		t.Errorf("correlated EXISTS: %+v, want 1 semi-join and no per-row runs", semi)
	}
	h.expectRows(`select it_sc1.t.id from it_sc1.t where exists (select 1 from it_sc2.t
		where it_sc2.t.id = it_sc1.t.id and it_sc2.t.v > it_sc1.t.v)`, "1")
	h.expectRows(`select it_sc1.t.id from it_sc1.t where exists (select 1 from it_sc2.t
		where t.id = it_sc1.t.id and t.v > 50)`, "1")
	h.expectRows(`select id, (select it_sc2.t.v from it_sc2.t where it_sc2.t.id = it_sc1.t.id) from it_sc1.t order by 1`,
		"1|99", "2|20")
	h.expectRows(`select (select t.v from it_sc2.t where t.id = 3) from it_sc1.t`, "30", "30")
	h.expectRows(`select (select it_sc1.t.v from it_sc2.t where it_sc2.t.id = 3) from it_sc1.t order by 1`, "10", "20")
	h.expectRows(`select id from it_sc1.t where it_sc1.t.v in (select it_sc2.t.v from it_sc2.t)`, "2")
	h.expectRows(`select it_sc1.t.id, l.n from it_sc1.t,
		lateral (select count(*) as n from it_sc2.t where it_sc2.t.v > it_sc1.t.v) l order by 1`, "1|3", "2|2")

	// Derived tables, CTEs and views.
	h.expectRows(`select d.v from (select it_sc2.t.v from it_sc1.t join it_sc2.t using (id)) d order by 1`, "20", "99")
	h.expectRows(`with j as (select it_sc1.t.v as a, it_sc2.t.v as b from it_sc1.t join it_sc2.t using (id))
		select a, b from j order by 1`, "10|99", "20|20")
	h.exec(`CREATE VIEW it_sc1.j AS SELECT it_sc1.t.id, it_sc1.t.v AS v1, it_sc2.t.v AS v2
		FROM it_sc1.t JOIN it_sc2.t ON it_sc1.t.id = it_sc2.t.id`)
	h.expectRows(`select * from it_sc1.j order by id`, "1|10|99", "2|20|20")
	h.expectRows(`select it_sc2.tv.v from it_sc2.tv where it_sc2.tv.id = 3`, "30")
	h.expectRows(`select it_sc1.t.v, it_sc2.tv.v from it_sc1.t join it_sc2.tv on it_sc1.t.id = it_sc2.tv.id order by 1`,
		"10|99", "20|20")
	h.expectRows(`select information_schema.tables.table_name from information_schema.tables
		where table_schema = 'it_sc1' and table_type = 'BASE TABLE'`, "t")

	// pg_temp is the temporary schema; an unqualified t is now the
	// temporary table.
	h.exec(`CREATE TEMP TABLE t (id INTEGER, v INTEGER)`)
	h.exec(`INSERT INTO t VALUES (1, 5)`)
	h.expectRows(`select pg_temp.t.v, it_sc1.t.v from pg_temp.t join it_sc1.t on pg_temp.t.id = it_sc1.t.id`, "5|10")
	h.expectRows(`select pg_temp.t.v from t`, "5")
	h.expectRows(`select pg_temp.t.*, it_sc2.t.* from t join it_sc2.t using (id)`, "1|5|1|99")
	h.expectScopeError(`select public.t.v from pg_temp.t`, invalidEntry("t", "t"), false)
	h.expectScopeError(`select t.v from pg_temp.t, it_sc2.t`, `table reference "t" is ambiguous`, false)
}

// UPDATE … FROM, DELETE … USING, MERGE and RETURNING.
func TestSQLSchemaScopeDML(t *testing.T) {
	h := newSQLHarness(t)
	h.setupSchemas()
	h.exec(`CREATE TABLE it_sc1.w (id INTEGER, v INTEGER)`)
	h.exec(`INSERT INTO it_sc1.w VALUES (1, 10), (2, 20), (3, 30)`)
	h.exec(`CREATE TABLE it_sc2.w (id INTEGER, v INTEGER)`)
	h.exec(`INSERT INTO it_sc2.w VALUES (1, 99), (3, 30)`)
	rows := `SELECT id, v FROM it_sc1.w ORDER BY id`

	h.expectRows(`update it_sc1.w set v = it_sc2.w.v + it_sc1.w.v from it_sc2.w
		where it_sc1.w.id = it_sc2.w.id and it_sc2.w.v = 99 returning it_sc1.w.id, it_sc1.w.v, it_sc2.w.v`, "1|109|99")
	h.expectAffected(`update it_sc1.w set v = it_sc2.t.v from it_sc2.t where it_sc1.w.id = it_sc2.t.id and it_sc2.t.v = 30`, 1)
	h.expectRows(rows, "1|109", "2|20", "3|30")
	h.expectRows(`delete from it_sc1.w using it_sc2.w where it_sc1.w.id = it_sc2.w.id and it_sc2.w.v = 99
		returning it_sc1.w.*, it_sc2.w.v`, "1|109|99")
	h.expectRows(rows, "2|20", "3|30")
	h.expectRows(`update it_sc1.w set v = it_sc1.w.v + 1 where redis.it_sc1.w.id = 2 returning it_sc1.w.v`, "21")
	h.expectAffected(`merge into it_sc1.w using it_sc2.t on it_sc1.w.id = it_sc2.t.id
		when matched then update set v = it_sc2.t.v + it_sc1.w.v`, 2)
	h.expectRows(rows, "2|41", "3|60")
	h.expectRows(`insert into it_sc1.w values (4, 40) returning it_sc1.w.id, w.v`, "4|40")

	// Errors, which change nothing. As in Postgres, a MERGE source can't
	// have the target's name, even from another schema.
	h.expectScopeError(`update it_sc1.w set v = 1 from it_sc1.w`, `table name "w" specified more than once`, true)
	h.expectScopeError(`update it_sc1.w set v = 1 from it_sc2.w w`, `table name "w" specified more than once`, true)
	h.expectScopeError(`update it_sc1.w set v = 1 where it_sc2.w.id = 2`, invalidEntry("w", "w"), true)
	h.expectScopeError(`update it_sc1.w x set v = 1 where it_sc1.w.id = 2`,
		`invalid reference to FROM-clause entry for table "w"; perhaps you meant to reference the table alias "x"`, true)
	h.expectScopeError(`delete from it_sc1.w where it_sc2.w.id = 2`, invalidEntry("w", "w"), true)
	h.expectScopeError(`merge into it_sc1.w using it_sc2.w on it_sc1.w.id = it_sc2.w.id when matched then delete`,
		`name "w" specified more than once; the name is used both as MERGE target table and data source`, true)
	h.expectScopeError(`insert into it_sc1.w values (5, 50) returning it_sc2.w.id`, invalidEntry("w", "w"), true)
	h.expectRows(rows, "2|41", "3|60", "4|40")
}

// CHECK constraints name their table as a query on it does.
func TestSQLSchemaScopeChecks(t *testing.T) {
	h := newSQLHarness(t)
	h.setupSchemas()
	h.exec(`CREATE TABLE it_sc1.c (a INTEGER CHECK (it_sc1.c.a > 0), b INTEGER CHECK (redis.it_sc1.c.b > 0),
		CHECK (c.a < it_sc1.c.b))`)
	addCheck := `ALTER TABLE it_sc1.c ADD CHECK (it_sc1.c.b < 100)`
	if h.isFlex() {
		// Flex mode refuses ALTER TABLE, so it checks the schema-qualified
		// names of ADD CHECK only for that refusal, and ends with it. The
		// table is created again with that CHECK.
		h.exec(`DROP TABLE it_sc1.c`)
		h.exec(`CREATE TABLE it_sc1.c (a INTEGER CHECK (it_sc1.c.a > 0), b INTEGER CHECK (redis.it_sc1.c.b > 0),
			CHECK (c.a < it_sc1.c.b), CHECK (it_sc1.c.b < 100))`)
	} else {
		h.exec(addCheck)
	}
	raw := h.rawClient()
	got := h.storedChecks(raw, "it_sc1", "c")
	want := []string{"c_a_check: a > 0", "c_b_check: b > 0", "c_check: a < b", "c_b_check1: b < 100"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("checks of it_sc1.c\n got: %q\nwant: %q", got, want)
	}
	h.exec(`INSERT INTO it_sc1.c VALUES (1, 2)`)
	h.expectScopeError(`INSERT INTO it_sc1.c VALUES (0, 2)`, `violates check constraint "c_a_check"`, true)
	h.expectScopeError(`INSERT INTO it_sc1.c VALUES (2, 1)`, `violates check constraint "c_check"`, true)
	h.expectScopeError(`INSERT INTO it_sc1.c VALUES (1, 100)`, `violates check constraint "c_b_check1"`, true)

	h.expectScopeError(`ALTER TABLE it_sc1.c ADD CHECK (it_sc2.c.b < 100)`, h.flexRefusalOr("ALTER TABLE", invalidEntry("c", "c")), true)
	h.expectScopeError(`ALTER TABLE it_sc1.c ADD CHECK (public.c.b < 100)`, h.flexRefusalOr("ALTER TABLE", invalidEntry("c", "c")), true)
	h.expectScopeError(`CREATE TABLE it_sc1.c2 (a INTEGER CHECK (it_sc2.c2.a > 0))`, invalidEntry("c2", "c2"), true)
	h.expectScopeError(`CREATE TABLE it_sc1.c3 (a INTEGER CHECK (other.it_sc1.c3.a > 0))`,
		`missing FROM-clause entry for table "c3"`, true)
	h.expectScopeError(`CREATE TABLE it_sc1.c4 (a INTEGER CHECK (a.b.it_sc1.c4.a > 0))`,
		`improper qualified name (too many dotted names): a.b.it_sc1.c4.a`, true)
	h.expectRows(`SELECT a, b FROM it_sc1.c`, "1|2")
	h.skipFlexStatement(addCheck, "ALTER TABLE")
}

// Postgres's errors.
func TestSQLSchemaScopeErrors(t *testing.T) {
	h := newSQLHarness(t)
	h.setupSchemas()

	// A schema-qualified name of an item with an alias, of another schema's
	// table, or of something other than a table or view.
	h.expectScopeError(`select it_sc1.t.v from it_sc1.t x`,
		`invalid reference to FROM-clause entry for table "t"; perhaps you meant to reference the table alias "x"`, false)
	h.expectScopeError(`select it_sc1.t.* from it_sc1.t x`,
		`invalid reference to FROM-clause entry for table "t"; perhaps you meant to reference the table alias "x"`, false)
	h.expectScopeError(`select it_sc2.t.v from it_sc1.t x`, `missing FROM-clause entry for table "t"`, false)
	h.expectScopeError(`select it_sc1.t.v from it_sc1.t t`, invalidEntry("t", "t"), false)
	h.expectScopeError(`select nope.t.v from it_sc1.t`, invalidEntry("t", "t"), false)
	h.expectScopeError(`select it_sc2.t.* from it_sc1.t`, invalidEntry("t", "t"), false)
	h.expectScopeError(`select it_sc1.tv.v from it_sc2.tv`, invalidEntry("tv", "tv"), false)
	h.expectScopeError(`with t as (select 5 as v) select it_sc1.t.v from t`, invalidEntry("t", "t"), false)
	// At any level; the detail names the entry, here an alias hidden by an
	// inner one.
	h.expectScopeError(`select it_sc2.t.v from it_sc1.t where exists (select 1 from it_sc2.t x)`, invalidEntry("t", "t"), false)
	h.expectScopeError(`select (select 1 from it_sc2.t x where it_sc1.t.v = 1) from it_sc1.t x`, invalidEntry("t", "x"), false)
	h.expectScopeError(`select it_sc2.t.v from it_sc1.t, lateral (select it_sc1.t.v from it_sc2.t) l`,
		invalidEntry("t", "t"), false)

	// Two items visible as t.
	h.expectScopeError(`select t.v from it_sc1.t join it_sc2.t on true`, `table reference "t" is ambiguous`, false)
	h.expectScopeError(`select t.* from it_sc1.t, it_sc2.t`, `table reference "t" is ambiguous`, false)
	h.expectScopeError(`select 1 from it_sc1.t join it_sc2.t on t.id = 1`, `table reference "t" is ambiguous`, false)
	h.expectScopeError(`select t.id from it_sc1.t join it_sc2.t using (id)`, `table reference "t" is ambiguous`, false)
	h.expectScopeError(`select v from it_sc1.t join it_sc2.t on true`, `column reference "v" is ambiguous`, false)
	// Columns are named t.col, whichever t they are.
	h.expectScopeError(`select it_sc2.t.v from it_sc1.t join it_sc2.t on true group by grouping sets ((it_sc1.t.v))`,
		`column "t.v" must appear in the GROUP BY clause or be used in an aggregate function`, false)

	// Only tables or views without aliases from different schemas may
	// share a name.
	h.expectScopeError(`select 1 from it_sc1.t, it_sc1.t`, `table name "t" specified more than once`, false)
	h.expectScopeError(`select 1 from it_sc1.t t, it_sc2.t`, `table name "t" specified more than once`, false)
	h.expectScopeError(`with t as (select 1) select 1 from t, it_sc1.t`, `table name "t" specified more than once`, false)
	h.expectScopeError(`select 1 from it_sc1.t, (select 1) t`, `table name "t" specified more than once`, false)

	// Other catalogs, and too many names.
	h.expectScopeError(`select other.it_sc1.t.v from it_sc1.t`, `missing FROM-clause entry for table "t"`, false)
	h.expectScopeError(`select other.it_sc1.t.* from it_sc1.t`, `missing FROM-clause entry for table "t"`, false)
	h.expectScopeError(`select a.b.it_sc1.t.v from it_sc1.t`, `improper qualified name (too many dotted names): a.b.it_sc1.t.v`, false)
	h.expectScopeError(`select a.b.c.d.* from it_sc1.t`, `improper qualified name (too many dotted names): a.b.c.d.*`, false)
}
