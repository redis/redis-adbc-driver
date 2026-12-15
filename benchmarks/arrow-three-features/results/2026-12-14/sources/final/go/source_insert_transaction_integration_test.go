// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	goredis "github.com/redis/go-redis/v9"
)

type sourceInsertObserver struct {
	snapshotHook
	queueError                  bool
	batches, transactions, rows int
	before                      func()
	after                       func([]goredis.Cmder) error
}

func (h *sourceInsertObserver) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		var rows []goredis.Cmder
		for _, cmd := range cmds {
			args := snapshotObservedControlArgs(cmd)
			if len(args) > 1 && args[0] == "EVAL" && args[1] == keyRowInsertLua {
				if !cmd.NoRetry() {
					return fmt.Errorf("source insert permits replay")
				}
				rows = append(rows, cmd)
			}
		}
		if len(rows) == 0 {
			return next(ctx, cmds)
		}
		if len(rows) > unmanagedInsertPipelineRows {
			return fmt.Errorf("unbounded source insert")
		}
		h.batches++
		h.rows += len(rows)
		if strings.EqualFold(cmds[0].Name(), "multi") {
			h.transactions++
		}
		if h.before != nil {
			h.before()
		}

		if h.queueError {
			// A real Redis queue-time arity error aborts EXEC without mutations.
			for i, cmd := range cmds {
				if cmd == rows[0] {
					cmds[i] = onceCmd{goredis.NewCmd(ctx, "FCALL")}
					break
				}
			}
		}
		err := next(ctx, cmds)
		if err == nil && h.after != nil {
			return h.after(rows)
		}
		return err
	}
}

func sourceInsertFixture(t *testing.T, tag bool, profile string) *hashFixture {
	t.Helper()
	options := map[string]string{OptionStringLiveTables: "true", OptionStringBackend: "native"}
	if profile != "" {
		options[OptionStringArrowProfile] = profile
	}
	h := newSQLHarnessWithOptions(t, options)
	expectedProfile := profile
	if expectedProfile == "" {
		expectedProfile = "fastest"
	}
	if got, err := h.conn.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringArrowProfile); err != nil || got != expectedProfile {
		t.Fatalf("connection profile %q: %v", got, err)
	}
	prefix := "it:source:transaction:"
	if tag {
		prefix += "{source_insert}:"
	}
	f := &hashFixture{h: h, raw: h.rawClient(), opts: retainedTestDatabaseOptions(map[string]string{adbc.OptionKeyURI: os.Getenv("REDIS_URI")}), prefix: prefix}
	f.clear()
	f.dropStaleLive()
	t.Cleanup(f.clear)
	f.hset(prefix+"seed", "n", "10", "payload", "seed")
	registerLive(t, h, h.ctx, f.opts, HashAdoptOptions{Prefix: prefix, Table: "it_source_transaction", Apply: true, Types: map[string]string{"n": "BIGINT"}})
	t.Cleanup(func() {
		if err := UnregisterLiveHashes(h.ctx, f.opts, "it_source_transaction"); err != nil {
			t.Error(err)
		}
	})
	return f
}

