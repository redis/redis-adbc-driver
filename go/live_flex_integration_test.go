// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	goredis "github.com/redis/go-redis/v9"
)

func TestSQLLiveInsertBeyondFlexFunctionLimit(t *testing.T) {
	f := newHashFixture(t, "it:live-wide-insert:")
	h := f.h
	if err := h.setConnOption(OptionStringLiveTables, "true"); err != nil {
		t.Fatal(err)
	}
	const table = "redis_live.it_live_wide_insert"
	h.exec("CREATE TABLE " + table + " (id BIGINT, note VARCHAR NOINDEX) WITH (prefix = " + tagQuote(f.prefix) + ")")
	t.Cleanup(func() { h.exec("DROP TABLE " + table) })
	key := tagQuote(f.prefix + "wide")
	query := "INSERT INTO " + table + " (__key, id, note) VALUES (" + key + ", 1, repeat('x', 26214400))"
	if n := h.exec(query); n != 1 {
		t.Fatalf("INSERT affected %d rows, want 1", n)
	}
	h.expectRows("SELECT id, length(note) FROM "+table+" WHERE __key = "+key, "1|26214400")
}

func TestSQLLiveUpdateBeyondFlexFunctionLimit(t *testing.T) {
	f := newHashFixture(t, "it:live-wide-update:")
	h := f.h
	if err := h.setConnOption(OptionStringLiveTables, "true"); err != nil {
		t.Fatal(err)
	}
	const table = "redis_live.it_live_wide_update"
	h.exec("CREATE TABLE " + table + " (id BIGINT, note VARCHAR NOINDEX) WITH (prefix = " + tagQuote(f.prefix) + ")")
	t.Cleanup(func() { h.exec("DROP TABLE " + table) })
	key := f.prefix + "wide"
	h.exec("INSERT INTO " + table + " (__key, id, note) VALUES (" + tagQuote(key) + ", 1, 'before')")
	if err := f.raw.HSet(h.ctx, key, "unmapped", "keep").Err(); err != nil {
		t.Fatal(err)
	}
	if err := f.raw.Expire(h.ctx, key, time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	h.exec("UPDATE " + table + " SET note = repeat('y', 65011712) WHERE __key = " + tagQuote(key))
	h.expectRows("SELECT id, length(note) FROM "+table+" WHERE __key = "+tagQuote(key), "1|65011712")
	if want := "keep"; f.raw.HGet(h.ctx, key, "unmapped").Val() != want {
		t.Fatal("UPDATE changed an unmapped field")
	}
	if ttl := f.raw.TTL(h.ctx, key).Val(); ttl < 59*time.Minute || ttl > time.Hour {
		t.Fatalf("UPDATE changed the source TTL: %s", ttl)
	}
}

type liveWideWriteWatchHook struct {
	snapshotHook
	beforeWrite func(key string) error
}

func (h *liveWideWriteWatchHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		for _, cmd := range cmds {
			if cmd.Name() == "hset" && h.beforeWrite != nil {
				if err := h.beforeWrite(cmd.Args()[1].(string)); err != nil {
					return err
				}
			}
		}
		return next(ctx, cmds)
	}
}

func TestLiveWideWriteWatchConflict(t *testing.T) {
	f := newHashFixture(t, "it:live-wide-race:")
	h := f.h
	if err := h.setConnOption(OptionStringLiveTables, "true"); err != nil {
		t.Fatal(err)
	}
	const name = "it_live_wide_race"
	const table = "redis_live." + name
	h.exec("CREATE TABLE " + table + " (id BIGINT) WITH (prefix = " + tagQuote(f.prefix) + ")")
	t.Cleanup(func() { h.exec("DROP TABLE " + table) })
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	s := st.(*statementImpl).conn.store
	meta, err := s.liveTable(h.ctx, liveRef{schema: liveSchema}, name)
	if err != nil {
		t.Fatal(err)
	}
	hook := &liveWideWriteWatchHook{}
	addTestHook(s.client, hook)
	t.Cleanup(func() { hook.beforeWrite = nil })
	for _, insert := range []bool{true, false} {
		key := f.prefix + "update"
		if insert {
			key = f.prefix + "insert"
		} else if err := f.raw.HSet(h.ctx, key, "id", "0").Err(); err != nil {
			t.Fatal(err)
		}
		hook.beforeWrite = func(key string) error {
			hook.beforeWrite = nil
			return f.raw.HSet(h.ctx, key, "id", "2").Err()
		}
		if err := s.writeLiveWideHash(h.ctx, meta, key, []any{"id", "1"}, insert); sqlState(err) != "40001" {
			t.Fatalf("watched write for insert=%v returned %v, want SQLSTATE 40001", insert, err)
		}
		if got := f.raw.HGet(h.ctx, key, "id").Val(); got != "2" {
			t.Fatalf("watched write for insert=%v left id=%s, want the concurrent value 2", insert, got)
		}
	}
}

