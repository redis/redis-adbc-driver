// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

type snapshotLeaseProofReplies struct {
	batches, direct       int
	wires                 [][]any
	valid                 int64
	validErr, pipelineErr error
	manifest              string
}

func (h *snapshotLeaseProofReplies) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *snapshotLeaseProofReplies) reply(cmd goredis.Cmder) error {
	switch c := cmd.(type) {
	case *goredis.StringCmd:
		c.SetVal(h.manifest)
	case *goredis.IntCmd:
		c.SetVal(0)
	case onceCmd:
		if !c.NoRetry() {
			panic("lease can retry")
		}
		h.wires = append(h.wires, append([]any(nil), c.Args()...))
		if c.Args()[0] == "FCALL" && h.validErr != nil {
			c.SetErr(h.validErr)
			return h.validErr
		}
		c.SetVal(h.valid)
	default:
		panic("unexpected lease proof reply type")
	}
	return nil
}
func (h *snapshotLeaseProofReplies) ProcessHook(_ goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, c goredis.Cmder) error { h.direct++; return h.reply(c) }
}
func (h *snapshotLeaseProofReplies) ProcessPipelineHook(_ goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(_ context.Context, cs []goredis.Cmder) error {
		h.batches++
		var first error
		for _, c := range cs {
			if err := h.reply(c); first == nil {
				first = err
			}
		}
		if h.pipelineErr != nil {
			return h.pipelineErr
		}
		return first
	}
}
func snapshotLeaseProofFixture(t *testing.T, reader bool) (*store, context.Context, *snapshotPin, *snapshotLeaseProofReplies) {
	t.Helper()
	h := &snapshotLeaseProofReplies{valid: 1, manifest: `{"state":"committed","metadata_keys":0,"metadata_buckets":0}`}
	c := goredis.NewClient(&goredis.Options{Addr: "unused.invalid:1"})
	c.AddHook(h)
	t.Cleanup(func() { _ = c.Close() })
	s := &store{client: c, snapshots: true, restrictedReader: reader, readerNamespace: snapshotReaderNamespace("unit")}
	pin := &snapshotPin{store: s, token: strings.Repeat("a", 32), root: strings.Repeat("b", 32)}
	ctx := context.WithValue(context.Background(), snapshotContextKey{}, &snapshotScope{id: pin.root, store: s, pin: pin})
	return s, ctx, pin, h
}
func TestSnapshotAcquireProofQueuesUnchangedLeaseCommand(t *testing.T) {
	for _, reader := range []bool{false, true} {
		t.Run(map[bool]string{false: "ordinary", true: "reader"}[reader], func(t *testing.T) {
			s, ctx, pin, h := snapshotLeaseProofFixture(t, reader)
			if err := pin.control(ctx, "valid", "").Err(); err != nil {
				t.Fatal(err)
			}
			baseline := h.wires[0]
			h.wires = nil
			h.direct = 0
			if err := s.validateSnapshotRead(ctx); err != nil {
				t.Fatal(err)
			}
			if h.batches != 1 || h.direct != 0 || len(h.wires) != 1 {
				t.Fatal("proof did not share one pipeline", h.batches, h.direct, len(h.wires))
			}
			if !reflect.DeepEqual(baseline, h.wires[0]) {
				t.Fatal("queued validation changed keys/arguments")
			}
		})
	}
}
func TestSnapshotAcquireProofRejectsUncertainOrExpiredLease(t *testing.T) {
	for _, kind := range []string{"expired", "reply_loss", "digest_plus_loss", "local_loss", "manifest_before_digest"} {
		t.Run(kind, func(t *testing.T) {
			s, ctx, pin, h := snapshotLeaseProofFixture(t, false)
			want := "statement snapshot expired"
			switch kind {
			case "expired":
				h.valid = 0
			case "reply_loss":
				h.pipelineErr = io.ErrUnexpectedEOF
				want = "unexpected EOF"
			case "digest_plus_loss":
				h.validErr = controlScriptNativeError("NOSCRIPT missing digest")
				h.pipelineErr = io.ErrUnexpectedEOF
				want = "unexpected EOF"
			case "local_loss":
				pin.err = io.ErrUnexpectedEOF
				want = "unexpected EOF"
			case "manifest_before_digest":
				h.manifest = "{"
				h.validErr = controlScriptNativeError("NOSCRIPT missing digest")
				want = "invalid snapshot metadata manifest"
			}
			err := s.validateSnapshotRead(ctx)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatal("invalid lease proof accepted or original error hidden", err)
			}
			if h.direct != 0 {
				t.Fatal("uncertain/refused proof replayed", h.direct)
			}
			if kind == "local_loss" && h.batches != 0 {
				t.Fatal("lost local lease reached Redis")
			}
		})
	}
}
func TestSnapshotAcquireProofDoesNotReplayRefusals(t *testing.T) {
	for _, failure := range []error{controlScriptNativeError("ERR Function not found"), controlScriptNativeError("NOPERM fcall")} {
		s, ctx, _, h := snapshotLeaseProofFixture(t, false)
		h.validErr = failure
		if err := s.validateSnapshotRead(ctx); err == nil {
			t.Fatal("refused function accepted")
		}
		if h.batches != 1 || h.direct != 0 || len(h.wires) != 1 || h.wires[0][0] != "FCALL" {
			t.Fatal("refused function replayed", h.wires)
		}
	}
}

func TestSnapshotNegativeLeaseProofPreservesCallerStop(t *testing.T) {
	pin := &snapshotPin{}
	cancelledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	deadlineCtx := newExpiringContext(t.Context())
	deadlineCtx.expire()
	for _, test := range []struct {
		ctx    context.Context
		status adbc.Status
	}{
		{cancelledCtx, adbc.StatusCancelled},
		{deadlineCtx, adbc.StatusTimeout},
	} {
		reply := goredis.NewCmd(test.ctx, "lease proof")
		reply.SetVal(int64(0))
		if err := pin.validReply(test.ctx, reply); !isStatus(err, test.status) || sqlState(err) != stateQueryCanceled {
			t.Fatalf("want %s/57014 after a negative lease proof, got %v", test.status, err)
		}
	}
}
