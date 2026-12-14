// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// Serves FT.INFO from a script of gc_stats.total_cycles values (the last one
// repeats) and refuses every other command, so no Redis is needed.
type flexIndexGCHook struct {
	mu     sync.Mutex
	cycles []int64
	err    error
	calls  []string
	after  func()
}

func (*flexIndexGCHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (*flexIndexGCHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}
func (h *flexIndexGCHook) ProcessHook(goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, cmd goredis.Cmder) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.calls = append(h.calls, cmd.Name())
		if h.after != nil {
			defer h.after()
		}
		if cmd.Name() != "ft.info" {
			err := errors.New("unexpected command " + cmd.Name())
			cmd.SetErr(err)
			return err
		}
		if h.err != nil {
			cmd.SetErr(h.err)
			return h.err
		}
		n := h.cycles[0]
		if len(h.cycles) > 1 {
			h.cycles = h.cycles[1:]
		}
		cmd.(interface{ SetVal(any) }).SetVal(map[any]any{"num_docs": int64(2_000_000), "gc_stats": map[any]any{"total_cycles": n, "bytes_collected": int64(0)}})
		return nil
	}
}

func (h *flexIndexGCHook) commands() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...)
}

func flexIndexGCStore(t *testing.T, flex bool, hook *flexIndexGCHook) *store {
	t.Helper()
	client := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1", MaxRetries: -1})
	client.AddHook(hook)
	t.Cleanup(func() { _ = client.Close() })
	poll := flexIndexGCPoll
	flexIndexGCPoll = time.Millisecond
	t.Cleanup(func() { flexIndexGCPoll = poll })
	return &store{client: client, flex: flex}
}

var flexIndexGCReady = indexInfo{numDocs: 2_000_000, gcCycles: 1, gcKnown: true}

// #809: the wait ends at the first FT.INFO whose completed-cycle count exceeds
// the one at readiness, and the caller then rechecks readiness.
func TestFlexIndexGCWaitEndsAfterNextCycle(t *testing.T) {
	hook := &flexIndexGCHook{cycles: []int64{1, 1, 2}}
	s := flexIndexGCStore(t, true, hook)
	polled, err := s.awaitFlexIndexGCCycle(context.Background(), "idx", 2_000_000, flexIndexGCReady)
	if err != nil || !polled {
		t.Fatalf("polled %v, err %v; want a completed wait", polled, err)
	}
	if got := hook.commands(); len(got) != 3 {
		t.Fatalf("commands %v; want three FT.INFO polls", got)
	}
}

// RAM mode, small outputs and replies without gc_stats never wait or poll.
func TestFlexIndexGCWaitSkips(t *testing.T) {
	for name, tc := range map[string]struct {
		flex  bool
		count int64
		info  indexInfo
	}{
		"ram":         {false, 2_000_000, flexIndexGCReady},
		"small":       {true, flexIndexGCWaitRows - 1, flexIndexGCReady},
		"no gc_stats": {true, 2_000_000, indexInfo{numDocs: 2_000_000}},
	} {
		t.Run(name, func(t *testing.T) {
			hook := &flexIndexGCHook{cycles: []int64{1}}
			s := flexIndexGCStore(t, tc.flex, hook)
			polled, err := s.awaitFlexIndexGCCycle(context.Background(), "idx", tc.count, tc.info)
			if err != nil || polled || len(hook.commands()) != 0 {
				t.Fatalf("polled %v, err %v, commands %v; want no wait", polled, err, hook.commands())
			}
		})
	}
}

// The wait leaves the reserve before the statement deadline for the proof and
// publication, and reaching that bound is not an error.
func TestFlexIndexGCWaitKeepsDeadlineReserve(t *testing.T) {
	hook := &flexIndexGCHook{cycles: []int64{1}}
	s := flexIndexGCStore(t, true, hook)
	ctx, cancel := context.WithTimeout(context.Background(), flexIndexGCWaitReserve-time.Second)
	defer cancel()
	if polled, err := s.awaitFlexIndexGCCycle(ctx, "idx", 2_000_000, flexIndexGCReady); err != nil || polled || len(hook.commands()) != 0 {
		t.Fatalf("polled %v, err %v, commands %v; want no wait inside the reserve", polled, err, hook.commands())
	}

	ctx, cancel = context.WithTimeout(context.Background(), flexIndexGCWaitReserve+50*time.Millisecond)
	defer cancel()
	start := time.Now()
	polled, err := s.awaitFlexIndexGCCycle(ctx, "idx", 2_000_000, flexIndexGCReady)
	if err != nil || !polled || ctx.Err() != nil {
		t.Fatalf("polled %v, err %v, ctx %v; want a bounded wait that ends before the deadline", polled, err, ctx.Err())
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("waited %v past the reserve bound", elapsed)
	}
}

// Cancellation is the only error. Any other FT.INFO outcome ends the wait with
// one poll; the readiness loop classifies it rather than the wait retrying.
func TestFlexIndexGCWaitCancellationAndErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	hook := &flexIndexGCHook{cycles: []int64{1}}
	hook.after = func() {
		if len(hook.calls) == 2 {
			cancel()
		}
	}
	s := flexIndexGCStore(t, true, hook)
	if _, err := s.awaitFlexIndexGCCycle(ctx, "idx", 2_000_000, flexIndexGCReady); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v; want cancellation", err)
	}

	hook = &flexIndexGCHook{cycles: []int64{1}, err: errors.New("LOADING index unavailable")}
	s = flexIndexGCStore(t, true, hook)
	polled, err := s.awaitFlexIndexGCCycle(context.Background(), "idx", 2_000_000, flexIndexGCReady)
	if err != nil || !polled || len(hook.commands()) != 1 {
		t.Fatalf("polled %v, err %v, commands %v; want one poll and no error", polled, err, hook.commands())
	}
}

func TestIndexInfoGCStats(t *testing.T) {
	for name, reply := range map[string]any{
		"resp3": map[any]any{"gc_stats": map[any]any{"total_cycles": int64(2)}},
		"resp2": []any{"gc_stats", []any{"bytes_collected", "0", "total_cycles", "2"}},
	} {
		if info := indexInfoOf(reply); !info.gcKnown || info.gcCycles != 2 {
			t.Fatalf("%s: %+v; want two completed cycles", name, info)
		}
	}
	if info := indexInfoOf(map[any]any{"num_docs": int64(1)}); info.gcKnown {
		t.Fatalf("reply without gc_stats reported cycles: %+v", info)
	}
}
