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

// Integration tests for ALTER TABLE with several actions (issue #91).

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// indexAttrs lists the attributes of a table's search index, in order,
// without Flex TAG key mirrors (keyTagAttr).
func (h *sqlHarness) indexAttrs(raw goredis.UniversalClient, schema, table string) string {
	h.t.Helper()
	st, ctx, pin := h.inspectionSnapshot(raw)
	defer pin.release()
	meta, err := st.getTable(ctx, schema, table)
	if err != nil {
		h.t.Fatal(err)
	}
	reply, err := st.searchDo(ctx, meta.index(), "FT.INFO", meta.index()).Result()
	if err != nil {
		h.t.Fatal(err)
	}
	var names []string
	for _, attr := range indexInfoOf(reply).attrs {
		if strings.HasPrefix(attr.name, keyTagPrefix) {
			continue // a Flex index's TAG key mirror of an integer column it lists
		}
		names = append(names, attr.identifier)
	}
	return strings.Join(names, " ")
}

// rawMeta returns a table's metadata as stored.
func (h *sqlHarness) rawMeta(raw goredis.UniversalClient, schema, table string) string {
	h.t.Helper()
	return h.storedTableJSON(raw, schema, table)
}

// dbt-core's alter_relation_add_remove_columns, as on_schema_change and
// snapshots run it: every added and removed column in one ALTER TABLE.
func TestSQLAlterMultiDbt(t *testing.T) {
	h := newSQLHarness(t)
	h.exec(`CREATE SCHEMA IF NOT EXISTS it_am_s`)
	h.dropTables("it_am_s.osc")
	raw := h.rawClient()
	h.exec(`CREATE TABLE it_am_s.osc (id integer, g varchar)`)
	h.exec(`INSERT INTO it_am_s.osc VALUES (1, 'a'), (2, 'b')`)

	// Two added columns (append_new_columns), dbt's exact SQL.
	h.execOrSkipFlex(`alter table it_am_s.osc add column "extra" character varying(256), add column "extra2" BIGINT`, "ALTER TABLE")
	h.expectRows(`SELECT column_name, driver_data_type FROM information_schema.columns
		WHERE table_schema = 'it_am_s' AND table_name = 'osc' ORDER BY ordinal_position`,
		"id|INTEGER", "g|VARCHAR", "extra|VARCHAR(256)", "extra2|BIGINT")
	h.expectRows(`SELECT id, g, extra, extra2 FROM it_am_s.osc ORDER BY id`, "1|a|NULL|NULL", "2|b|NULL|NULL")
	if got := h.indexAttrs(raw, "it_am_s", "osc"); got != "__rowid "+snapshotDeletedField+" id g extra extra2" {
		t.Errorf("index attributes: %q", got)
	}
	h.exec(`INSERT INTO it_am_s.osc VALUES (3, 'c', 'x', 30)`)
	h.expectErrorText(`INSERT INTO it_am_s.osc VALUES (4, 'd', REPEAT('x', 257), 40)`, `value too long for type character varying(256)`)
	h.expectRows(`SELECT id FROM it_am_s.osc WHERE extra = 'x' AND extra2 = 30`, "3")

	// One added and one removed (sync_all_columns).
	h.exec(`alter table it_am_s.osc add column "extra3" integer, drop column "g"`)
	h.expectColumns(`SELECT * FROM it_am_s.osc ORDER BY id`, "id|extra|extra2|extra3",
		"1|NULL|NULL|NULL", "2|NULL|NULL|NULL", "3|x|30|NULL")
	waitFor(t, "dropped column cleanup", func() bool { return h.rowFields(raw, "it_am_s", "osc")["g"] == 0 })
	h.exec(`UPDATE it_am_s.osc SET extra3 = id * 10`)
	h.expectRows(`SELECT id FROM it_am_s.osc WHERE extra3 >= 20 ORDER BY id`, "2", "3")

	// Two removed.
	h.exec(`alter table it_am_s.osc drop column "extra", drop column "extra2"`)
	h.expectColumns(`SELECT * FROM it_am_s.osc ORDER BY id`, "id|extra3", "1|10", "2|20", "3|30")
	waitFor(t, "dropped columns cleanup", func() bool {
		f := h.rowFields(raw, "it_am_s", "osc")
		return f["extra"] == 0 && f["extra2"] == 0
	})
	meta := h.inspectTable(raw, "it_am_s", "osc")
	if !slices.Equal(meta.RetiredFields, []string{"g", "extra", "extra2"}) {
		t.Errorf("retired fields: %q", meta.RetiredFields)
	}
}

