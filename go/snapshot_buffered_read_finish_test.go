// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

type bufferedReadFinishClient struct {
	goredis.UniversalClient
	mu    sync.Mutex
	calls []string
	reply func(context.Context, string) (any, error)
}

func (c *bufferedReadFinishClient) Process(ctx context.Context, cmd goredis.Cmder) error {
	args := cmd.Args()
	op := fmt.Sprint(args[1])
	if op == snapshotControlDigest {
		op = fmt.Sprint(args[3+args[2].(int)])
	}
	c.mu.Lock()
	c.calls = append(c.calls, op)
	c.mu.Unlock()
	value, err := c.reply(ctx, op)
	cmd.(onceCmd).SetVal(value) // terminal work must never be replayable
	cmd.SetErr(err)
	return err
}

func (c *bufferedReadFinishClient) expectCalls(t *testing.T, want ...string) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if !reflect.DeepEqual(c.calls, want) {
		t.Fatalf("calls = %v, want %v", c.calls, want)
	}
}

func bufferedReadFinishTestPin(t *testing.T, ctx context.Context, reply func(context.Context, string) (any, error)) (context.Context, *snapshotPin, *bufferedReadFinishClient, chan time.Time) {
	t.Helper()
	t.Setenv("REDIS_ARROW_FUSE_BUFFERED_READ_FINISH", "1")
	client := &bufferedReadFinishClient{reply: reply}
	s := &store{client: client, bufferedReadFinish: true}
	p := &snapshotPin{ctx: ctx, store: s, root: "root", token: "token", ordinaryRead: true, stop: make(chan struct{}), done: make(chan struct{})}
	sctx := context.WithValue(ctx, snapshotContextKey{}, &snapshotScope{id: p.root, store: s, pin: p})
	ticks := make(chan time.Time)
	go p.heartbeatTicks(ticks)
	t.Cleanup(p.release)
	return sctx, p, client, ticks
}

func TestBufferedSnapshotReadFinishAcknowledgement(t *testing.T) {
	combined := snapshotBufferedReadFinishFunction
	for _, tc := range []struct {
		name  string
		value any
		err   error
		want  string
		calls []string
	}{
		{"retired", int64(1), nil, "", []string{combined}},
		{"expired", int64(0), nil, "snapshot expired", []string{combined, "release"}},
		{"cleanup refused", int64(2), nil, "", []string{combined, "release"}},
		{"malformed", "1", nil, "invalid buffered read snapshot acknowledgement", []string{combined, "release"}},
		{"timeout", nil, context.DeadlineExceeded, "deadline exceeded", []string{combined, "release"}},
		{"lost", nil, io.ErrUnexpectedEOF, "unexpected EOF", []string{combined, "release"}},
		{"absent", nil, directRedisError("ERR Function not found"), "", []string{combined, "valid", "release"}},
		{"uncertain absence", nil, errors.Join(io.ErrUnexpectedEOF, directRedisError("ERR Function not found")), "unexpected EOF", []string{combined, "release"}},
		{"proof denied", nil, directRedisError("NOPERM HGET"), "NOPERM HGET", []string{combined, "release"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, p, client, _ := bufferedReadFinishTestPin(t, context.Background(), func(_ context.Context, op string) (any, error) {
				if op == combined {
					return tc.value, tc.err
				}
				return int64(1), nil
			})
			used, err := p.tryFinishBufferedRead(ctx, &SelectStmt{}, execResult{isQuery: true}, false)
			if !used || (tc.want == "" && err != nil) || (tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want))) {
				t.Fatalf("used=%v err=%v, expected %q", used, err, tc.want)
			}
			p.release()
			client.expectCalls(t, tc.calls...)
		})
	}
}

