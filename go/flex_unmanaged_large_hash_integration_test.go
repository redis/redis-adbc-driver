// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// A Flex singleton INKEYS lookup can miss indexed HASHes on both sides of
// 8 MiB. The SQL read must still return the rows. Run on Flex and RAM.
func TestFlexUnmanagedLargeHashes(t *testing.T) {
	flex := os.Getenv("REDIS_SNAPSHOT_FLEX") == "true"
	h, raw, _ := newSnapshotHarnessOptions(t, false, false, map[string]string{OptionStringFlex: strconv.FormatBool(flex)})
	// The index exists before the rows, so each HSET (re)indexes its HASH.
	if err := raw.Do(h.ctx, "FT.CREATE", "app_idx", "ON", "HASH", "PREFIX", 1, "app:", "SCHEMA", "n", "NUMERIC").Err(); err != nil {
		t.Fatal(err)
	}
	// One HSET each: 1 KiB, 7 MiB, 8 MiB - 1 KiB, 8 MiB and 9 MiB blobs.
	sizes := []int{1 << 10, 7 << 20, 8<<20 - 1<<10, 8 << 20, 9 << 20}
	for i, size := range sizes {
		if err := raw.HSet(h.ctx, fmt.Sprintf("app:%d", i+1), "n", i+1, "blob", strings.Repeat("x", size)).Err(); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "source indexed", func() bool {
		n, err := (&store{client: raw}).countMatches(h.ctx, "app_idx", "*")
		return err == nil && n == int64(len(sizes))
	})
	options := map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_SNAPSHOT_URI"), OptionStringDefaultSchema: defaultSchema, OptionStringFlex: strconv.FormatBool(flex)}
	if _, err := AdoptHashes(h.ctx, options, HashAdoptOptions{Mode: "unmanaged", Prefix: "app:", Index: "app_idx", Table: "t", Apply: true}); err != nil {
		t.Fatal(err)
	}

	missed := func(key string) bool {
		t.Helper()
		reply, err := raw.Do(h.ctx, "FT.SEARCH", "app_idx", "*", "INKEYS", 1, key, "LIMIT", 0, 0, "TIMEOUT", 0, "DIALECT", 2).Result()
		if err != nil {
			t.Fatal(err)
		}
		n, err := parseSearchCount(reply)
		if err != nil {
			t.Fatal(err)
		}
		return n == 0
	}
	var lost []string
	for i := range sizes {
		if missed(fmt.Sprintf("app:%d", i+1)) {
			lost = append(lost, fmt.Sprintf("app:%d", i+1))
		}
	}
	if !flex && len(lost) > 0 {
		t.Fatalf("RAM INKEYS missed %v", lost)
	}
	t.Logf("Native INKEYS misses: %v", lost)
	h.expectRows("SELECT COUNT(*) FROM t", "5")
	h.expectRows("SELECT n FROM t WHERE n >= 3 ORDER BY n", "3", "4", "5")
	for i := 1; i <= len(sizes); i++ {
		h.expectRows(fmt.Sprintf("SELECT n FROM t WHERE __key = 'app:%d'", i), strconv.Itoa(i))
	}
	h.expectRows("SELECT n FROM t WHERE __key IN ('app:1', 'app:2', 'app:3') ORDER BY n", "1", "2", "3")

	// Flex refuses an INSERT whose HASH would reach 8 MiB before sending it. A
	// row under the limit is written and read back in both modes.
	big := "INSERT INTO t (__key, n, blob) VALUES ('app:6', 6, repeat('x', 9437184))"
	if flex {
		err := h.execErr(big)
		var ae adbc.Error
		if err == nil || !strings.Contains(err.Error(), "unmanaged INSERT row reaches 8 MiB") || !errors.As(err, &ae) || ae.Code != adbc.StatusInvalidArgument {
			t.Fatalf("Flex INSERT of a 9 MiB row: %v", err)
		}
		if raw.Exists(h.ctx, "app:6").Val() != 0 {
			t.Fatal("refused Flex INSERT wrote its HASH")
		}
	} else {
		h.exec(big)
		h.expectRows("SELECT n FROM t WHERE __key = 'app:6'", "6")
	}
	h.exec("INSERT INTO t (__key, n, blob) VALUES ('app:7', 7, repeat('x', 8387584))")
	h.expectRows("SELECT n, length(blob) FROM t WHERE __key = 'app:7'", "7|8387584")

	// Flex refuses an UPDATE that would grow a HASH to 8 MiB or more before
	// writing any row; RAM applies it. app:1 would stay small, but app:3
	// (8 MiB - 1 KiB) would reach 8 MiB.
	h.exec("UPDATE t SET blob = repeat('y', 2048) WHERE __key = 'app:1'")
	grow := "UPDATE t SET blob = blob || repeat('z', 1024) WHERE __key IN ('app:1', 'app:3')"
	if flex {
		err := h.execErr(grow)
		var ae adbc.Error
		if err == nil || !strings.Contains(err.Error(), "unmanaged UPDATE would grow HASH \"app:3\" to 8 MiB") || !errors.As(err, &ae) || ae.Code != adbc.StatusInvalidArgument {
			t.Fatalf("Flex UPDATE growing app:3 to 8 MiB: %v", err)
		}
		for key, want := range map[string]int64{"app:1": 2048, "app:3": 8<<20 - 1<<10} {
			if n := raw.HStrLen(h.ctx, key, "blob").Val(); n != want {
				t.Fatalf("refused Flex UPDATE changed %s: blob is %d bytes, want %d", key, n, want)
			}
		}
	} else {
		h.exec(grow)
		h.expectRows("SELECT length(blob) FROM t WHERE __key IN ('app:1', 'app:3') ORDER BY n", "3072", "8388608")
	}
	// An UPDATE that doesn't grow a HASH over the limit is applied in both
	// modes, and so is one that removes a large field.
	h.exec("UPDATE t SET n = 9 WHERE __key = 'app:5'")
	h.expectRows("SELECT n FROM t WHERE __key = 'app:5'", "9")
	h.exec("UPDATE t SET blob = NULL WHERE __key = 'app:4'")
	h.expectRows("SELECT n, blob IS NULL FROM t WHERE __key = 'app:4'", "4|true")
}

