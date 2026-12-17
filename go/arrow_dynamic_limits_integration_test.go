// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	goredis "github.com/redis/go-redis/v9"
)

type dynamicSourceWrite struct{ rows, bytes int }
type dynamicSourceHook struct {
	discoveries    int
	writes         []dynamicSourceWrite
	route          string
	beforeDiscover func(int) error
	beforeWrite    func(int)
	afterWrite     func(int) error
}

func (*dynamicSourceHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (*dynamicSourceHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}
func (h *dynamicSourceHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		args := cmd.Args()
		if strings.EqualFold(cmd.Name(), arrowInsertLimitsCommand) {
			h.discoveries++
			h.route = fmt.Sprint(args[1])
			if h.beforeDiscover != nil {
				if err := h.beforeDiscover(h.discoveries); err != nil {
					cmd.SetErr(err)
					return err
				}
			}
			return next(ctx, cmd)
		}
		switch strings.ToUpper(cmd.Name()) {
		case packedHashInsert, packedHashInsertIf, arrowTypedInsertCommand, arrowTypedInsertIfCommand:
		default:
			return next(ctx, cmd)
		}
		payload, first := 1, 2
		bytes := 0
		if strings.HasSuffix(strings.ToUpper(cmd.Name()), ".IF") {
			payload, first = 4, 6
			for _, i := range []int{2, 3, 5} {
				bytes += len(fmt.Sprint(args[i]))
			}
		}
		if h.route != fmt.Sprint(args[first]) {
			err := fmt.Errorf("discovery did not use first destination key")
			cmd.SetErr(err)
			return err
		}
		bytes += len(args[payload].([]byte))
		for _, key := range args[first:] {
			bytes += len(fmt.Sprint(key))
		}
		h.writes = append(h.writes, dynamicSourceWrite{len(args) - first, bytes})
		if h.beforeWrite != nil {
			h.beforeWrite(len(h.writes))
		}
		if err := next(ctx, cmd); err != nil {
			return err
		}
		if h.afterWrite != nil {
			if err := h.afterWrite(len(h.writes)); err != nil {
				cmd.SetErr(err)
				return err
			}
		}
		return nil
	}
}