// Actions apply in Postgres's order (drops, then added columns, then SET
// NOT NULL, then defaults and CHECKs), each seeing what the ones before it
// did, with constraints and defaults.
func TestSQLAlterMultiMixed(t *testing.T) {
	h := newSQLHarness(t)
	h.dropTables("it_am_mix", "it_am_one")
	raw := h.rawClient()
	h.exec(`CREATE TABLE it_am_mix (id integer, v integer)`)
	h.exec(`INSERT INTO it_am_mix VALUES (1, 10), (2, NULL)`)

	// A column, then a CHECK on it, which the rows pass with its default.
	h.execOrSkipFlex(`ALTER TABLE it_am_mix ADD COLUMN w integer DEFAULT 5, ADD CONSTRAINT w_pos CHECK (w > 0)`, "ALTER TABLE")
	h.expectRows(`SELECT id, v, w FROM it_am_mix ORDER BY id`, "1|10|5", "2|NULL|5")
	h.expectChecks(raw, "it_am_mix", "w_pos: w > 0")

	// Two unnamed CHECKs, named as Postgres names them; a column with its
	// own CHECK, which Postgres adds before the ADD CONSTRAINTs; a new
	// default; and a constraint dropped.
	h.exec(`ALTER TABLE it_am_mix ADD CHECK (v > 0), ADD CHECK (v < 100),
		ADD COLUMN x integer CHECK (x IS NULL OR x > id), ALTER COLUMN v SET DEFAULT 7, DROP CONSTRAINT w_pos`)
	h.expectChecks(raw, "it_am_mix", "it_am_mix_check: x IS NULL OR x > id", "it_am_mix_v_check: v > 0", "it_am_mix_v_check1: v < 100")
	h.exec(`INSERT INTO it_am_mix (id) VALUES (3)`)
	h.expectRows(`SELECT id, v, w, x FROM it_am_mix ORDER BY id`, "1|10|5|NULL", "2|NULL|5|NULL", "3|7|5|NULL")
	h.exec(`INSERT INTO it_am_mix (id, w) VALUES (4, 0)`) // w_pos is gone
	h.expectErrorText(`INSERT INTO it_am_mix (id, x) VALUES (5, 1)`,
		`new row for relation "it_am_mix" violates check constraint "it_am_mix_check"`)
	h.exec(`DELETE FROM it_am_mix WHERE id = 4`)

	// A default set on a column the statement adds, also written before
	// it: existing rows read NULL, new rows the default. A default dropped
	// later from a column added with one: existing rows keep it as their
	// missing value.
	h.exec(`ALTER TABLE it_am_mix ALTER COLUMN y SET DEFAULT 3, ADD COLUMN y integer, ADD COLUMN z integer DEFAULT 9`)
	h.exec(`ALTER TABLE it_am_mix ALTER COLUMN z DROP DEFAULT`)
	h.exec(`INSERT INTO it_am_mix (id) VALUES (6)`)
	h.expectRows(`SELECT id, y, z FROM it_am_mix ORDER BY id`, "1|NULL|9", "2|NULL|9", "3|NULL|9", "6|3|NULL")
	if got := h.columnDefs("it_am_mix"); strings.Join(got, " ") != "id= v=7 w=5 x= y=3 z=" {
		t.Errorf("defaults: %q", got)
	}

	// Dropping a column and adding one with its name: the new column is
	// NULL for every row, and the old one's CHECK goes with it.
	h.exec(`UPDATE it_am_mix SET x = id + 1`)
	h.exec(`ALTER TABLE it_am_mix DROP COLUMN x, ADD COLUMN x varchar`)
	h.expectRows(`SELECT id, x FROM it_am_mix ORDER BY id`, "1|NULL", "2|NULL", "3|NULL", "6|NULL")
	h.expectChecks(raw, "it_am_mix", "it_am_mix_v_check: v > 0", "it_am_mix_v_check1: v < 100")
	// A CHECK on a column added later in the list, which the rows pass
	// with its default.
	h.exec(`ALTER TABLE it_am_mix ADD CONSTRAINT later_pos CHECK (later > 0), ADD COLUMN later integer DEFAULT 1`)
	h.expectChecks(raw, "it_am_mix", "it_am_mix_v_check: v > 0", "it_am_mix_v_check1: v < 100", "later_pos: later > 0")
	h.expectErrorText(`INSERT INTO it_am_mix (id, later) VALUES (7, 0)`,
		`new row for relation "it_am_mix" violates check constraint "later_pos"`)
	h.exec(`ALTER TABLE it_am_mix DROP COLUMN later`)
	if f := h.tableColumn(raw, "it_am_mix", "x").field(); f != "x_2" {
		t.Errorf("field of the new x: %q", f)
	}
	h.exec(`UPDATE it_am_mix SET x = 'new' WHERE id = 1`)
	h.expectRows(`SELECT id FROM it_am_mix WHERE x = 'new'`, "1")

	// A CHAR(n) default, padded for the existing rows, with a CHECK on it.
	h.exec(`ALTER TABLE it_am_mix ADD COLUMN code char(4) DEFAULT 'ab', ADD CONSTRAINT code_len CHECK (LENGTH(code) = 2)`)
	h.expectRows(`SELECT id, code, LENGTH(code) FROM it_am_mix WHERE code = 'ab' ORDER BY id`,
		"1|ab  |2", "2|ab  |2", "3|ab  |2", "6|ab  |2")
	h.exec(`ALTER TABLE it_am_mix DROP COLUMN code`)

	// IF [NOT] EXISTS skip their action, and PRIMARY KEY / UNIQUE are
	// accepted and ignored, in a list as alone.
	h.exec(`ALTER TABLE it_am_mix ADD COLUMN IF NOT EXISTS w integer, DROP COLUMN IF EXISTS nope,
		ADD PRIMARY KEY (id), ADD UNIQUE (v), DROP CONSTRAINT IF EXISTS nope, ADD COLUMN q boolean`)
	h.expectColumns(`SELECT * FROM it_am_mix WHERE id = 1`, "id|v|w|y|z|x|q", "1|10|5|NULL|9|new|NULL")

	// The table's only column dropped and another added: the check for an
	// empty table is on the result.
	h.exec(`CREATE TABLE it_am_one (a integer)`)
	h.exec(`INSERT INTO it_am_one VALUES (1)`)
	h.exec(`ALTER TABLE it_am_one DROP COLUMN a, ADD COLUMN b text`)
	h.expectColumns(`SELECT * FROM it_am_one`, "b", "NULL")
	// Written the other way round, the drop still comes first.
	h.exec(`ALTER TABLE it_am_one ADD COLUMN c integer, DROP COLUMN b`)
	h.expectColumns(`SELECT * FROM it_am_one`, "c", "NULL")
	if got := h.indexAttrs(raw, defaultSchema, "it_am_one"); got != "__rowid "+snapshotDeletedField+" c" {
		t.Errorf("index attributes: %q", got)
	}
	meta := h.inspectTable(raw, defaultSchema, "it_am_one")
	if !slices.Equal(meta.RetiredFields, []string{"a", "b"}) {
		t.Errorf("retired fields: %q", meta.RetiredFields)
	}
	h.expectErrorText(`ALTER TABLE it_am_one DROP COLUMN c`, `cannot drop the only column of table "it_am_one"`)
}

