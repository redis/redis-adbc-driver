// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

type smallJoinSequenceReplies struct {
	smallJoinSearchReplies
	key       string
	commands  []string
	reads     int
	firstErr  error
	secondErr error
}

func (h *smallJoinSequenceReplies) ProcessHook(_ goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, cmd goredis.Cmder) error {
		switch cmd.Name() {
		case "get":
			h.commands = append(h.commands, "get")
			h.reads++
			c, ok := cmd.(*goredis.StringCmd)
			if !ok || !reflect.DeepEqual(cmd.Args(), []any{"get", h.key}) {
				return errors.New("unexpected native row sequence command")
			}
			err := h.firstErr
			if h.reads == 2 {
				err = h.secondErr
			}
			c.SetVal("40")
			c.SetErr(err)
			return err
		case "ft.search":
			q, ok := cmd.(onceCmd)
			if !ok || q.Args()[1] != "idx" {
				return errors.New("unexpected native candidate Search command")
			}
			if q.Args()[4] != "SORTBY" {
				h.commands = append(h.commands, "unsorted")
				q.SetVal(h.reply)
				return nil
			}
			switch q.Args()[2] {
			case "(@flag:[1 1]) @" + rowIDField + ":[(0 40]":
				h.commands = append(h.commands, "window")
				q.SetVal([]any{int64(1), "fact:1"})
			case "(@flag:[1 1]) @" + rowIDField + ":[(40 +inf]":
				h.commands = append(h.commands, "tail")
				q.SetVal([]any{int64(0)})
			case "@flag:[1 1]":
				h.commands = append(h.commands, "open")
				q.SetVal([]any{int64(1), "fact:1"})
			default:
				err := errors.New("unexpected candidate window bound")
				q.SetErr(err)
				return err
			}
			return nil
		}
		return errors.New("unexpected Redis command")
	}
}

func TestSmallJoinCompleteCandidateSequenceDeferral(t *testing.T) {
	const denied = directRedisError("NOPERM this user has no permissions to access the sequence")
	for _, tc := range []struct {
		name, option     string
		wire             []string
		reply            any
		first, second    error
		avoided, fetched int64
		wantError        string
	}{
		{name: "off", option: "0", reply: []any{int64(1), "fact:1"}, wire: []string{"get", "get", "unsorted"}},
		{name: "complete", option: "1", reply: []any{int64(1), "fact:1"}, wire: []string{"get", "unsorted"}, avoided: 1},
		{name: "incomplete", option: "1", reply: []any{int64(2), "fact:1"}, wire: []string{"get", "unsorted", "get", "window", "tail"}, fetched: 1},
		{name: "bound unavailable", option: "1", reply: []any{int64(2), "fact:1"}, second: denied, wire: []string{"get", "unsorted", "get", "open"}, fetched: 1},
		{name: "readiness denied", option: "1", first: denied, wire: []string{"get"}},
		{name: "partial warning", option: "1", reply: map[string]any{"warning": []any{"partial"}}, wire: []string{"get", "unsorted"}, wantError: "partial-result warning"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(smallJoinDeferredSequenceOption, tc.option)
			count := int64(3)
			meta := &tableMeta{Name: "known", Schema: defaultSchema, KeyPrefix: "fact:", IndexName: "idx", SnapshotRows: &count, SnapshotOverlay: true}
			hook := &smallJoinSequenceReplies{
				smallJoinSearchReplies: smallJoinSearchReplies{reply: tc.reply, directory: count},
				key:                    seqKey(meta.Schema, meta.Name), firstErr: tc.first, secondErr: tc.second,
			}
			client := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1", Username: "known-role"})
			client.AddHook(hook)
			t.Cleanup(func() { _ = client.Close() })
			store := &store{client: client}
			e := &executor{store: store}
			root := snapshotID()
			ctx := context.WithValue(context.Background(), snapshotContextKey{}, &snapshotScope{
				store: store, id: root, pin: &snapshotPin{store: store, root: root},
			})
			m := &arrowHashScanMetrics{}
			ctx = context.WithValue(ctx, arrowHashScanMetricsKey{}, m)
			ready := e.snapshotIndexable(ctx, meta)
			if ready != (tc.first == nil) {
				t.Fatalf("native key authorization changed indexed readiness: %v", ready)
			}
			if ready {
				d := newSnapshotCandidateScan(ctx, store, meta, "@flag:[1 1]", nil, 8, true)
				_, keys, err := d.nextKeys(ctx)
				if tc.wantError != "" {
					if err == nil || !strings.Contains(err.Error(), tc.wantError) {
						t.Fatalf("candidate error=%v want %q", err, tc.wantError)
					}
				} else {
					if err != nil || !reflect.DeepEqual(keys, []string{"fact:1"}) {
						t.Fatalf("candidate keys=%v err=%v", keys, err)
					}
					if _, _, err := d.nextKeys(ctx); !errors.Is(err, io.EOF) || len(hook.checks) != 1 {
						t.Fatalf("snapshot directory check did not run: %v %v", hook.checks, err)
					}
				}
			}
			if !reflect.DeepEqual(hook.commands, tc.wire) || m.smallJoinSequenceAvoided.Load() != tc.avoided ||
				m.smallJoinSequenceFallback.Load() != tc.fetched {
				t.Fatalf("dispatches=%v want %v avoided=%d fetched=%d", hook.commands, tc.wire,
					m.smallJoinSequenceAvoided.Load(), m.smallJoinSequenceFallback.Load())
			}
		})
	}
}