func TestSQLLiveTagUTF8Boundary(t *testing.T) {
	f := newHashFixture(t, "it:live-tag-utf8:")
	h := f.h
	if err := h.conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringLiveTables, "true"); err != nil {
		t.Fatal(err)
	}
	const table = "redis_live.it_live_tag_utf8"
	h.exec("CREATE TABLE " + table + " (id BIGINT, label VARCHAR) WITH (prefix = " + tagQuote(f.prefix) + ")")
	t.Cleanup(func() { h.exec("DROP TABLE " + table) })
	value := strings.Repeat("w", maxTagBytes-1) + "é"
	key := f.prefix + "boundary"
	h.exec("INSERT INTO " + table + " (__key, id, label) VALUES (" + tagQuote(key) + ", 1, " + tagQuote(value) + ")")
	h.expectRows("SELECT id FROM "+table+" WHERE label = "+tagQuote(value), "1")
	h.expectRows("SELECT label FROM "+table+" WHERE __key = "+tagQuote(key), value)
	h.expectRows("SELECT count(*) FROM "+table, "1")
	parts := planLiveHashPartitions(t, f, "SELECT CAST(__key AS BYTEA), id, label FROM "+table+" WHERE label = "+tagQuote(value), 1, "")
	rows, err := readLiveHashPart(h.ctx, liveHashWorker(t, f), parts.PartitionIDs[0])
	if err != nil || !slices.Equal(rows, []string{key + "|1|" + value}) {
		t.Fatalf("partition rows %q, err %v", rows, err)
	}

	// An unrelated indexing failure must still surface even if a TAG fails
	// most recently.
	f.hset(f.prefix+"bad-number", "id", "invalid")
	f.hset(f.prefix+"another-tag", "id", "2", "label", value)
	h.expectError("SELECT id FROM "+table, "indexing failures")
}

