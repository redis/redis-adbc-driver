// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
)

func TestCoreHashArrowInterop(t *testing.T) {
	if os.Getenv("REDIS_CORE_HASH_INTEROP") != "1" {
		t.Skip("requires an owned Redis fixture with Search and the Arrow module")
	}
	uri := os.Getenv("REDIS_URI")
	if uri == "" {
		t.Fatal("REDIS_CORE_HASH_INTEROP=1 requires REDIS_URI")
	}
	for _, mode := range []string{"live", "unmanaged"} {
		t.Run(mode, func(t *testing.T) {
			options := map[string]string{
				OptionStringBackend: "arrow", OptionStringFlex: "false",
				OptionStringLiveTables: "true", OptionStringArrowProfile: "fastest",
				OptionStringArrowInsertBatchRows: "auto",
			}
			h := newSQLHarnessWithOptions(t, options)
			f := &hashFixture{h: h, raw: h.rawClient(), opts: retainedTestDatabaseOptions(map[string]string{adbc.OptionKeyURI: uri}), prefix: "it:core_hash:{" + mode + "}:"}
			f.clear()
			t.Cleanup(f.clear)
			const table = "core_hash_interop"
			types := map[string]string{"qty": "BIGINT"}
			fields := []arrow.Field{{Name: keyField, Type: arrow.BinaryTypes.String}, {Name: "qty", Type: arrow.PrimitiveTypes.Int64}}
			for i := 0; i < 104; i++ {
				name := fmt.Sprintf("f%03d", i)
				fields = append(fields, arrow.Field{Name: name, Type: arrow.BinaryTypes.String})
				types[name] = "TEXT"
			}
			row := func(key string, qty int64, value string) ([]any, map[string]string) {
				data := []any{key, qty}
				image := map[string]string{"qty": strconv.FormatInt(qty, 10)}
				for _, field := range fields[2:] {
					data = append(data, value)
					image[field.Name] = value
				}
				return data, image
			}
			writeNative := func(key string, image map[string]string) {
				t.Helper()
				args := make([]any, 0, 2*len(image))
				for _, field := range fields[1:] {
					args = append(args, field.Name, image[field.Name])
				}
				if err := f.raw.HSet(h.ctx, key, args...).Err(); err != nil {
					t.Fatal(err)
				}
			}
			assertNative := func(key string, want map[string]string) {
				t.Helper()
				got, err := f.raw.HGetAll(h.ctx, key).Result()
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatalf("invalid native image %s: fields=%d err=%v", key, len(got), err)
				}
			}
			seedKey := f.prefix + "seed"
			_, seed := row(seedKey, 1, "native-seed")
			writeNative(seedKey, seed)
			schema := "public"
			index := "it_core_hash_interop"
			if mode == "live" {
				schema = liveSchema
				index = registerLive(t, h, h.ctx, f.opts, HashAdoptOptions{Prefix: f.prefix, Table: table, Apply: true, Types: types, IndexColumns: []string{"qty"}}).Index
			} else {
				if err := f.raw.Do(h.ctx, "FT.CREATE", index, "ON", "HASH", "PREFIX", 1, f.prefix, "SCHEMA", "qty", "NUMERIC").Err(); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = f.raw.Do(h.ctx, "FT.DROPINDEX", index).Err() })
				if err := (&store{client: f.raw}).awaitIndexReady(h.ctx, index); err != nil {
					t.Fatal(err)
				}
				f.adopt(HashAdoptOptions{Table: table, Mode: "unmanaged", Index: index, Apply: true, Types: types})
			}
			qualified := schema + "." + table
			t.Cleanup(func() { h.exec("DROP TABLE " + qualified) })
			insert := func(hook *arrowThreeOutcomeHook, rows ...[]any) (int64, error) {
				st := liveArrowStatement(t, f, table, adbc.OptionValueIngestModeAppend)
				if err := st.SetOption(h.ctx, adbc.OptionValueIngestTargetDBSchema, schema); err != nil {
					t.Fatal(err)
				}
				bindLiveArrow(t, f, st, liveArrowRecord(t, fields, rows...))
				return st.ExecuteUpdate(liveArrowExecution(t, f, st, hook))
			}
			key := f.prefix + "written"
			data, image := row(key, 9007199254740993, "arrow-value")
			second, _ := row(f.prefix+"other", 17, "arrow-other")
			writes := &arrowThreeOutcomeHook{}
			n, err := insert(writes, data, second)
			if err != nil || n != 2 || writes.calls != 1 {
				t.Fatalf("typed insert: rows=%d calls=%d err=%v", n, writes.calls, err)
			}
			assertNative(key, image)
			deadline := time.Now().Add(3 * time.Second)
			for {
				reply, err := f.raw.Do(h.ctx, "FT.SEARCH", index, "*", "NOCONTENT", "DIALECT", 2).Result()
				if err != nil {
					t.Fatal(err)
				}
				found, err := parseSearchCount(reply)
				if err != nil {
					t.Fatal(err)
				}
				if found == 3 {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("Search did not index the typed write: rows=%d", found)
				}
				time.Sleep(20 * time.Millisecond)
			}
			if encoding, err := f.raw.Do(h.ctx, "OBJECT", "ENCODING", key).Text(); err != nil || encoding != "listpack" {
				t.Fatalf("native row encoding %q, err=%v", encoding, err)
			}

			// Both paths mutate the identical HASH, with other fields preserved.
			if err := f.raw.HSet(h.ctx, key, "qty", "11", "f000", "via-native").Err(); err != nil {
				t.Fatal(err)
			}
			got, _ := h.query("SELECT qty, f000 FROM " + qualified + " WHERE __key='" + key + "'")
			if !reflect.DeepEqual(got, []string{"11|via-native"}) {
				t.Fatalf("SQL after native HSET: %v", got)
			}
			h.expectAffected("UPDATE "+qualified+" SET qty=12, f000='via-sql' WHERE __key='"+key+"'", 1)
			image["qty"], image["f000"] = "12", "via-sql"
			assertNative(key, image)

			// Insert a native collision after driver preflight but before the module call.
			collision := f.prefix + "collision"
			attempted, _ := row(collision, 99, "arrow-must-not-replace")
			_, original := row(collision, 13, "native-collision")
			collisionHook := &arrowThreeOutcomeHook{before: func(_ int) { writeNative(collision, original) }}
			survivorKey := f.prefix + "survivor"
			survivor, survivorImage := row(survivorKey, 18, "arrow-survivor")
			n, err = insert(collisionHook, survivor, attempted)
			var state adbc.Error
			if n != 1 || collisionHook.calls != 1 || !errors.As(err, &state) || string(state.SqlState[:]) != stateUnique {
				t.Fatalf("typed collision: rows=%d calls=%d err=%v", n, collisionHook.calls, err)
			}
			assertNative(collision, original)
			assertNative(survivorKey, survivorImage)
			assertNative(seedKey, seed)
		})
	}
}