// An action that fails leaves the table as it was: metadata, index, rows.
func TestSQLAlterMultiAtomic(t *testing.T) {
	h := newSQLHarness(t)
	h.dropTables("it_am_atom")
	raw := h.rawClient()
	h.exec(`CREATE TABLE it_am_atom (id integer, v integer, s varchar)`)
	h.exec(`INSERT INTO it_am_atom VALUES (1, 10, 'a'), (2, -5, 'b')`)
	h.execOrSkipFlex(`ALTER TABLE it_am_atom ADD CONSTRAINT id_pos CHECK (id > 0)`, "ALTER TABLE")
	meta, attrs := h.rawMeta(raw, defaultSchema, "it_am_atom"), h.indexAttrs(raw, defaultSchema, "it_am_atom")

	for _, c := range []struct{ sql, want string }{
		// A CHECK the rows fail, after two added columns.
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer, ADD COLUMN n2 varchar, ADD CONSTRAINT v_pos CHECK (v > 0)`,
			`check constraint "v_pos" of relation "it_am_atom" is violated by some row`},
		// A CHECK on an added column's default and a stored column.
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer DEFAULT 0, ADD CHECK (n1 + v > 0)`,
			`check constraint "it_am_atom_check" of relation "it_am_atom" is violated by some row`},
		// A CHECK on the added column alone, which every row fails.
		{`ALTER TABLE it_am_atom DROP COLUMN s, ADD COLUMN n1 integer DEFAULT -1 CHECK (n1 >= 0)`,
			`check constraint "it_am_atom_n1_check" of relation "it_am_atom" is violated by some row`},
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer, DROP COLUMN nope`,
			`column "nope" of relation "it_am_atom" does not exist`},
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer, ADD COLUMN N1 varchar`,
			`column "n1" of relation "it_am_atom" already exists`},
		{`ALTER TABLE it_am_atom DROP COLUMN s, ADD COLUMN n1 integer DEFAULT 'abc'`,
			`column "n1": invalid input syntax for type integer: "abc"`},
		// ADD materializes its default; SET DEFAULT defers value errors.
		// A later CHECK failure still rolls back both actions.
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer, ADD COLUMN n2 varchar(3) DEFAULT 'toolong'`,
			`value too long for type character varying(3)`},
		{`ALTER TABLE it_am_atom ADD COLUMN n2 char(3) DEFAULT 'abc', ALTER COLUMN n2 SET DEFAULT 'abcd', ADD CONSTRAINT n2_default_check CHECK (v > 0)`,
			`check constraint "n2_default_check" of relation "it_am_atom" is violated by some row`},
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer, ALTER COLUMN nope SET DEFAULT 1`,
			`column "nope" of relation "it_am_atom" does not exist`},
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer, ALTER COLUMN nope SET NOT NULL`,
			`column "nope" of relation "it_am_atom" does not exist`},
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer, DROP CONSTRAINT nope`,
			`constraint "nope" of relation "it_am_atom" does not exist`},
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer, ADD CONSTRAINT c CHECK (n1 > 0), ADD CONSTRAINT C CHECK (v > 0)`,
			`constraint "c" for relation "it_am_atom" already exists`},
		{`ALTER TABLE it_am_atom DROP COLUMN id, DROP COLUMN v, DROP COLUMN s`,
			`cannot drop all the columns of table "it_am_atom"`},
		// A NOT NULL column without a default: the rows read NULL.
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer, ADD COLUMN n2 integer NOT NULL`,
			`column "n2" of relation "it_am_atom" contains null values`},
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer, ALTER COLUMN n1 SET NOT NULL`,
			`column "n1" of relation "it_am_atom" contains null values`},
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer, ADD COLUMN n2 float DEFAULT random()`,
			`ADD COLUMN with a volatile DEFAULT is not supported: existing rows would each need their own value`},
		// Postgres's order: the drops come first, so they can't drop what
		// the statement adds or name what it sets, and a CHECK can't read a
		// column dropped anywhere in the list.
		{`ALTER TABLE it_am_atom DROP COLUMN v, ADD CONSTRAINT c CHECK (v > 0)`,
			`column "v" does not exist in table "it_am_atom"`},
		{`ALTER TABLE it_am_atom ADD CONSTRAINT c CHECK (v > 0), DROP COLUMN v`,
			`column "v" does not exist in table "it_am_atom"`},
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer, DROP COLUMN n1`,
			`column "n1" of relation "it_am_atom" does not exist`},
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer DEFAULT 9, ALTER COLUMN n1 DROP DEFAULT`,
			`column "n1" of relation "it_am_atom" does not exist`},
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer NOT NULL DEFAULT 0, ALTER COLUMN n1 DROP NOT NULL`,
			`column "n1" of relation "it_am_atom" does not exist`},
		{`ALTER TABLE it_am_atom ALTER COLUMN v SET NOT NULL, DROP COLUMN v`,
			`column "v" of relation "it_am_atom" does not exist`},
		{`ALTER TABLE it_am_atom ALTER COLUMN s SET DEFAULT 'x', DROP COLUMN s`,
			`column "s" of relation "it_am_atom" does not exist`},
		{`ALTER TABLE it_am_atom ADD CONSTRAINT c CHECK (v > -10), DROP CONSTRAINT c`,
			`constraint "c" of relation "it_am_atom" does not exist`},
		{`ALTER TABLE it_am_atom ADD COLUMN n1 integer CHECK (n1 > 0), DROP CONSTRAINT it_am_atom_n1_check`,
			`constraint "it_am_atom_n1_check" of relation "it_am_atom" does not exist`},
		// The first error in that order is the one reported.
		{`ALTER TABLE it_am_atom ADD COLUMN id integer, DROP COLUMN nope`,
			`column "nope" of relation "it_am_atom" does not exist`},
		{`ALTER TABLE it_am_atom ALTER COLUMN s SET DEFAULT 'x', ALTER COLUMN nope SET NOT NULL`,
			`column "nope" of relation "it_am_atom" does not exist`},
		{`ALTER TABLE it_am_atom ADD CONSTRAINT c CHECK (nope > 0), ALTER COLUMN v SET DEFAULT 'bad'`,
			`column "v": invalid input syntax for type integer: "bad"`},
		{`ALTER TABLE it_am_atom ADD CONSTRAINT c CHECK (nope2 > 0), ADD COLUMN n1 integer CHECK (nope1 > 0)`,
			`column "nope1" does not exist in table "it_am_atom"`},
		// A DROP COLUMN that would drop a CHECK, then a failure.
		{`ALTER TABLE it_am_atom DROP COLUMN id, ADD COLUMN n1 integer, ADD COLUMN n1 integer`,
			`column "n1" of relation "it_am_atom" already exists`},
	} {
		h.expectErrorText(c.sql, c.want)
		if got := h.rawMeta(raw, defaultSchema, "it_am_atom"); got != meta {
			t.Errorf("%s: metadata changed\n got: %s\nwant: %s", c.sql, got, meta)
		}
		if got := h.indexAttrs(raw, defaultSchema, "it_am_atom"); got != attrs {
			t.Errorf("%s: index attributes %q, want %q", c.sql, got, attrs)
		}
		h.expectColumns(`SELECT * FROM it_am_atom ORDER BY id`, "id|v|s", "1|10|a", "2|-5|b")
	}
	if f := h.rowFields(raw, defaultSchema, "it_am_atom"); f["id"] != 2 || f["v"] != 2 || f["s"] != 2 || len(f) != 4 {
		t.Errorf("row fields: %v", f)
	}
	h.expectChecks(raw, "it_am_atom", "id_pos: id > 0")
}

// RENAME takes no list, as in Postgres; a view takes only RENAME TO.
func TestSQLAlterMultiErrors(t *testing.T) {
	h := newSQLHarness(t)
	h.dropViews("it_am_errv")
	h.dropTables("it_am_err")
	h.exec(`CREATE TABLE it_am_err (id integer, v integer)`)
	h.exec(`CREATE VIEW it_am_errv AS SELECT id FROM it_am_err`)
	// Flex mode reports syntax and view errors as default mode does, and
	// refuses the one valid action on the table.
	flexWant := map[string]string{
		`ALTER TABLE it_am_err ADD COLUMN x integer, ALTER COLUMN id TYPE bigint`: "Flex mode does not support ALTER TABLE",
	}
	for _, c := range []struct{ sql, want string }{
		{`ALTER TABLE it_am_err RENAME TO it_am_err2, ADD COLUMN x integer`, `syntax error at or near ","`},
		{`ALTER TABLE it_am_err RENAME COLUMN v TO w, ADD COLUMN x integer`, `syntax error at or near ","`},
		{`ALTER TABLE it_am_err RENAME v TO w, RENAME id TO k`, `syntax error at or near ","`},
		{`ALTER TABLE it_am_err ADD COLUMN x integer, RENAME COLUMN v TO w`, `syntax error at or near "rename"`},
		{`alter table it_am_err add column x integer, rename to it_am_err2`, `syntax error at or near "rename"`},
		{`ALTER TABLE it_am_err ADD COLUMN x integer,`, `syntax error at end of input`},
		{`ALTER TABLE it_am_err ADD COLUMN x integer, VALIDATE CONSTRAINT c`,
			`unsupported ALTER TABLE action near "validate" (supported: RENAME TO, RENAME COLUMN, ADD COLUMN, DROP COLUMN, ALTER COLUMN, ADD CONSTRAINT, DROP CONSTRAINT)`},
		{`ALTER TABLE it_am_err ADD COLUMN x integer, ALTER COLUMN v SET STATISTICS 100`,
			`unsupported ALTER COLUMN action near "set" (supported: [SET DATA] TYPE, SET DEFAULT, DROP DEFAULT, SET NOT NULL, DROP NOT NULL)`},
		{`ALTER TABLE it_am_err ADD COLUMN x integer, ALTER COLUMN id TYPE bigint`,
			`cannot alter type of a column used by a view or rule; rule _RETURN on view it_am_errv depends on column "id"`},
		{`ALTER TABLE it_am_err ADD COLUMN x integer ADD COLUMN y integer`, `syntax error: unexpected "add"`},
		{`ALTER TABLE it_am_errv ADD COLUMN x integer, ADD COLUMN y integer`,
			`"public"."it_am_errv" is a view; ALTER TABLE on a view supports only RENAME TO`},
		{`ALTER TABLE it_am_errv DROP COLUMN id`,
			`"public"."it_am_errv" is a view; ALTER TABLE on a view supports only RENAME TO`},
		{`ALTER VIEW it_am_errv RENAME TO it_am_errv2, ADD COLUMN x integer`, `syntax error at or near ","`},
		{`ALTER VIEW it_am_errv ADD COLUMN x integer, ADD COLUMN y integer`, `ALTER VIEW supports only RENAME TO`},
		{`ALTER VIEW it_am_errv RENAME COLUMN id TO k`, `ALTER VIEW supports only RENAME TO`},
	} {
		if want, ok := flexWant[c.sql]; ok && h.isFlex() {
			c.want = want
		}
		h.expectErrorText(c.sql, c.want)
	}
	h.expectColumns(`SELECT * FROM it_am_err`, "id|v")
	h.expectColumns(`SELECT * FROM it_am_errv`, "id")
	// RENAME alone still works, for the table and the view.
	h.execOrSkipFlex(`ALTER TABLE it_am_err RENAME COLUMN v TO w`, "ALTER TABLE")
	h.exec(`ALTER TABLE it_am_errv RENAME TO it_am_errv2`)
	h.exec(`ALTER VIEW it_am_errv2 RENAME TO it_am_errv`)
	h.expectColumns(`SELECT * FROM it_am_err`, "id|w")
}

// A failed private index build must not leave attributes in the published
// layout or poison later ADD COLUMN operations. The old generation stays pinned.
func TestSQLAlterLeftoverAttribute(t *testing.T) {
	h := newSQLHarness(t)
	h.dropTables("it_am_left")
	h.exec("CREATE TABLE it_am_left (id integer)")
	h.exec("INSERT INTO it_am_left VALUES(1),(2)")
	hook := &managedImportIndexFailure{}
	raw := h.rawClient(hook)
	st, oldCtx, oldPin := h.inspectionSnapshot(raw)
	defer oldPin.release()
	old, err := st.getTable(oldCtx, defaultSchema, "it_am_left")
	if err != nil {
		t.Fatal(err)
	}
	before := h.rawMeta(raw, defaultSchema, "it_am_left")
	h.skipFlexStatement("ALTER TABLE it_am_left ADD COLUMN extra integer, ADD COLUMN more varchar", "ALTER TABLE")
	wctx, pin, work := snapshotStageSQL(t, st, h.ctx, "", "ALTER TABLE it_am_left ADD COLUMN extra integer, ADD COLUMN more varchar")
	private, err := st.getTable(wctx, defaultSchema, "it_am_left")
	if err != nil {
		t.Fatal(err)
	}
	err = st.rebuildSnapshotIndexes(wctx)
	if err == nil || !strings.Contains(err.Error(), "injected late private index failure") || !hook.fired.Load() || hook.creates.Load() != 1 || !strings.HasPrefix(hook.index, snapshotIndexPrefix(snapshotDataID(private.prefix()))) {
		t.Fatalf("private index failure was hidden or replayed: %v creates=%d", err, hook.creates.Load())
	}
	reply, err := raw.Do(h.ctx, "FT.INFO", hook.index).Result()
	if err != nil {
		t.Fatal("late failure did not leave a real private index", err)
	}
	info := indexInfoOf(reply)
	// __rowid, the deletion marker, id, extra and more, and the TAG key
	// mirrors of the integers id and extra (#677).
	if info.keyType != "HASH" || !slices.Equal(info.prefixes, []string{private.prefix()}) || len(info.attrs) != 7 {
		t.Fatal("late index does not belong to staged ALTER output")
	}
	st.abortSnapshot(pin, work)
	pin.release()
	if got := h.rawMeta(raw, defaultSchema, "it_am_left"); got != before {
		t.Fatal("failed private ALTER changed published metadata")
	}
	h.expectColumns("SELECT * FROM it_am_left ORDER BY id", "id", "1", "2")
	if got := h.indexAttrs(raw, defaultSchema, "it_am_left"); got != "__rowid "+snapshotDeletedField+" id" {
		t.Fatalf("failed ALTER changed published index: %q", got)
	}
	h.exec("ALTER TABLE it_am_left ADD COLUMN extra integer")
	h.exec("ALTER TABLE it_am_left ADD COLUMN other varchar, ADD COLUMN more integer")
	for _, col := range []string{"extra", "other", "more"} {
		if f := h.tableColumn(raw, "it_am_left", col).field(); f != col {
			t.Errorf("private leftover contaminated field of %s: %q", col, f)
		}
	}
	if got := h.indexAttrs(raw, defaultSchema, "it_am_left"); got != "__rowid "+snapshotDeletedField+" id extra other more" {
		t.Errorf("index attributes: %q", got)
	}
	h.exec("UPDATE it_am_left SET extra=id+4, other=CASE WHEN id=1 THEN 'o' ELSE 'p' END, more=id+6")
	h.expectRows("SELECT id FROM it_am_left WHERE extra=5 AND other='o' AND more=7", "1")
	h.expectRows("SELECT id,extra FROM it_am_left ORDER BY extra DESC", "2|6", "1|5")
	rows, err := st.fetchSnapshotVisible(oldCtx, old, []string{old.prefix() + "1", old.prefix() + "2"}, nil)
	if err != nil || len(rows) != 2 || rows[0]["id"] != "1" || rows[1]["id"] != "2" || len(rows[0]) != 2 || len(rows[1]) != 2 {
		t.Fatalf("private ALTER changed pinned source: %v %v", rows, err)
	}
	reply, err = st.searchDo(oldCtx, old.index(), "FT.INFO", old.index()).Result()
	// __rowid, the deletion marker, id and id's TAG key mirror (#677).
	if err != nil || len(indexInfoOf(reply).attrs) != 4 {
		t.Fatal("pinned source index changed", err)
	}
	snapshotReapTest(st, h.ctx)
	if err := raw.Do(h.ctx, "FT.INFO", hook.index).Err(); err == nil || !isUnknownIndex(err) {
		t.Fatal("failed private index not reclaimed", err)
	}
	if raw.Exists(h.ctx, private.prefix()+"1", private.prefix()+"2").Val() != 0 {
		t.Fatal("failed private rows not reclaimed")
	}
}

// Competing changes publish whole or return the documented serialization
// conflict. Never replay SQL implicitly to force every attempt to commit.
func TestSQLAlterMultiConcurrent(t *testing.T) {
	h := newSQLHarness(t)
	h.dropTables("it_am_conc")
	h.exec("CREATE TABLE it_am_conc (id integer)")
	h.exec("INSERT INTO it_am_conc VALUES (1), (2)")
	raw := h.rawClient()
	st, oldCtx, pin := h.inspectionSnapshot(raw)
	defer pin.release()
	old, err := st.getTable(oldCtx, defaultSchema, "it_am_conc")
	if err != nil {
		t.Fatal(err)
	}
	h.skipFlexStatement("ALTER TABLE it_am_conc ADD COLUMN a integer", "ALTER TABLE")
	const conns, each = 3, 6
	type outcome struct {
		c, i int
		err  error
	}
	var wg sync.WaitGroup
	results := make(chan outcome, conns*each)
	start := make(chan struct{})
	for c := 0; c < conns; c++ {
		hc := newSQLHarness(t)
		wg.Add(1)
		go func(c int) {
			defer wg.Done()
			<-start
			for i := 0; i < each; i++ {
				sql := fmt.Sprintf("ALTER TABLE it_am_conc ADD COLUMN a%d_%d integer DEFAULT %d, ADD COLUMN b%d_%d varchar, ADD CONSTRAINT c%d_%d CHECK (a%d_%d >= 0)", c, i, i, c, i, c, i, c, i)
				stmt, err := hc.conn.NewStatement(hc.ctx)
				if err == nil {
					err = stmt.SetSqlQuery(hc.ctx, sql)
					if err == nil {
						_, err = stmt.ExecuteUpdate(hc.ctx)
					}
					closeErr := stmt.Close(hc.ctx)
					if err == nil {
						err = closeErr
					}
				}
				results <- outcome{c, i, err}
			}
		}(c)
	}
	close(start)
	wg.Wait()
	close(results)
	meta := h.inspectTable(raw, defaultSchema, "it_am_conc")
	var want []string
	successes, conflicts := 0, 0
	for r := range results {
		a, b, check := fmt.Sprintf("a%d_%d", r.c, r.i), fmt.Sprintf("b%d_%d", r.c, r.i), fmt.Sprintf("c%d_%d", r.c, r.i)
		_, hasA := meta.column(a)
		_, hasB := meta.column(b)
		hasCheck := slices.ContainsFunc(meta.Checks, func(c checkMeta) bool { return c.Name == check })
		if r.err == nil {
			successes++
			if !hasA || !hasB || !hasCheck {
				t.Errorf("successful ALTER partially published: %+v", r)
			}
			want = append(want, fmt.Sprintf("%s|%d", a, r.i), b+"|NULL")
			h.expectRows(fmt.Sprintf("SELECT %s,%s FROM it_am_conc ORDER BY id", a, b), fmt.Sprintf("%d|NULL", r.i), fmt.Sprintf("%d|NULL", r.i))
			h.expectErrorText(fmt.Sprintf("UPDATE it_am_conc SET %s=-1 WHERE id=1", a), fmt.Sprintf("new row for relation %q violates check constraint %q", "it_am_conc", check))
		} else {
			var ae adbc.Error
			if !errors.As(r.err, &ae) || string(ae.SqlState[:]) != "40001" {
				t.Errorf("unexpected concurrent ALTER failure: %v", r.err)
			}
			conflicts++
			if hasA || hasB || hasCheck {
				t.Errorf("rejected ALTER partially published: %+v", r)
			}
		}
	}
	if successes == 0 || successes+conflicts != conns*each {
		t.Fatalf("incomplete outcomes: success=%d conflict=%d", successes, conflicts)
	}
	slices.Sort(want)
	var got []string
	for _, c := range meta.Columns[1:] {
		rows, _ := h.query(fmt.Sprintf("SELECT %s FROM it_am_conc WHERE id=1", c.Name))
		if len(rows) != 1 {
			t.Fatalf("missing row for committed column %s", c.Name)
		}
		got = append(got, c.Name+"|"+rows[0])
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Errorf("columns got=%q want=%q", got, want)
	}
	if len(meta.Checks) != successes {
		t.Errorf("%d checks for %d committed changes", len(meta.Checks), successes)
	}
	if attrs := strings.Fields(h.indexAttrs(raw, defaultSchema, "it_am_conc")); len(attrs) != 3+2*successes {
		t.Errorf("index attributes: %q", attrs)
	}
	rows, err := st.fetchSnapshotVisible(oldCtx, old, []string{old.prefix() + "1", old.prefix() + "2"}, nil)
	if err != nil || len(rows) != 2 || len(rows[0]) != 2 || len(rows[1]) != 2 || rows[0]["id"] != "1" || rows[1]["id"] != "2" {
		t.Fatalf("concurrent ALTER changed pinned source: %v %v", rows, err)
	}
	t.Logf("atomic concurrent ALTER outcomes: %d committed, %d serialization conflicts; no replay", successes, conflicts)
}