func TestSQLUnmanagedUpdateWideHash(t *testing.T) {
	h, raw, _ := unmanagedIngestFixture(t, false)
	for start := 0; start < 9000; start += 1000 {
		fields := make([]any, 0, 2000)
		for i := start; i < start+1000; i++ {
			fields = append(fields, fmt.Sprintf("field%d", i), "x")
		}
		if err := raw.HSet(h.ctx, "app:seed", fields...).Err(); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.Expire(h.ctx, "app:seed", time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	h.exec("UPDATE live SET extra = 'a longer value' WHERE __key = 'app:seed'")
	h.expectRows("SELECT n, extra FROM live WHERE __key = 'app:seed'", "10|a longer value")
	if fields := raw.HLen(h.ctx, "app:seed").Val(); fields != 9002 {
		t.Fatalf("source HASH contains %d fields, want 9002", fields)
	}
	if ttl := raw.TTL(h.ctx, "app:seed").Val(); ttl < 59*time.Minute || ttl > time.Hour {
		t.Fatalf("source HASH TTL is %s", ttl)
	}
}

func TestSQLUnmanagedPointReadAboveMembershipLimit(t *testing.T) {
	h, raw, _ := newSnapshotHarness(t)
	if err := raw.Do(h.ctx, "FT.CREATE", "app_idx", "ON", "HASH", "PREFIX", 2, "app:", "other:",
		"FILTER", "@n >= 0", "SCHEMA", "n", "NUMERIC").Err(); err != nil {
		t.Fatal(err)
	}
	const indexed = 16384
	const filler = indexed - 2
	for start := 0; start < filler; start += 256 {
		pipe := raw.Pipeline()
		for i := start; i < min(start+256, filler); i++ {
			pipe.HSet(h.ctx, "app:small"+strconv.Itoa(i), "n", i)
		}
		if _, err := pipe.Exec(h.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.HSet(h.ctx, "app:2", "n", 91, "extra", strings.Repeat("x", 9<<20)).Err(); err != nil {
		t.Fatal(err)
	}
	if err := raw.HSet(h.ctx, "other:nested:excluded", "n", -1).Err(); err != nil {
		t.Fatal(err)
	}
	if err := raw.HSet(h.ctx, "other:nested:included", "n", 92).Err(); err != nil {
		t.Fatal(err)
	}
	source := &store{client: raw}
	waitFor(t, "large source index populated", func() bool {
		n, err := source.countMatches(h.ctx, "app_idx", "*")
		return err == nil && n == indexed
	})
	for _, option := range [][2]string{{OptionStringForeignIndexesMode, "unmanaged"}, {OptionStringForeignIndexes, "true"}} {
		if err := h.setConnOption(option[0], option[1]); err != nil {
			t.Fatal(err)
		}
	}
	reply, err := raw.Do(h.ctx, "FT.SEARCH", "app_idx", "*", "INKEYS", 1, "app:2", "LIMIT", 0, 0, "DIALECT", 2).Result()
	if err != nil {
		t.Fatal(err)
	}
	count, err := parseSearchCount(reply)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("native INKEYS count: %d", count)
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE __key = 'app:2'", "91")
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE __key = 'other:nested:included'", "92")
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE __key = 'other:nested:excluded'")
	h.expectRows("SELECT count(*) FROM redis_foreign.app_idx", strconv.Itoa(indexed))
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE __key LIKE 'other:nested:%' ORDER BY n", "92")
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE __key IN ('app:2', 'app:2', 'other:nested:excluded', 'other:nested:included', 'outside:scope', NULL) ORDER BY n", "91", "92")
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE (__key = 'app:2' OR 'other:nested:included' = __key) AND n > 91 ORDER BY n", "92")
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE __key = ANY(ARRAY['app:2', 'app:2', 'other:nested:included', 'other:nested:excluded', NULL]) ORDER BY n", "91", "92")
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE (__key = 'app:2' AND n = 91) OR (__key = 'other:nested:included' AND n > 92) ORDER BY n", "91")
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE (__key = ANY(ARRAY['app:2', 'other:nested:included', 'other:nested:excluded']::TEXT[]) AND n > 91) OR 'app:2' IS NOT DISTINCT FROM __key ORDER BY n", "91", "92")
	h.exec("CREATE TABLE it_flex_wanted (k TEXT)")
	h.exec("INSERT INTO it_flex_wanted VALUES ('app:2'), ('other:nested:included'), ('other:nested:excluded'), (NULL)")
	h.expectRows("SELECT n FROM redis_foreign.app_idx AS a WHERE EXISTS (SELECT 1 FROM it_flex_wanted WHERE k = a.__key) ORDER BY n", "91", "92")
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE __key = 'app:2' OR __key IN (VALUES ('other:nested:included'), ('other:nested:excluded'), (NULL)) ORDER BY n", "91", "92")
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE __key IN (NULL, NULL)")
	if n := h.exec("UPDATE redis_foreign.app_idx SET n = n + 1 WHERE __key IN (VALUES ('app:2'), ('app:2'), ('other:nested:included'), ('other:nested:excluded'), (NULL))"); n != 2 {
		t.Fatalf("UPDATE affected %d rows, want 2", n)
	}
	for key, want := range map[string]string{"app:2": "92", "other:nested:included": "93", "other:nested:excluded": "-1"} {
		if got := raw.HGet(h.ctx, key, "n").Val(); got != want {
			t.Fatalf("UPDATE left %s at %q, want %q", key, got, want)
		}
	}
}

func TestSQLUnmanagedMembershipAboveSearchCap(t *testing.T) {
	if os.Getenv("REDIS_FLEX_INKEYS_CAP_TEST") != "1" {
		t.Skip("requires a disposable Redis Software database with Search CONFIG access")
	}
	h, raw, _ := newSnapshotHarness(t)
	const config = "search-max-search-results"
	const cap = "137"
	original, err := raw.ConfigGet(h.ctx, config).Result()
	if err != nil || original[config] == "" {
		t.Fatalf("read Search result limit: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := raw.ConfigSet(ctx, config, original[config]).Err(); err != nil {
			t.Errorf("restore Search result limit: %v", err)
		}
	})
	if err := raw.ConfigSet(h.ctx, config, cap).Err(); err != nil {
		t.Fatal(err)
	}
	if err := raw.Do(h.ctx, "FT.CREATE", "app_idx", "ON", "HASH", "PREFIX", 1, "app:",
		"FILTER", "@eligible == 1", "SCHEMA", "n", "NUMERIC").Err(); err != nil {
		t.Fatal(err)
	}
	pipe := raw.Pipeline()
	for i := range 256 {
		pipe.HSet(h.ctx, "app:small"+strconv.Itoa(i), "n", i, "eligible", 1)
	}
	if _, err := pipe.Exec(h.ctx); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"app:wide1", "app:wide2"} {
		if err := raw.HSet(h.ctx, key, "n", 5000, "eligible", 1, "extra", strings.Repeat("x", 9<<20)).Err(); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.HSet(h.ctx, "app:excluded", "n", 5000, "eligible", 0).Err(); err != nil {
		t.Fatal(err)
	}
	source := &store{client: raw}
	waitFor(t, "source has 258 indexed documents", func() bool {
		n, err := source.countMatches(h.ctx, "app_idx", "*")
		return err == nil && n == 258
	})
	for _, key := range []string{"app:wide1", "app:wide2", "app:excluded"} {
		reply, err := raw.Do(h.ctx, "FT.SEARCH", "app_idx", "*", "INKEYS", 1, key, "LIMIT", 0, 0, "DIALECT", 2).Result()
		if err != nil {
			t.Fatal(err)
		}
		count, err := parseSearchCount(reply)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("native INKEYS on %s returned %d", key, count)
	}
	if err := raw.Do(h.ctx, "FT.SEARCH", "app_idx", "*", "NOCONTENT", "LIMIT", 0, 259, "DIALECT", 2).Err(); !strings.Contains(fmt.Sprint(err), "LIMIT exceeds maximum of "+cap) {
		t.Fatalf("native Search did not reject LIMIT 259: %v", err)
	}
	for _, option := range [][2]string{{OptionStringForeignIndexesMode, "unmanaged"}, {OptionStringForeignIndexes, "true"}} {
		if err := h.setConnOption(option[0], option[1]); err != nil {
			t.Fatal(err)
		}
	}
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE __key = 'app:wide1'", "5000")
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE __key IN ('app:wide1', 'app:wide2', 'app:missing') ORDER BY __key", "5000", "5000")
	excluded := "SELECT n FROM redis_foreign.app_idx WHERE __key = 'app:excluded'"
	mixed := "SELECT n FROM redis_foreign.app_idx WHERE __key IN ('app:wide1', 'app:excluded')"
	if os.Getenv("REDIS_SNAPSHOT_FLEX") == "true" {
		h.expectError(excluded, "cannot verify Flex INKEYS miss")
		h.expectError(mixed, "cannot verify Flex INKEYS miss")
	} else {
		h.expectRows(excluded)
		h.expectRows(mixed, "5000")
	}
	if err := raw.ConfigSet(h.ctx, config, "258").Err(); err != nil {
		t.Fatal(err)
	}
	h.expectRows(excluded)
	h.expectRows(mixed, "5000")
	if err := raw.ConfigSet(h.ctx, config, cap).Err(); err != nil {
		t.Fatal(err)
	}
	if err := raw.Del(h.ctx, "app:excluded").Err(); err != nil {
		t.Fatal(err)
	}
	h.expectRows("SELECT count(*), max(n) FROM redis_foreign.app_idx", "258|5000")
}

func TestSQLUnmanagedKeyCharEquality(t *testing.T) {
	h, raw, _ := unmanagedIngestFixture(t, true)
	for key, n := range map[string]int{"app:pad": 91, "app:pad ": 92} {
		if err := raw.HSet(h.ctx, key, "n", n).Err(); err != nil {
			t.Fatal(err)
		}
	}
	source := &store{client: raw}
	waitFor(t, "padded keys indexed", func() bool {
		n, err := source.countMatches(h.ctx, "app_idx", "*")
		return err == nil && n == 3
	})
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE __key = CAST('app:pad' AS CHAR(8)) ORDER BY n", "91", "92")
	h.expectRows("SELECT n FROM redis_foreign.app_idx WHERE __key IN (CAST('app:pad' AS CHAR(8)), 'app:seed') ORDER BY n", "10", "91", "92")
}

type flexWideHashWatchHook struct {
	snapshotHook
	change func() error
}

func (h *flexWideHashWatchHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		if err := next(ctx, cmds); err != nil {
			return err
		}
		for _, cmd := range cmds {
			if args := cmd.Args(); len(args) > 1 && args[1] == flexWideHashPage.Name() && h.change != nil {
				change := h.change
				h.change = nil
				return change()
			}
		}
		return nil
	}
}

func TestFlexWideUpdateWatch(t *testing.T) {
	h, raw, _ := newSnapshotHarnessOptions(t, false, false, nil)
	const key = "upd:wide"
	if err := raw.HSet(h.ctx, key, "n", "1").Err(); err != nil {
		t.Fatal(err)
	}
	s := snapshotTestStore(t, raw)
	addTestHook(s.client, &flexWideHashWatchHook{change: func() error {
		return raw.HSet(h.ctx, key, "source", "racer").Err()
	}})
	change := rowChange{key: key, set: []any{"n", "123"}}
	if _, err := s.checkOrUpdateFlexWideHash(h.ctx, change, true); sqlState(err) != "40001" {
		t.Fatalf("concurrent mutation returned %v, want SQLSTATE 40001", err)
	}
	if got := raw.HGet(h.ctx, key, "n").Val(); got != "1" {
		t.Fatalf("aborted UPDATE wrote n=%s", got)
	}
	if err := raw.HSet(h.ctx, key, "blob", strings.Repeat("x", 8<<20)).Err(); err != nil {
		t.Fatal(err)
	}
	if n, err := s.checkOrUpdateFlexWideHash(h.ctx, change, true); err != nil || n != -2 {
		t.Fatalf("wide UPDATE of oversized HASH returned %d, %v", n, err)
	}
	if got := raw.HGet(h.ctx, key, "n").Val(); got != "1" {
		t.Fatalf("over-limit UPDATE wrote n=%s", got)
	}
}

// The single-function size check refuses oversized writes and defers wide
// HASHes. Changes that do not grow a HASH need no measurement.
func TestFlexKeyRowUpdateSizeCheck(t *testing.T) {
	h, raw, _ := newSnapshotHarnessOptions(t, false, false, nil)
	ctx := h.ctx
	if !strings.Contains(flexKeyRowSizeLua, strconv.Itoa(flexInkeysHashBytes)) || !strings.Contains(flexKeyRowSizeLua, strconv.Itoa(flexKeyRowSizeBudget)) {
		t.Fatal("flexKeyRowSizeLua's literals don't match flexInkeysHashBytes and flexKeyRowSizeBudget")
	}
	hset := func(key string, fields ...any) {
		t.Helper()
		pipe := raw.Pipeline()
		pipe.Del(ctx, key)
		for start := 0; start < len(fields); start += 8192 {
			pipe.HSet(ctx, key, fields[start:min(start+8192, len(fields))]...)
		}
		if _, err := pipe.Exec(ctx); err != nil {
			t.Fatal(err)
		}
	}
	wide := func(n int, name func(int) string, value string) []any {
		fields := make([]any, 0, 2*n)
		for i := range n {
			fields = append(fields, name(i), value)
		}
		return fields
	}
	// at makes blob's length put {n: "1", blob} exactly at the bound's limit.
	at := flexInkeysHashBytes - flexHashBytes(2, len("n")+len("1")+len("blob"))
	check := func(name, key string, ch rowChange, want int64) {
		t.Helper()
		ch.key = key
		before := raw.HGetAll(ctx, key).Val()
		// The check leaves keeping a field to the update (-1).
		wantCheck := want
		if want == -1 {
			wantCheck = 1
		}
		got, err := flexKeyRowCheckScript.Run(ctx, raw, []string{key}, keyRowArgs(ch)...).Int64()
		if err != nil || got != wantCheck {
			t.Fatalf("%s: check returned %d, %v; want %d", name, got, err, wantCheck)
		}
		got, err = flexKeyRowUpdateScript.Run(ctx, raw, []string{key}, keyRowArgs(ch)...).Int64()
		if err != nil || got != want {
			t.Fatalf("%s: update returned %d, %v; want %d", name, got, err, want)
		}
		if after := raw.HGetAll(ctx, key).Val(); want != 1 && !maps.Equal(before, after) {
			t.Fatalf("%s: refused update changed the HASH", name)
		}
	}
	hset("upd:hash", "n", "1", "blob", "x")
	check("growth under the limit", "upd:hash", rowChange{set: []any{"blob", strings.Repeat("x", at-1)}}, 1)
	check("growth to the limit", "upd:hash", rowChange{set: []any{"blob", strings.Repeat("x", at)}}, -2)
	check("a new field to the limit", "upd:hash", rowChange{set: []any{"c", strings.Repeat("x", 1)}}, -2)
	check("growth deleted in the same change", "upd:hash", rowChange{set: []any{"blob", strings.Repeat("x", at)}, del: []string{"blob"}}, 1)
	if raw.HExists(ctx, "upd:hash", "blob").Val() {
		t.Fatal("a field both set and deleted was kept")
	}
	// The last value of a repeated field decides.
	check("repeated field ending over", "upd:hash", rowChange{set: []any{"blob", "x", "blob", strings.Repeat("x", at)}}, -2)
	check("repeated field ending under", "upd:hash", rowChange{set: []any{"blob", strings.Repeat("x", at), "blob", "x"}}, 1)

	// A HASH already over the limit takes changes that don't grow it.
	hset("upd:over", "n", "1", "blob", strings.Repeat("x", 9<<20))
	check("same-size change over the limit", "upd:over", rowChange{set: []any{"n", "2"}}, 1)
	check("growth over the limit", "upd:over", rowChange{set: []any{"n", "22"}}, -2)
	check("shrinking over the limit", "upd:over", rowChange{set: []any{"blob", strings.Repeat("x", 8<<20)}}, 1)
	check("deleting a large field", "upd:over", rowChange{del: []string{"blob"}}, 1)
	check("deleting the last field", "upd:over", rowChange{del: []string{"n"}}, -1)

	// Within the budget the measurement finishes; beyond it a growing change is
	// refused, and other changes are still applied.
	field := func(i int) string { return fmt.Sprintf("f%d", i) }
	hset("upd:3000", wide(3000, field, "1")...)
	check("growth of a 3,000-field HASH", "upd:3000", rowChange{set: []any{"f0", "12"}}, 1)
	hset("upd:9000", wide(9000, field, "1")...)
	check("growth past the budget", "upd:9000", rowChange{set: []any{"f0", "12"}}, -3)
	check("same size past the budget", "upd:9000", rowChange{set: []any{"f0", "2"}}, 1)
	check("deletion past the budget", "upd:9000", rowChange{del: []string{"f1"}}, 1)
	// 24 bytes a field reaches the limit from HLEN alone, before any HSCAN.
	hset("upd:fields", wide(349524, strconv.Itoa, "")...)
	check("growth of 349,524 fields", "upd:fields", rowChange{set: []any{"0", "1"}}, -2)

	// A key that isn't a HASH is left to the update: missing keys aren't made.
	if err := raw.Set(ctx, "upd:string", "x", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if got, err := flexKeyRowCheckScript.Run(ctx, raw, []string{"upd:string"}, keyRowArgs(rowChange{set: []any{"n", "1"}})...).Int64(); err != nil || got != 0 {
		t.Fatalf("check of a string key: %d, %v", got, err)
	}
	check("missing key", "upd:missing", rowChange{set: []any{"n", "1"}}, 0)
	if raw.Exists(ctx, "upd:missing").Val() != 0 {
		t.Fatal("update made a missing HASH")
	}
}

// A complete Search key list can prove membership for managed foreign-index
// refresh even when the singleton INKEYS check misses a source HASH.
func TestFlexManagedForeignRefreshLargeHash(t *testing.T) {
	if os.Getenv("REDIS_SNAPSHOT_FLEX") != "true" {
		t.Skip("requires a disposable Redis Software Flex database")
	}
	h, raw, _ := newSnapshotHarnessMode(t, false, false)
	const index = "foreign_large"
	const key = "app:foreign:2"
	if err := raw.Do(h.ctx, "FT.CREATE", index, "ON", "HASH", "PREFIX", 1, "app:foreign:", "SCHEMA", "n", "NUMERIC").Err(); err != nil {
		t.Fatal(err)
	}
	if err := raw.HSet(h.ctx, "app:foreign:1", "n", 1, "blob", "small").Err(); err != nil {
		t.Fatal(err)
	}
	source := &store{client: raw, flex: true}
	waitForCount := func(want int64) {
		t.Helper()
		waitFor(t, "foreign source indexed", func() bool {
			n, err := source.countMatches(h.ctx, index, "*")
			return err == nil && n == want
		})
	}
	waitForCount(1)
	if err := h.setConnOption(OptionStringForeignIndexes, "true"); err != nil {
		t.Fatal(err)
	}
	h.expectRows("SELECT n FROM redis_foreign."+index, "1")
	if err := raw.HSet(h.ctx, key, "n", 2, "blob", strings.Repeat("x", 9<<20)).Err(); err != nil {
		t.Fatal(err)
	}
	waitForCount(2)
	reply, err := raw.Do(h.ctx, "FT.SEARCH", index, "*", "INKEYS", 1, key, "LIMIT", 0, 0, "DIALECT", 2).Result()
	if err != nil {
		t.Fatal(err)
	}
	count, err := parseSearchCount(reply)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("Native INKEYS count for the large source HASH: %d", count)
	if err := h.setConnOption(OptionStringForeignIndexesRefresh, "true"); err != nil {
		t.Fatal(err)
	}
	h.expectRows("SELECT n FROM redis_foreign."+index+" ORDER BY n", "1", "2")
	if err := raw.HSet(h.ctx, key, "n", 3).Err(); err != nil {
		t.Fatal(err)
	}
	options := testUsageOptions(map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_SNAPSHOT_URI"), OptionStringFlex: "true"})
	prepared, err := PrepareForeignIndexRefresh(h.ctx, options, index, time.Hour)
	if err != nil || prepared == nil || prepared.State != "ready" {
		t.Fatal(prepared, err)
	}
	h.expectRows("SELECT n FROM redis_foreign."+index+" ORDER BY n", "1", "2")
	if status, err := ResumeOperation(h.ctx, options, prepared.Handle); err != nil || status.State != "committed" {
		t.Fatal(status, err)
	}
	h.expectRows("SELECT n FROM redis_foreign."+index+" ORDER BY n", "1", "3")
	if n, err := raw.HStrLen(h.ctx, key, "blob").Result(); err != nil || n != 9<<20 {
		t.Fatalf("refresh changed source HASH: size=%d err=%v", n, err)
	}
	waitForCount(2)
}
