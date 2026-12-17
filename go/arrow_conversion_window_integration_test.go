// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"fmt"
	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	goredis "github.com/redis/go-redis/v9"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestArrowDynamicConversionWindow(t *testing.T) {
	if os.Getenv("REDIS_ARROW_BATCH_TEST") != "1" {
		t.Skip("requires exclusive Software4xQPF fixture and16384-row module")
	}
	for _, ownership := range []string{"live", "unmanaged"} {
		for _, mode := range []string{"explicit16384", "auto16384", "explicit10000", "values", "bytes", "grow", "stale", "lost_reply", "discovery_after_window"} {
			t.Run(ownership+"/"+mode, func(t *testing.T) {
				preference := "16384"
				if mode == "auto16384" {
					preference = "auto"
				}
				h, raw, _ := newSnapshotHarnessOptions(t, ownership == "live", false, map[string]string{OptionStringBackend: "arrow", OptionStringFlex: "false", OptionStringLiveTables: fmt.Sprint(ownership == "live"), OptionStringArrowInsertBatchRows: preference})
				admin, e := newSoftwareACLs(t, h.ctx)
				if e != nil {
					t.Fatal(e)
				}
				data, e := raw.Do(h.ctx, arrowInsertLimitsCommand, "{source_profile}:limits").Text()
				if e != nil {
					t.Fatal(e)
				}
				old := decodeDynamicSourceLimits(t, data)
				set := func(name string, n int64) {
					t.Helper()
					v, e := admin.shards("CONFIG", "SET", "arrow."+name, strconv.FormatInt(n, 10))
					if e != nil {
						t.Fatal(e)
					}
					for _, r := range v {
						if r != "OK" {
							t.Fatal(r)
						}
					}
				}
				names := []string{"hash-insert-max-rows", "bulk-request-max-bytes", "bulk-max-array-values"}
				t.Cleanup(func() {
					for _, name := range names {
						set(name, old[name])
					}
				})
				set(names[0], 16384)
				set(names[1], 16<<20)
				set(names[2], 2<<20)
				count, width := 16384, 2
				if mode == "explicit16384" {
					width = 105
				}
				if mode == "explicit10000" || mode == "values" || mode == "bytes" {
					count = 10000
				}
				if mode == "discovery_after_window" {
					count = 20000
				}
				if mode == "grow" {
					count = 20000
					set(names[0], 256)
				}
				if mode == "values" {
					set(names[2], 2048)
				}
				if mode == "bytes" {
					set(names[1], 65536)
				}
				const prefix = "conversion-window:{source_profile}:"
				f := &hashFixture{h: h, raw: raw, opts: retainedTestDatabaseOptions(map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_SNAPSHOT_URI")}), prefix: prefix}
				fields := []arrow.Field{{Name: keyField, Type: arrow.BinaryTypes.String}}
				types := map[string]string{}
				seed := []any{}
				create := []any{"FT.CREATE", "conversion_idx", "ON", "HASH", "PREFIX", 1, prefix, "SCHEMA"}
				for c := 0; c < width; c++ {
					name := fmt.Sprintf("f%d", c)
					kind := arrow.DataType(arrow.PrimitiveTypes.Int64)
					types[name] = "BIGINT"
					value := "0"
					search := "NUMERIC"
					if width == 2 && c == 1 {
						kind = arrow.BinaryTypes.String
						types[name] = "TEXT"
						value = "seed"
						search = "TAG"
					}
					fields = append(fields, arrow.Field{Name: name, Type: kind, Nullable: true})
					seed = append(seed, name, value)
					create = append(create, name, search)
				}
				f.hset(prefix+"seed", seed...)
				opts := HashAdoptOptions{Prefix: prefix, Table: "conversion_window", Apply: true, Types: types}
				if ownership == "live" {
					registerLive(t, h, h.ctx, f.opts, opts)
				} else {
					if e := raw.Do(h.ctx, create...).Err(); e != nil {
						t.Fatal(e)
					}
					opts.Mode = "unmanaged"
					f.adopt(opts)
				}
				values := make([][]any, count)
				for i := range values {
					values[i] = []any{prefix + strconv.Itoa(i)}
					for c := 0; c < width; c++ {
						var v any = int64(9007199254740993 + i + c)
						if width == 2 && c == 1 {
							v = "a\x00z"
							if mode == "bytes" {
								v = strings.Repeat("x", 512) + "\x00"
							}
							if i%17 == 0 {
								v = nil
							}
						}
						values[i] = append(values[i], v)
					}
				}
				st := liveArrowStatement(t, f, "conversion_window", adbc.OptionValueIngestModeAppend)
				if ownership == "unmanaged" {
					if e := st.SetOption(h.ctx, adbc.OptionValueIngestTargetDBSchema, "public"); e != nil {
						t.Fatal(e)
					}
				}
				bindLiveArrow(t, f, st, liveArrowRecord(t, fields, values...))
				hook := &dynamicSourceHook{}
				if mode == "grow" {
					hook.afterWrite = func(n int) error {
						if n == 1 {
							set(names[0], 16384)
						}
						return nil
					}
				}
				if mode == "discovery_after_window" {
					hook.beforeDiscover = func(n int) error {
						if n == 2 {
							return io.EOF
						}
						return nil
					}
				}
				if mode == "stale" {
					hook.beforeWrite = func(n int) {
						if n == 1 {
							set(names[0], 128)
						}
					}
				}
				if mode == "lost_reply" {
					hook.afterWrite = func(int) error { return io.EOF }
				}
				n, e := st.ExecuteUpdate(liveArrowExecution(t, f, st, hook))
				wantAck := int64(count)
				wantStored := count
				if mode == "stale" {
					wantAck, wantStored = 0, 0
				}
				if mode == "lost_reply" {
					wantAck = 0
				}
				if mode == "discovery_after_window" {
					wantAck, wantStored = 16384, 16384
				}
				fail := mode == "stale" || mode == "lost_reply" || mode == "discovery_after_window"
				if n != wantAck || (e != nil) != fail {
					t.Fatalf("ack=%d want=%d writes=%v err=%v", n, wantAck, hook.writes, e)
				}
				if mode != "discovery_after_window" && hook.discoveries != len(hook.writes) {
					t.Fatalf("discovery/write mismatch %+v", hook)
				}
				if mode == "explicit16384" || mode == "auto16384" || mode == "explicit10000" || mode == "stale" || mode == "lost_reply" {
					if len(hook.writes) != 1 || hook.writes[0].rows != count {
						t.Fatalf("conversion ceiling remains: %v", hook.writes)
					}
				}
				if mode == "grow" {
					want := []int{256, 3840, 15904}
					if len(hook.writes) != len(want) {
						t.Fatal(hook.writes)
					}
					for i, n := range want {
						if hook.writes[i].rows != n {
							t.Fatal(hook.writes)
						}
					}
				}
				for _, w := range hook.writes {
					if mode == "values" && w.rows > 1024 || mode == "bytes" && w.bytes > 65536 {
						t.Fatalf("budget exceeded %+v", w)
					}
				}
				// Independently verify every stored field, NULL omission and exact >2^53 integers.
				for first := 0; first < count; first += 128 {
					end := min(first+128, count)
					pipe := raw.Pipeline()
					for i := first; i < end; i++ {
						pipe.HGetAll(h.ctx, prefix+strconv.Itoa(i))
					}
					cmds, e := pipe.Exec(h.ctx)
					if e != nil {
						t.Fatal(e)
					}
					for offset, cmd := range cmds {
						i := first + offset
						m, e := cmd.(*goredis.MapStringStringCmd).Result()
						if e != nil {
							t.Fatal(e)
						}
						if i >= wantStored {
							if len(m) != 0 {
								t.Fatal("unacknowledged tail replayed")
							}
							continue
						}
						for c := 0; c < width; c++ {
							name := fmt.Sprintf("f%d", c)
							v := values[i][c+1]
							if v == nil {
								if _, ok := m[name]; ok {
									t.Fatal("NULL field materialized")
								}
							} else if m[name] != fmt.Sprint(v) {
								t.Fatalf("row=%d field=%s got=%q want=%v", i, name, m[name], v)
							}
						}
					}
				}
			})
		}
	}
}