func TestBufferedSnapshotReadFinishOwnership(t *testing.T) {
	tests := []struct {
		name string
		edit func(*snapshotPin, *snapshotScope)
	}{
		{"writer", func(p *snapshotPin, _ *snapshotScope) { p.ordinaryRead = false }},
		{"writer scope", func(_ *snapshotPin, s *snapshotScope) { s.write = true }},
		{"unsupported", func(p *snapshotPin, _ *snapshotScope) { p.store.bufferedReadFinish = false }},
		{"restricted", func(p *snapshotPin, _ *snapshotScope) { p.store.restrictedReader = true }},
		{"reader pin", func(p *snapshotPin, _ *snapshotScope) { p.reader = true }},
		{"shared", func(p *snapshotPin, _ *snapshotScope) { p.shared = &sharedReadView{} }},
		{"partition", func(_ *snapshotPin, s *snapshotScope) { s.partition = true }},
		{"maintenance", func(_ *snapshotPin, s *snapshotScope) { s.maintenance = true }},
		{"retained operation", func(_ *snapshotPin, s *snapshotScope) { s.operation = true }},
		{"borrowed", func(_ *snapshotPin, s *snapshotScope) { s.pin = nil }},
		{"other root", func(_ *snapshotPin, s *snapshotScope) { s.id = "different" }},
		{"materialized", func(p *snapshotPin, _ *snapshotScope) { p.materialized = true }},
		{"workspace", func(p *snapshotPin, _ *snapshotScope) { p.workspace = "different" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Exclusion checks involve no I/O or active heartbeat ownership.
			t.Setenv("REDIS_ARROW_FUSE_BUFFERED_READ_FINISH", "1")
			s := &store{bufferedReadFinish: true}
			p := &snapshotPin{store: s, ordinaryRead: true, root: "root"}
			scope := &snapshotScope{id: p.root, store: s, pin: p}
			tc.edit(p, scope)
			ctx := context.WithValue(context.Background(), snapshotContextKey{}, scope)
			if used, err := p.tryFinishBufferedRead(ctx, &SelectStmt{}, execResult{isQuery: true}, false); used || err != nil {
				t.Fatalf("ineligible owner tried to finish: %v %v", used, err)
			}
		})
	}
	ctx, pin, client, _ := bufferedReadFinishTestPin(t, context.Background(), func(context.Context, string) (any, error) { return int64(1), nil })
	for _, candidate := range []struct {
		stmt   Stmt
		result execResult
		write  bool
	}{
		{&SelectStmt{}, execResult{isQuery: true, stream: &streamReader{}}, false},
		{&SelectStmt{}, execResult{}, false},
		{&SelectStmt{}, execResult{isQuery: true}, true},
		{&ShowStmt{}, execResult{isQuery: true}, false},
	} {
		if used, err := pin.tryFinishBufferedRead(ctx, candidate.stmt, candidate.result, candidate.write); used || err != nil {
			t.Fatalf("ineligible statement tried to finish: %v %v", used, err)
		}
	}
	pin.release()
	client.expectCalls(t, "release")
}

type bufferedReadFinishWire struct {
	pointStageHook
	finish, release int
	token           string
}

func (h *bufferedReadFinishWire) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		args := cmd.Args()
		if h.active.Load() && len(args) >= 3 && strings.EqualFold(fmt.Sprint(args[0]), "fcall") {
			h.mu.Lock()
			switch args[1] {
			case snapshotBufferedReadFinishFunction:
				h.finish++
				h.token = fmt.Sprint(args[len(args)-2])
			case snapshotControlDigest:
				if args[3+args[2].(int)] == "release" {
					h.release++
				}
			}
			h.mu.Unlock()
		}
		return next(ctx, cmd)
	}
}

func TestBufferedSnapshotReadFinishSoftware(t *testing.T) {
	t.Setenv("REDIS_ARROW_FUSE_BUFFERED_READ_FINISH", "1")
	h, raw, _ := newSnapshotHarnessMode(t, false, false)
	h.exec("CREATE TABLE buffered_finish(v BIGINT)")
	h.exec("INSERT INTO buffered_finish VALUES (2),(5)")
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	s := st.(*statementImpl).conn.store
	_ = st.Close(h.ctx)
	if !s.bufferedReadFinish {
		t.Fatal("expected optional Redis Function on the disposable Software endpoint")
	}
	leaseCall := func(token, root string, want int64) {
		t.Helper()
		value, err := once(h.ctx, s.client, snapshotBufferedReadFinishArgs(token, root)...).Result()
		if err != nil || value != want {
			t.Fatalf("lease proof = %v, %v, expected %d", value, err, want)
		}
	}
	for _, writing := range []bool{false, true} {
		_, pin, err := s.acquireSnapshot(h.ctx, writing)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pin.release)
		leaseCall(pin.token, pin.root+"different", 0)
		if writing {
			leaseCall(pin.token, pin.root, 0)
		}
		if exists, err := raw.HExists(h.ctx, snapshotCatalogKey, "p:"+pin.token).Result(); err != nil || !exists {
			t.Fatalf("rejected read proof removed the pin: %v %v", exists, err)
		}
		pin.release()
		leaseCall(pin.token, pin.root, 0)
	}

	hook := &bufferedReadFinishWire{}
	addTestHook(s.client, hook)
	hook.active.Store(true)
	h.expectRows("SELECT SUM(v) FROM buffered_finish", "7")
	hook.active.Store(false)
	hook.mu.Lock()
	finish, release, token := hook.finish, hook.release, hook.token
	hook.mu.Unlock()
	if finish != 1 || release != 0 || token == "" {
		t.Fatalf("terminal operations: finish=%d, release=%d", finish, release)
	}
	if exists, err := raw.HExists(h.ctx, snapshotCatalogKey, "p:"+token).Result(); err != nil || exists {
		t.Fatalf("completed read pin still exists: %v %v", exists, err)
	}
}

