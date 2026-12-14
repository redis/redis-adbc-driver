// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// livePrefixOf is a live table's registered key prefix, as SQL reports it.
func livePrefixOf(t *testing.T, h *sqlHarness, schema, table string) string {
	t.Helper()
	rows, _ := h.query("SELECT key_prefix FROM information_schema.tables WHERE table_schema='" + schema + "' AND table_name='" + table + "'")
	if len(rows) != 1 || rows[0] == "" {
		t.Fatalf("key_prefix of %s.%s: %v", schema, table, rows)
	}
	return rows[0]
}

func scanLiveKeys(t *testing.T, h *sqlHarness, raw *goredis.Client, pattern string) []string {
	t.Helper()
	var keys []string
	iter := raw.Scan(h.ctx, 0, pattern, 1000).Iterator()
	for iter.Next(h.ctx) {
		keys = append(keys, iter.Val())
	}
	if err := iter.Err(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func deleteKeys(t *testing.T, h *sqlHarness, raw *goredis.Client, pattern string) {
	t.Helper()
	if keys := scanLiveKeys(t, h, raw, pattern); len(keys) > 0 {
		if err := raw.Del(h.ctx, keys...).Err(); err != nil {
			t.Error(err)
		}
	}
}

// #815: managed writes, including CREATE VIEW, read live tables as sources.
// The live rows are read as they are; the managed target publishes atomically.
func TestLiveManagedWritesReadLiveTables(t *testing.T) {
	h, raw := liveSchemaHarness(t)
	setConnOption(t, h, OptionStringSchemaOwnership, "managed")
	h.exec("CREATE SCHEMA s815")
	t.Cleanup(func() { h.exec("DROP SCHEMA IF EXISTS s815 CASCADE") })
	h.exec("CREATE TABLE redis_live.users815 (name TEXT, age BIGINT)")
	t.Cleanup(func() {
		h.exec("DROP TABLE IF EXISTS redis_live.users815")
		deleteKeys(t, h, raw, "redis_live:users815*")
	})
	h.exec("INSERT INTO redis_live.users815 (name, age) VALUES ('Ada', 37), ('Grace', 38)")
	h.exec("CREATE TABLE s815.m (name TEXT, age BIGINT)")
	h.expectRows("SELECT count(*) FROM redis_live.users815", "2")

	if n := h.exec("CREATE TABLE s815.t AS SELECT name, age FROM redis_live.users815"); n != 2 {
		t.Fatal("CREATE TABLE AS inserted", n)
	}
	h.expectRows("SELECT name, age FROM s815.t ORDER BY name", "Ada|37", "Grace|38")
	h.exec("CREATE VIEW s815.v AS SELECT name, age FROM redis_live.users815")
	h.expectRows("SELECT name FROM s815.v ORDER BY name", "Ada", "Grace")
	h.exec("CREATE TEMPORARY TABLE tmp815 AS SELECT name, age FROM redis_live.users815")
	h.expectRows("SELECT count(*) FROM tmp815", "2")
	if n := h.exec("INSERT INTO s815.m SELECT name, age FROM redis_live.users815"); n != 2 {
		t.Fatal("INSERT … SELECT inserted", n)
	}
	h.expectAffected(`MERGE INTO s815.m t USING redis_live.users815 u ON t.name = u.name
 WHEN NOT MATCHED THEN INSERT (name, age) VALUES (u.name, u.age)`, 0)
	// Flex mode refuses materialized views (#839), over live tables too; the
	// rest of the rebuild runs in both modes.
	flex := h.isFlex()
	if flex {
		checkFlexRefusal(t, "CREATE MATERIALIZED VIEW", h.execErr("CREATE MATERIALIZED VIEW s815.mv AS SELECT count(*) AS n FROM redis_live.users815"), "materialized views")
	} else {
		h.exec("CREATE MATERIALIZED VIEW s815.mv AS SELECT count(*) AS n FROM redis_live.users815")
		h.expectRows("SELECT n FROM s815.mv", "2")
	}
	h.exec("UPDATE s815.m SET age = u.age + 1 FROM redis_live.users815 u WHERE m.name = u.name AND u.name = 'Ada'")
	h.expectRows("SELECT age FROM s815.m WHERE name = 'Ada'", "38")

	// The view reads the live rows as they are; copied tables do not change.
	if err := raw.HSet(h.ctx, livePrefixOf(t, h, "redis_live", "users815")+"direct", "name", "Linus", "age", "50").Err(); err != nil {
		t.Fatal(err)
	}
	h.expectRows("SELECT name FROM s815.v ORDER BY name", "Ada", "Grace", "Linus")
	h.expectRows("SELECT count(*) FROM s815.t", "2")
	h.expectAffected(`MERGE INTO s815.m t USING redis_live.users815 u ON t.name = u.name
 WHEN NOT MATCHED THEN INSERT (name, age) VALUES (u.name, u.age)`, 1)
	h.expectRows("SELECT name FROM s815.m ORDER BY name", "Ada", "Grace", "Linus")
	if !flex {
		h.exec("REFRESH MATERIALIZED VIEW s815.mv")
		h.expectRows("SELECT n FROM s815.mv", "3")
	}

	// Live tables are still never managed DDL targets, and a shared read
	// snapshot still cannot read them, even through a managed view.
	h.expectError("CREATE INDEX ON redis_live.users815 (age)", "live")
	h.expectError("COMMENT ON TABLE redis_live.users815 IS 'x'", "live")
	// A shared read snapshot cannot start while the connection holds
	// temporary objects.
	h.exec("DROP TABLE tmp815")
	opts := h.conn.(adbc.GetSetOptionsWithContext)
	if err := opts.SetOption(h.ctx, OptionStringReadSnapshotAction, "acquire"); err != nil {
		t.Fatal(err)
	}
	h.expectError("SELECT * FROM s815.v", "shared read snapshots")
	if err := opts.SetOption(h.ctx, OptionStringReadSnapshotAction, "release"); err != nil {
		t.Fatal(err)
	}
}

// #816: dbt's create/rename/drop rebuild in a live schema, run twice, leaves
// only the current table's HASHes; views, TRUNCATE and temporary sources work
// or name their actual restriction.
func TestLiveRebuildSequence(t *testing.T) {
	h, raw := liveSchemaHarness(t)
	h.exec("CREATE TABLE redis_live.users816 (name TEXT, age BIGINT)")
	t.Cleanup(func() {
		for _, name := range []string{"users816", "t816", "t816__dbt_tmp", "t816__dbt_backup", "fromtmp816"} {
			h.exec("DROP TABLE IF EXISTS redis_live." + name)
			deleteKeys(t, h, raw, "redis_live:"+name+"*")
		}
	})
	h.exec("INSERT INTO redis_live.users816 (name, age) VALUES ('Ada', 37), ('Grace', 38)")

	var prefixes []string
	for build := 1; build <= 3; build++ {
		if n := h.exec("CREATE TABLE redis_live.t816__dbt_tmp AS SELECT name, age FROM redis_live.users816"); n != 2 {
			t.Fatalf("build %d inserted %d rows", build, n)
		}
		prefixes = append(prefixes, livePrefixOf(t, h, "redis_live", "t816__dbt_tmp"))
		if build > 1 {
			h.exec("ALTER TABLE redis_live.t816 RENAME TO t816__dbt_backup")
		}
		h.exec("ALTER TABLE redis_live.t816__dbt_tmp RENAME TO t816")
		if build > 1 {
			h.exec("TRUNCATE redis_live.t816__dbt_backup")
			h.exec("DROP TABLE redis_live.t816__dbt_backup")
		}
		h.expectRows("SELECT name, age FROM redis_live.t816 ORDER BY name", "Ada|37", "Grace|38")
	}
	if uniq := slices.Compact(slices.Sorted(slices.Values(prefixes))); len(uniq) != len(prefixes) {
		t.Fatal("rebuilds reused a default prefix", prefixes)
	}
	current := livePrefixOf(t, h, "redis_live", "t816")
	if current != prefixes[len(prefixes)-1] {
		t.Fatal("current table prefix", current, prefixes)
	}
	keys := scanLiveKeys(t, h, raw, "redis_live:t816*")
	if len(keys) != 2 {
		t.Fatal("rebuilds left HASHes behind", keys)
	}
	for _, k := range keys {
		if !strings.HasPrefix(k, current) {
			t.Fatal("HASH outside the current table", k)
		}
	}

	// TRUNCATE deletes the row HASHes only: nested-collection and non-HASH
	// keys under the prefix stay, as for DELETE.
	users := livePrefixOf(t, h, "redis_live", "users816")
	if err := raw.HSet(h.ctx, users+"x:nested", "name", "N").Err(); err != nil {
		t.Fatal(err)
	}
	if err := raw.Set(h.ctx, users+"str", "s", 0).Err(); err != nil {
		t.Fatal(err)
	}
	h.exec("TRUNCATE redis_live.users816")
	h.expectRows("SELECT count(*) FROM redis_live.users816", "0")
	if raw.Exists(h.ctx, users+"x:nested", users+"str").Val() != 2 {
		t.Fatal("TRUNCATE deleted keys that are not rows")
	}
	h.exec("TRUNCATE redis_live.users816") // empty: a no-op
	h.expectError("TRUNCATE redis_live.users816, information_schema.tables", "cannot combine")

	// Live writes read temporary (and managed) tables.
	h.exec("CREATE TEMPORARY TABLE tmp816 (name TEXT, age BIGINT)")
	h.exec("INSERT INTO tmp816 VALUES ('Tim', 1), ('Ada', 37)")
	if n := h.exec("INSERT INTO redis_live.users816 (name, age) SELECT name, age FROM tmp816"); n != 2 {
		t.Fatal("live INSERT … SELECT from a temporary table inserted", n)
	}
	h.exec("UPDATE tmp816 SET age = 2 WHERE name = 'Tim'")
	h.expectAffected(`MERGE INTO redis_live.users816 t USING tmp816 s ON t.name = s.name
 WHEN MATCHED THEN UPDATE SET age = s.age WHEN NOT MATCHED THEN INSERT (name, age) VALUES (s.name, s.age)`, 2)
	h.expectRows("SELECT name, age FROM redis_live.users816 ORDER BY name", "Ada|37", "Tim|2")
	h.exec("DELETE FROM redis_live.users816 WHERE name IN (SELECT name FROM tmp816 WHERE age = 2)")
	h.expectRows("SELECT name FROM redis_live.users816", "Ada")
	if n := h.exec("CREATE TABLE redis_live.fromtmp816 AS SELECT name FROM tmp816 ORDER BY name"); n != 2 {
		t.Fatal("live CREATE TABLE AS from a temporary table inserted", n)
	}
	h.expectRows("SELECT name FROM redis_live.fromtmp816 ORDER BY name", "Ada", "Tim")

	// Views cannot be created in a live schema; the error says so.
	h.expectError("CREATE VIEW redis_live.v816 AS SELECT 1 AS one", "holds live tables")
	h.exec("TRUNCATE redis_live.users816")
}

// #816: one live write reads at most liveManagedSourceRows managed and
// temporary rows (lowered to 2 here), counting all of its sources, and fails
// with SQLSTATE 54000 before writing anything beyond that.
func TestLiveManagedSourceRowBound(t *testing.T) {
	h, raw := liveSchemaHarness(t)
	old := liveManagedSourceRows
	liveManagedSourceRows = 2
	t.Cleanup(func() { liveManagedSourceRows = old })
	h.exec("CREATE TABLE redis_live.bound816 (name TEXT)")
	t.Cleanup(func() {
		h.exec("DROP TABLE IF EXISTS redis_live.bound816")
		deleteKeys(t, h, raw, "redis_live:bound816*")
	})
	h.exec("CREATE TEMPORARY TABLE one816 (name TEXT)")
	h.exec("CREATE TEMPORARY TABLE two816 (name TEXT)")
	h.exec("INSERT INTO one816 VALUES ('a'), ('b')")
	h.exec("INSERT INTO two816 VALUES ('c')")
	if n := h.exec("INSERT INTO redis_live.bound816 SELECT name FROM one816"); n != 2 {
		t.Fatal("live INSERT … SELECT at the bound inserted", n)
	}

	sql := "INSERT INTO redis_live.bound816 SELECT o.name FROM one816 o JOIN two816 w ON o.name <> w.name"
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	if err := st.SetSqlQuery(h.ctx, sql); err != nil {
		t.Fatal(err)
	}
	_, err = st.ExecuteUpdate(h.ctx)
	var ae adbc.Error
	if !errors.As(err, &ae) || string(ae.SqlState[:]) != "54000" || !strings.Contains(err.Error(), "at most 2 rows") {
		t.Fatalf("%s: got %v, want SQLSTATE 54000 naming the bound", sql, err)
	}
	h.expectRows("SELECT count(*) FROM redis_live.bound816", "2")
}