// Live HASH tables run in Flex mode (Flex v2 with Search on disk). Their
// driver-owned index is plain: Search on Flex refuses SORTABLE and
// PAYLOAD_FIELD, and Flex-mode TAGs omit INDEXEMPTY. Reads keep every row when
// Search on Flex INKEYS misses a HASH over 8 MiB (#796), so live SQL INSERT and
// Arrow append may write one. SQL INSERT also has a separate native path for
// rows above Flex's 24 MiB Redis Function budget. A default-mode connection refuses
// the plain index, and the same test passes in default mode on RAM. Run it with
// REDIS_URI on a Flex database (make test-flex-uri) and on RAM.
func TestLiveFlexMode(t *testing.T) {
	f := newHashFixture(t, "it:liveflex:")
	h := f.h
	flex := h.isFlex()
	f.hset(f.prefix+"ada", "name", "Ada", "age", "37", "note", "")
	f.hset(f.prefix+"bob", "name", "Bob", "age", "40")
	nulKey := f.prefix + string([]byte{'n', 0, 'k'})
	if !strings.ContainsRune(nulKey, 0) {
		t.Fatal("the binary key fixture has no NUL byte")
	}
	f.hset(nulKey, "name", "Nul", "age", "50")
	f.hset(f.prefix+"ada:prefs", "theme", "dark") // a nested collection, never a row
	const table = "it_live_flex"
	r, err := RegisterLiveHashes(h.ctx, f.opts, HashAdoptOptions{Prefix: f.prefix, Table: table, Types: map[string]string{"age": "BIGINT"}, Apply: true})
	if err != nil {
		t.Fatalf("live registration (flex %v): %v", flex, err)
	}
	if !r.Applied {
		t.Fatal("live registration not applied")
	}
	t.Cleanup(func() {
		if err := UnregisterLiveHashes(h.ctx, f.opts, table); err != nil && !isStatus(err, adbc.StatusNotFound) {
			t.Error(err)
		}
	})

	// The registration records the index mode, and the index has its attributes.
	raw, err := f.raw.HGet(h.ctx, liveRegistry, table).Result()
	if err != nil {
		t.Fatal(err)
	}
	var record liveRecord
	if err := json.Unmarshal([]byte(raw), &record); err != nil || record.Meta == nil {
		t.Fatalf("live record %q: %v", raw, err)
	}
	if record.Meta.PlainIndex != flex {
		t.Fatalf("live registration plain index %v in flex mode %v", record.Meta.PlainIndex, flex)
	}
	reply, err := f.raw.Do(h.ctx, "FT.INFO", r.Index).Result()
	if err != nil {
		t.Fatal(err)
	}
	info := indexInfoOf(reply)
	sortable := false
	for _, a := range info.attrs {
		if flex && (slices.Contains(a.options, "SORTABLE") || slices.Contains(a.options, "INDEXEMPTY") || slices.Contains(a.options, "UNF")) {
			t.Fatalf("Flex live index attribute %s has options %v", a.identifier, a.options)
		}
		sortable = sortable || slices.Contains(a.options, "SORTABLE")
	}
	if !flex && !sortable {
		t.Fatalf("default-mode live index lost its SORTABLE attributes: %+v", info.attrs)
	}
	if len(info.attrs) != 4 { // __rowid, name, age, note: no TAG key mirrors
		t.Fatalf("live index attributes %+v", info.attrs)
	}

	if err := h.conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringLiveTables, "true"); err != nil {
		t.Fatalf("live_tables (flex %v): %v", flex, err)
	}
	q := "redis_live." + table
	check := func() {
		t.Helper()
		h.expectRows("SELECT name FROM "+q+" WHERE age >= 40 AND age < 90 ORDER BY age", "Bob", "Nul")
		h.expectRows("SELECT name FROM "+q+" WHERE name = 'Ada'", "Ada")
		h.expectRows("SELECT name FROM "+q+" WHERE name IN ('Bob', 'Nul') ORDER BY name", "Bob", "Nul")
		// No INDEXEMPTY on Flex: the empty value is checked on the HASH.
		h.expectRows("SELECT name FROM "+q+" WHERE note = ''", "Ada")
		// Search on Flex refuses TAG prefix queries; the prefix is checked on rows.
		h.expectRows("SELECT name FROM "+q+" WHERE name LIKE 'Bo%'", "Bob")
		h.expectRows("SELECT __key FROM "+q+" WHERE age = 50", nulKey)
		h.expectRows("SELECT name FROM "+q+" WHERE __key = '"+f.prefix+"bob'", "Bob")
	}
	check()
	h.expectRows("SELECT count(*) FROM "+q, "3")
	h.expectRows("SELECT name FROM "+q+" WHERE note IS NULL ORDER BY name", "Bob", "Nul")

	// Writes go to the original HASHes, as in default mode.
	h.exec("INSERT INTO " + q + " (__key, name, age) VALUES ('" + f.prefix + "cy', 'Cy', 60)")
	h.exec("UPDATE " + q + " SET age = 61 WHERE name = 'Cy'")
	if got := f.raw.HGet(h.ctx, f.prefix+"cy", "age").Val(); got != "61" {
		t.Fatalf("Redis sees age %q", got)
	}
	h.expectRows("SELECT name, age FROM "+q+" WHERE age > 60", "Cy|61")
	h.exec("DELETE FROM " + q + " WHERE name = 'Cy'")
	if f.raw.Exists(h.ctx, f.prefix+"cy").Val() != 0 {
		t.Fatal("DELETE kept the source HASH")
	}

	// A HASH over 8 MiB: Search on Flex INKEYS can miss it. Filtered reads still
	// return it, and its predicate is still checked.
	big := f.prefix + "big"
	if err := f.raw.HSet(h.ctx, big, "name", "Big", "age", "99", "blob", strings.Repeat("x", 9<<20)).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.raw.Del(h.ctx, big) })
	matched, err := f.raw.Do(h.ctx, "FT.SEARCH", r.Index, "*", "INKEYS", 1, big, "LIMIT", 0, 0, "DIALECT", 2).Result()
	if err != nil {
		t.Fatal(err)
	}
	if n, err := parseSearchCount(matched); err != nil {
		t.Fatal(err)
	} else if n == 0 {
		if !flex {
			t.Fatal("RAM INKEYS missed the large HASH")
		}
		t.Log("Search on Flex INKEYS misses the 9 MiB HASH (#796)")
	}
	h.expectRows("SELECT name FROM "+q+" WHERE age >= 90", "Big")
	h.expectRows("SELECT name FROM "+q+" WHERE name = 'Big'", "Big")
	check()
	h.expectRows("SELECT count(*) FROM "+q, "4")

	// SQL INSERT may write such a HASH too: unlike an unmanaged INSERT, a live
	// one has no 8 MiB bound in Flex mode, since live reads still return it.
	// Flex SQL INSERT preflights the native row packet limit too.
	huge := f.prefix + "huge"
	t.Cleanup(func() { f.raw.Del(h.ctx, huge) })
	h.exec("INSERT INTO " + q + " (__key, name, age, note) VALUES ('" + huge + "', 'Huge', 98, '" + strings.Repeat("y", 9<<20) + "')")
	h.expectRows("SELECT name FROM "+q+" WHERE age = 98", "Huge")
	h.expectRows("SELECT count(*) FROM "+q, "5")
	h.exec("DELETE FROM " + q + " WHERE name = 'Huge'")
	if f.raw.Exists(h.ctx, huge).Val() != 0 {
		t.Fatal("DELETE kept the 9 MiB HASH")
	}
	if flex {
		h.expectError("INSERT INTO "+q+" (__key, name, note) VALUES ('"+f.prefix+"first', 'First', 'x'), ('"+huge+"', 'Over', repeat('z', 67108864))", "live INSERT row exceeds 64 MiB")
		if f.raw.Exists(h.ctx, f.prefix+"first", huge).Val() != 0 {
			t.Fatal("the refused INSERT wrote a HASH")
		}
	}
	// Live Arrow append shares unmanaged INSERT's writer, without its 8 MiB bound.
	wide := f.prefix + "wide"
	t.Cleanup(func() { f.raw.Del(h.ctx, wide) })
	st := liveArrowStatement(t, f, table, adbc.OptionValueIngestModeAppend)
	bindLiveArrow(t, f, st, liveArrowRecord(t, []arrow.Field{{Name: keyField, Type: arrow.BinaryTypes.String}, {Name: "name", Type: arrow.BinaryTypes.String}, {Name: "note", Type: arrow.BinaryTypes.String}},
		[]any{wide, "Wide", strings.Repeat("w", 9<<20)}))
	if n, err := st.ExecuteUpdate(h.ctx); err != nil || n != 1 {
		t.Fatalf("9 MiB live Arrow append rows=%d err=%v", n, err)
	}
	h.expectRows("SELECT name FROM "+q+" WHERE name = 'Wide'", "Wide")
	f.raw.Del(h.ctx, wide)

	// SQL-created live tables get the same plain index.
	h.exec("CREATE TABLE redis_live.it_live_flex_sql (name TEXT, n BIGINT, bio TEXT NOINDEX)")
	t.Cleanup(func() {
		_ = h.execErr("TRUNCATE redis_live.it_live_flex_sql")
		_ = h.execErr("DROP TABLE IF EXISTS redis_live.it_live_flex_sql")
	})
	h.exec("INSERT INTO redis_live.it_live_flex_sql (name, n, bio) VALUES ('a', 1, 'x'), ('b', 2, ''), ('c', 3, NULL)")
	h.expectRows("SELECT name FROM redis_live.it_live_flex_sql WHERE n >= 2 ORDER BY n", "b", "c")
	h.expectRows("SELECT name FROM redis_live.it_live_flex_sql WHERE bio = ''", "b")
	h.exec("TRUNCATE redis_live.it_live_flex_sql")
	h.exec("DROP TABLE redis_live.it_live_flex_sql")

	if flex {
		// A default-mode connection refuses the plain index, as it refuses
		// managed tables created in Flex mode.
		d := newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "false", OptionStringLiveTables: "true"})
		d.expectError("SELECT name FROM "+q, "was created in Flex mode: plain-index tables require adbc.redis.flex=true")
	}
}