func TestBufferedSnapshotReadFinishConcurrentClose(t *testing.T) {
	for _, cancelRead := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelRead), func(t *testing.T) {
			parent, cancel := context.WithCancel(context.Background())
			defer cancel()
			entered, resume := make(chan struct{}), make(chan struct{})
			ctx, p, client, _ := bufferedReadFinishTestPin(t, parent, func(ctx context.Context, op string) (any, error) {
				if op == "release" && ctx.Err() != nil {
					return nil, errors.New("cleanup inherited statement cancellation")
				}
				if op != snapshotBufferedReadFinishFunction {
					return int64(1), nil
				}
				close(entered)
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-resume:
					return int64(1), nil
				}
			})
			result := make(chan error, 1)
			go func() {
				used, err := p.tryFinishBufferedRead(ctx, &SelectStmt{}, execResult{isQuery: true}, false)
				if !used {
					err = errors.New("terminal function was not attempted")
				}
				result <- err
			}()
			select {
			case <-entered:
			case <-time.After(time.Second):
				cancel()
				t.Fatal("terminal function was not called")
			}
			var closers sync.WaitGroup
			for range 4 {
				closers.Add(1)
				go func() { defer closers.Done(); p.release() }()
			}
			if cancelRead {
				cancel()
			} else {
				close(resume)
			}
			err := <-result
			closers.Wait()
			if cancelRead {
				if err == nil || !strings.Contains(err.Error(), "context canceled") {
					t.Fatalf("canceled read result: %v", err)
				}
				client.expectCalls(t, snapshotBufferedReadFinishFunction, "release")
			} else {
				if err != nil {
					t.Fatal(err)
				}
				client.expectCalls(t, snapshotBufferedReadFinishFunction)
			}
		})
	}
}

func TestBufferedSnapshotReadFinishDuringRenewal(t *testing.T) {
	entered, resume := make(chan struct{}), make(chan struct{})
	ctx, p, client, ticks := bufferedReadFinishTestPin(t, context.Background(), func(_ context.Context, op string) (any, error) {
		if op == "renew" {
			close(entered)
			<-resume
		}
		return int64(1), nil
	})
	defer close(resume)
	heartbeatTestTick(t, p, ticks)
	<-entered
	if used, err := p.tryFinishBufferedRead(ctx, &SelectStmt{}, execResult{isQuery: true}, false); used || err != nil {
		t.Fatalf("finish interleaved with renewal: %v %v", used, err)
	}
	if err := p.valid(ctx); err != nil {
		t.Fatal(err)
	}
	client.expectCalls(t, "renew", "valid")
}

func TestBufferedSnapshotReadFinishInstallation(t *testing.T) {
	probe := snapshotBufferedReadFinishProbe
	missing := directRedisError("ERR Function not found")
	for _, tc := range []struct {
		name       string
		firstProbe error
		loadErr    error
		available  bool
		calls      []string
	}{
		{"installed", nil, nil, true, []string{probe}},
		{"load", missing, nil, true, []string{probe, "LOAD", probe}},
		{"concurrent load", missing, directRedisError("ERR Library '" + snapshotBufferedReadFinishLibrary + "' already exists"), true, []string{probe, "LOAD", probe}},
		{"denied load", missing, directRedisError("NOPERM FUNCTION LOAD"), false, []string{probe, "LOAD"}},
		{"lost load reply", missing, io.ErrUnexpectedEOF, false, []string{probe, "LOAD"}},
		{"denied probe", directRedisError("NOPERM FCALL_RO"), nil, false, []string{probe}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			probes := 0
			c := &bufferedReadFinishClient{reply: func(_ context.Context, op string) (any, error) {
				if op == "LOAD" {
					return nil, tc.loadErr
				}
				probes++
				if probes == 1 {
					return int64(1), tc.firstProbe
				}
				return int64(1), nil
			}}
			if got := installSnapshotBufferedReadFinish(context.Background(), c); got != tc.available {
				t.Fatalf("available = %v, want %v", got, tc.available)
			}
			c.expectCalls(t, tc.calls...)
		})
	}
}