func TestArrowDynamicSourceLimits(t *testing.T) {
	if os.Getenv("REDIS_ARROW_BATCH_TEST") != "1" {
		t.Skip("requires exclusive Software 4x QPF fixture")
	}
	for _, transport := range []string{"typed", "packed"} {
		t.Run(transport, func(t *testing.T) {
			for _, mode := range []string{"wide_4096", "refresh_rows", "refresh_bytes", "refresh_values", "discovery_denied", "discovery_lost_after_prefix", "refusal_after_discovery", "lost_write_reply"} {
				t.Run(mode, func(t *testing.T) {
					options := map[string]string{OptionStringBackend: "arrow", OptionStringFlex: "false", OptionStringLiveTables: "true", OptionStringArrowInsertBatchRows: "4096"}
					if transport == "packed" {
						options[OptionStringArrowProfile] = "standard"
					}
					h, raw, _ := newSnapshotHarnessOptions(t, true, false, options)
					admin, err := newSoftwareACLs(t, h.ctx)
					if err != nil {
						t.Fatal(err)
					}
					data, err := raw.Do(h.ctx, arrowInsertLimitsCommand, "{source_profile}:probe").Text()
					if err != nil {
						t.Fatal(err)
					}
					original := decodeDynamicSourceLimits(t, data)
					set := func(name string, value int64) {
						t.Helper()
						replies, err := admin.shards("CONFIG", "SET", "arrow."+name, strconv.FormatInt(value, 10))
						if err != nil {
							t.Fatal(err)
						}
						for _, reply := range replies {
							if reply != "OK" {
								t.Fatalf("configuration rejected: %s", reply)
							}
						}
					}
					names := []string{"hash-insert-max-rows", "bulk-request-max-bytes", "bulk-max-array-values"}
					t.Cleanup(func() {
						for _, name := range names {
							set(name, original[name])
						}
					})
					set(names[0], 256)
					set(names[1], 8<<20)
					set(names[2], 1<<20)
					width, count := 2, 700
					if mode == "wide_4096" {
						width, count = 105, 4096
						set(names[0], 4096)
					}
					prefix := "dynamic-source:{source_profile}:"
					f := &hashFixture{h: h, raw: raw, opts: retainedTestDatabaseOptions(map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_SNAPSHOT_URI")}), prefix: prefix}
					types := map[string]string{}
					seed := []any{}
					fields := []arrow.Field{{Name: keyField, Type: arrow.BinaryTypes.String}}
					for col := 0; col < width; col++ {
						name := fmt.Sprintf("f%d", col)
						kind := arrow.DataType(arrow.PrimitiveTypes.Int64)
						types[name] = "BIGINT"
						value := "0"
						if mode != "wide_4096" && col == 1 {
							kind = arrow.BinaryTypes.String
							types[name] = "TEXT"
							value = "seed"
						}
						fields = append(fields, arrow.Field{Name: name, Type: kind})
						seed = append(seed, name, value)
					}
					f.hset(prefix+"seed", seed...)
					registerLive(t, h, h.ctx, f.opts, HashAdoptOptions{Prefix: prefix, Table: "dynamic_source", Apply: true, Types: types})
					values := make([][]any, count)
					for row := range values {
						values[row] = []any{prefix + strconv.Itoa(row)}
						for col := 0; col < width; col++ {
							var value any = int64(9007199254740993 + row + col)
							// Keep packed decimal text within 8 MiB while retaining
							// exact >2^53 values in the first numeric column.
							if mode == "wide_4096" && col > 0 {
								value = int64(row + col)
							}
							if mode != "wide_4096" && col == 1 {
								value = "a\x00z"
								if mode == "refresh_bytes" {
									value = strings.Repeat("v", 2048) + "\x00"
								}
							}
							values[row] = append(values[row], value)
						}
					}
					st := liveArrowStatement(t, f, "dynamic_source", adbc.OptionValueIngestModeAppend)
					bindLiveArrow(t, f, st, liveArrowRecord(t, fields, values...))
					hook := &dynamicSourceHook{}
					maxRows, maxBytes := 256, 8<<20
					if mode == "wide_4096" {
						maxRows = 4096
					}
					expectedAck, expectedStored := int64(count), count
					hook.beforeWrite = func(n int) {
						w := hook.writes[n-1]
						if w.rows > maxRows || w.bytes > maxBytes {
							t.Fatalf("oversized write %+v ceilings rows=%d bytes=%d", w, maxRows, maxBytes)
						}
					}
					switch mode {
					case "refresh_rows", "refresh_bytes", "refresh_values":
						hook.afterWrite = func(n int) error {
							if n == 1 {
								switch mode {
								case "refresh_rows":
									set(names[0], 128)
									maxRows = 128
								case "refresh_bytes":
									set(names[1], 65536)
									maxBytes = 65536
								case "refresh_values":
									set(names[2], 128)
									maxRows = 64
								}
							}
							return nil
						}
					case "discovery_denied":
						expectedAck, expectedStored = 0, 0
						hook.beforeDiscover = func(int) error { return directRedisError("NOPERM no permissions to run the 'arrow.limits' command") }
					case "discovery_lost_after_prefix":
						expectedAck, expectedStored = 256, 256
						hook.beforeDiscover = func(n int) error {
							if n == 2 {
								return io.EOF
							}
							return nil
						}
					case "refusal_after_discovery":
						expectedAck, expectedStored = 256, 256
						hook.beforeWrite = func(n int) {
							if n == 2 {
								set(names[0], 128)
							}
						}
					case "lost_write_reply":
						expectedAck, expectedStored = 0, 256
						hook.afterWrite = func(int) error { return io.EOF }
					}
					n, err := st.ExecuteUpdate(liveArrowExecution(t, f, st, hook))
					shouldFail := strings.HasPrefix(mode, "discovery_") || mode == "refusal_after_discovery" || mode == "lost_write_reply"
					if n != expectedAck || (err != nil) != shouldFail {
						t.Fatalf("ack=%d want=%d discoveries=%d writes=%v err=%v", n, expectedAck, hook.discoveries, hook.writes, err)
					}
					if hook.discoveries == 0 || hook.discoveries < len(hook.writes) {
						t.Fatalf("missing per-batch discovery: %+v", hook)
					}
					if mode == "wide_4096" && (len(hook.writes) != 1 || hook.writes[0].rows != 4096) {
						t.Fatalf("wide batch was capped: %v", hook.writes)
					}
					if strings.HasPrefix(mode, "refresh_") && (len(hook.writes) < 2 || hook.discoveries != len(hook.writes)) {
						t.Fatalf("no refreshed batching: %+v", hook)
					}
					if mode == "discovery_denied" && len(hook.writes) != 0 || mode == "discovery_lost_after_prefix" && len(hook.writes) != 1 || mode == "refusal_after_discovery" && len(hook.writes) != 2 || mode == "lost_write_reply" && len(hook.writes) != 1 {
						t.Fatalf("unexpected retry: %+v", hook)
					}
					// Read every native field independently, including exact integers >2^53 and
					// NUL-containing strings. Tail keys must remain absent after failures.
					for first := 0; first < count; first += 128 {
						end := min(first+128, count)
						pipe := raw.Pipeline()
						cmds := make([]*goredis.MapStringStringCmd, end-first)
						for row := first; row < end; row++ {
							cmds[row-first] = pipe.HGetAll(h.ctx, values[row][0].(string))
						}
						if _, e := pipe.Exec(h.ctx); e != nil {
							t.Fatal(e)
						}
						for row := first; row < end; row++ {
							got := cmds[row-first].Val()
							if row >= expectedStored {
								if len(got) != 0 {
									t.Fatalf("tail row %d was replayed", row)
								}
								continue
							}
							if len(got) != width {
								t.Fatalf("row %d has %d fields, want %d", row, len(got), width)
							}
							for col := 0; col < width; col++ {
								if got[fields[col+1].Name] != fmt.Sprint(values[row][col+1]) {
									t.Fatalf("row %d column %d changed", row, col)
								}
							}
						}
					}
				})
			}
		})
	}
}

func decodeDynamicSourceLimits(t *testing.T, data string) map[string]int64 {
	t.Helper()
	var limits map[string]int64
	if err := json.Unmarshal([]byte(data), &limits); err != nil || limits["version"] != 1 {
		t.Fatalf("invalid limits metadata: %v", err)
	}
	return limits
}
