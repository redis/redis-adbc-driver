// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

// Search on Flex FT.SEARCH INKEYS misses a HASH that the write taking it over
// 8 MiB indexed (#796). Unmanaged reads of such a HASH must fail rather than
// omit it, and a HASH that INKEYS matches is returned at any size. RAM
// databases match every HASH. Run on Flex (REDIS_SNAPSHOT_FLEX=true) and RAM.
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
	// A read returns every row in its scope, or fails naming the Flex limit when
	// INKEYS misses one of them. It never returns a partial result.
	expect := func(sql string, scope []int, want ...string) {
		t.Helper()
		var lost []string
		for _, i := range scope {
			if key := fmt.Sprintf("app:%d", i); missed(key) {
				lost = append(lost, key)
			}
		}
		if len(lost) == 0 {
			h.expectRows(sql, want...)
			return
		}
		if !flex {
			t.Fatalf("RAM INKEYS missed %v", lost)
		}
		err := h.queryErr(sql)
		var ae adbc.Error
		if err == nil || !strings.Contains(err.Error(), "Search on Flex FT.SEARCH INKEYS can miss") || !errors.As(err, &ae) || ae.Code != adbc.StatusNotImplemented {
			t.Fatalf("%s with INKEYS missing %v: got %v, want the Flex limit error", sql, lost, err)
		}
	}
	all := []int{1, 2, 3, 4, 5}
	check := func() {
		t.Helper()
		expect("SELECT COUNT(*) FROM t", all, "5")
		expect("SELECT n FROM t WHERE n >= 3 ORDER BY n", all, "3", "4", "5")
		expect("SELECT n FROM t WHERE __key = 'app:5'", []int{5}, "5")
		expect("SELECT n FROM t WHERE __key = 'app:4'", []int{4}, "4")
		expect("SELECT n FROM t WHERE __key = 'app:3'", []int{3}, "3")
		// Only single-key equality is a direct lookup; this scan reaches every key.
		expect("SELECT n FROM t WHERE __key IN ('app:1', 'app:2', 'app:3') ORDER BY n", all, "1", "2", "3")
	}
	var lost []string
	for i := range sizes {
		if missed(fmt.Sprintf("app:%d", i+1)) {
			lost = append(lost, fmt.Sprintf("app:%d", i+1))
		}
	}
	switch {
	case !flex && len(lost) > 0:
		t.Fatalf("RAM INKEYS missed %v", lost)
	case flex && !slices.Equal(lost, []string{"app:4", "app:5"}):
		// The failure path below is exercised only while the server misses them.
		t.Logf("Search on Flex INKEYS missed %v; #796 observed app:4 and app:5", lost)
	}
	check()

	// A later write to a HASH that stays over 8 MiB makes INKEYS match it again.
	// Either way, reads stay complete or fail.
	for _, i := range []int{4, 5} {
		if err := raw.HSet(h.ctx, fmt.Sprintf("app:%d", i), "n", i).Err(); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "rewritten source indexed", func() bool {
		n, err := (&store{client: raw}).countMatches(h.ctx, "app_idx", "@n:[4 5]")
		return err == nil && n >= 2
	})
	if docs, err := (&store{client: raw}).countMatches(h.ctx, "app_idx", "*"); err == nil {
		t.Logf("after rewriting app:4 and app:5: INKEYS misses app:4=%v app:5=%v; the index counts %d documents", missed("app:4"), missed("app:5"), docs)
	}
	check()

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
	if missed("app:7") {
		t.Fatal("INKEYS missed a driver INSERT under the limit")
	}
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
	expect("SELECT n FROM t WHERE __key = 'app:5'", []int{5}, "9")
	h.exec("UPDATE t SET blob = NULL WHERE __key = 'app:4'")
	expect("SELECT n, blob IS NULL FROM t WHERE __key = 'app:4'", []int{4}, "4|true")
}

// The server-side size bound of a key that INKEYS doesn't match: exact at the
// limit, resumable across calls, and refusing very wide HASHes from HLEN.
func TestFlexHashSizeCheck(t *testing.T) {
	h, raw, _ := newSnapshotHarnessOptions(t, false, false, nil)
	s := snapshotTestStore(t, raw)
	ctx := h.ctx
	one := flexInkeysHashBytes - flexHashBytes(1, len("v"))
	for key, value := range map[string]string{"size:under": strings.Repeat("x", one-1), "size:at": strings.Repeat("x", one)} {
		if err := raw.HSet(ctx, key, "v", value).Err(); err != nil {
			t.Fatal(err)
		}
	}
	if err := raw.Set(ctx, "size:string", strings.Repeat("x", 9<<20), 0).Err(); err != nil {
		t.Fatal(err)
	}
	// More fields than one call's budget: the check resumes from its cursor.
	wide := make([]any, 0, 6000)
	for i := 0; i < 3000; i++ {
		wide = append(wide, fmt.Sprintf("f%d", i), "1")
	}
	if err := raw.HSet(ctx, "size:wide", wide...).Err(); err != nil {
		t.Fatal(err)
	}
	// 32 + 24 per field reaches the limit at 349,524 fields, before any HSCAN.
	pipe := raw.Pipeline()
	for first := 0; first < 349524; first += 4096 {
		fields := make([]any, 0, 8192)
		for i := first; i < min(first+4096, 349524); i++ {
			fields = append(fields, strconv.Itoa(i), "")
		}
		pipe.HSet(ctx, "size:fields", fields...)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if n := raw.HLen(ctx, "size:fields").Val(); n != 349524 {
		t.Fatalf("size:fields has %d fields", n)
	}
	if err := s.flexInkeysMisses(ctx, []string{"size:missing", "size:string", "size:under", "size:wide"}); err != nil {
		t.Fatal("small or non-HASH keys:", err)
	}
	for _, key := range []string{"size:at", "size:fields"} {
		err := s.flexInkeysMisses(ctx, []string{"size:under", key})
		if err == nil || !strings.Contains(err.Error(), strconv.Quote(key)) {
			t.Fatalf("%s: got %v, want the Flex limit error", key, err)
		}
	}
}

// The Flex UPDATE function refuses a change that would grow a HASH's bound to
// 8 MiB or more, before writing it; its read-only check gives the same answer.
// Changes that don't grow a HASH are applied without measuring it. Run on Flex
// and RAM: the functions don't depend on the mode.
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

// A failed Flex membership proof must never replace an earlier managed copy
// with a partial refresh. Use Search's reported membership to also exercise
// successful capture on builds that fix the INKEYS limitation.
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
	root := raw.HGet(h.ctx, snapshotCatalogKey, "root").Val()
	err = h.setConnOption(OptionStringForeignIndexesRefresh, "true")
	switch count {
	case 0:
		if err == nil || !strings.Contains(err.Error(), "Search on Flex FT.SEARCH INKEYS can miss") {
			t.Fatalf("large HASH with uncertain membership: %v", err)
		}
		if current := raw.HGet(h.ctx, snapshotCatalogKey, "root").Val(); current != root {
			t.Fatal("incomplete refresh published a new generation")
		}
		h.expectRows("SELECT n FROM redis_foreign."+index, "1")
	case 1:
		if err != nil {
			t.Fatal(err)
		}
		h.expectRows("SELECT n FROM redis_foreign."+index+" ORDER BY n", "1", "2")
	default:
		t.Fatalf("unexpected source membership count %d", count)
	}
	if n, err := raw.HStrLen(h.ctx, key, "blob").Result(); err != nil || n != 9<<20 {
		t.Fatalf("refresh changed source HASH: size=%d err=%v", n, err)
	}
	waitForCount(2)
}