func TestSourceInsertTransactionOutcomes(t *testing.T) {
	for _, mode := range []string{"success", "collision", "unknown", "cancel", "queue_error", "mixed", "single", "default", "standard"} {
		t.Run(mode, func(t *testing.T) {
			profile := "fastest"
			if mode == "default" {
				profile = ""
			} else if mode == "standard" {
				profile = "standard"
			}
			f := sourceInsertFixture(t, mode != "mixed", profile)
			count := unmanagedInsertPipelineRows + 1
			if mode == "single" {
				count = 1
			}
			fields := []arrow.Field{{Name: keyField, Type: arrow.BinaryTypes.String}, {Name: "n", Type: arrow.PrimitiveTypes.Int64}, {Name: "payload", Type: arrow.BinaryTypes.String, Nullable: true}}
			rows := make([][]any, count)
			for i := range rows {
				rows[i] = []any{fmt.Sprintf("%srow%d", f.prefix, i), int64(9007199254740993 + i), "a" + string([]byte{0, 31}) + "z"}
			}
			if count > 1 {
				rows[1][2] = nil
			}
			st := liveArrowStatement(t, f, "it_source_transaction", adbc.OptionValueIngestModeAppend)
			input := bindLiveArrow(t, f, st, liveArrowRecord(t, fields, rows...))
			hook := &sourceInsertObserver{queueError: mode == "queue_error"}
			ctx, cancel := context.WithCancel(liveArrowExecution(t, f, st, hook))
			defer cancel()
			if mode == "collision" {
				hook.before = func() { f.hset(rows[1][0].(string), "n", "99", "unknown", "keep"); hook.before = nil }
			}
			if mode == "unknown" {
				hook.after = func(cmds []goredis.Cmder) error { cmds[1].SetErr(io.ErrUnexpectedEOF); return io.ErrUnexpectedEOF }
			}
			if mode == "cancel" {
				hook.after = func([]goredis.Cmder) error { cancel(); return nil }
			}
			n, err := st.ExecuteUpdate(ctx)
			want := int64(count)
			bad := mode == "collision" || mode == "unknown" || mode == "cancel" || mode == "queue_error"
			if bad {
				want = unmanagedInsertPipelineRows
				if mode != "cancel" {
					want--
				}
			}
			if mode == "queue_error" {
				want = 0
			}
			if n != want || (err != nil) != bad {
				t.Fatalf("n=%d want=%d error=%v", n, want, err)
			}
			wantTx := 1
			if mode == "mixed" || mode == "single" || mode == "standard" {
				wantTx = 0
			}
			if hook.transactions != wantTx {
				t.Fatalf("transactions=%d want=%d", hook.transactions, wantTx)
			}
			if bad {
				assertUnmanagedAcknowledged(t, err, want)
				if hook.batches != 1 || f.raw.Exists(f.h.ctx, rows[count-1][0].(string)).Val() != 0 {
					t.Fatal("replayed or continued after failed batch")
				}
			}
			if input.batches.Load() != 1 || input.releases.Load() != 1 {
				t.Fatal("input ownership changed")
			}
			if mode == "queue_error" {
				if f.raw.Exists(f.h.ctx, rows[0][0].(string)).Val() != 0 {
					t.Fatal("queue error mutated source")
				}
				return
			}
			if got := f.raw.HGet(f.h.ctx, rows[0][0].(string), "payload").Val(); got != "a"+string([]byte{0, 31})+"z" {
				t.Fatalf("binary payload changed: %q", got)
			}
			if mode == "collision" {
				if f.raw.HGet(f.h.ctx, rows[1][0].(string), "n").Val() != "99" || f.raw.HGet(f.h.ctx, rows[1][0].(string), "unknown").Val() != "keep" {
					t.Fatal("overwrote collision")
				}
			} else if count > 1 && f.raw.HExists(f.h.ctx, rows[1][0].(string), "payload").Val() {
				t.Fatal("NULL stored as a field")
			}
		})
	}
}

func TestUnmanagedSourceInsertTransaction(t *testing.T) {
	h, raw, _ := newSnapshotHarnessOptions(t, true, false, map[string]string{OptionStringArrowProfile: "fastest", OptionStringBackend: "native"})
	keys := make([]string, unmanagedInsertPipelineRows+1)
	values := make([]int64, len(keys))
	for i := range keys {
		keys[i] = fmt.Sprintf("new:{source_insert}:%d", i)
		values[i] = 9007199254740993 + int64(i)
	}
	st, input := unmanagedArrowInput(t, h, "public", adbc.OptionValueIngestModeCreate, keys, values)
	setUnmanagedSource(t, h, st, "new:{source_insert}:", "new_idx", nil)
	hook := &sourceInsertObserver{}
	addTestHook(st.(*statementImpl).conn.store.client, hook)
	n, err := st.ExecuteUpdate(h.ctx)
	if err != nil || n != int64(len(keys)) || hook.transactions != 1 || hook.batches != 2 {
		t.Fatalf("n=%d transactions=%d batches=%d err=%v", n, hook.transactions, hook.batches, err)
	}
	if input.batches.Load() != 1 {
		t.Fatal("unmanaged input replayed")
	}
	for i, key := range keys {
		if got, err := raw.HGet(h.ctx, key, "n").Int64(); err != nil || got != values[i] {
			t.Fatalf("key %s: %d %v", key, got, err)
		}
		if raw.HExists(h.ctx, key, rowIDField).Val() {
			t.Fatal("stored managed row identity in source")
		}
	}
}
