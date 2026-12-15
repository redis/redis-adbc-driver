// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"io"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

type insertLimitsHook struct {
	calls int
	reply []any
	err   error
}

func (*insertLimitsHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (*insertLimitsHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}
func (h *insertLimitsHook) ProcessHook(goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, cmd goredis.Cmder) error {
		h.calls++
		if cmd.Name() != "arrow.hinsert.limits" {
			panic("unexpected command")
		}
		cmd.(interface{ SetVal(any) }).SetVal(h.reply)
		cmd.SetErr(h.err)
		return h.err
	}
}

func TestArrowInsertBatchNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply []any
		err   error
		want  int
		fail  bool
	}{
		{"clamp", []any{int64(1), int64(512), int64(1 << 20), int64(65536)}, nil, 512, false},
		{"requested", []any{int64(1), int64(8192), int64(1 << 20), int64(65536)}, nil, 1024, false},
		{"old", nil, directRedisError("ERR unknown command 'ARROW.HINSERT.LIMITS'"), 128, false},
		{"optional_acl", nil, directRedisError("NOPERM no permissions to run the 'arrow.hinsert.limits' command"), 128, false},
		{"key_acl", nil, directRedisError("NOPERM no permissions to access a key"), 0, true},
		{"lost_reply", nil, io.EOF, 0, true},
		{"joined", nil, errors.Join(directRedisError("ERR unknown command 'ARROW.HINSERT.LIMITS'"), io.EOF), 0, true},
		{"short", []any{int64(1), int64(512)}, nil, 0, true},
		{"version", []any{int64(2), int64(512), int64(1 << 20), int64(65536)}, nil, 0, true},
		{"zero", []any{int64(1), int64(0), int64(1 << 20), int64(65536)}, nil, 0, true},
		{"excess", []any{int64(1), int64(8193), int64(1 << 20), int64(65536)}, nil, 0, true},
		{"bytes", []any{int64(1), int64(512), int64(2 << 20), int64(65536)}, nil, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &insertLimitsHook{reply: tc.reply, err: tc.err}
			d := newDirectRedisClient(nil, timeouts{})
			d.insertLimits = true
			d.AddHook(h)
			s := &store{client: d, arrowInsertBatchRows: 1024}
			n, b, err := s.arrowInsertLimits(t.Context(), &tableMeta{}, "{batch}:1", 3, d.insertLimits)
			if (err != nil) != tc.fail || !tc.fail && (n != tc.want || b != 1<<20) || h.calls != 1 {
				t.Fatalf("rows=%d bytes=%d err=%v calls=%d", n, b, err, h.calls)
			}
		})
	}
	for _, requested := range []int{1, 128, 8192} {
		d := newDirectRedisClient(nil, timeouts{})
		s := &store{client: d, arrowInsertBatchRows: requested}
		n, _, err := s.arrowInsertLimits(t.Context(), &tableMeta{}, "{batch}:1", 3, d.insertLimits)
		if err != nil || n != min(requested, 128) {
			t.Fatalf("legacy rows=%d err=%v", n, err)
		}
	}
}

func TestArrowInsertBatchOptions(t *testing.T) {
	d := &databaseImpl{}
	for _, value := range []string{"auto", "1", "128", "512", "8192"} {
		if err := d.SetOption(t.Context(), OptionStringArrowInsertBatchRows, value); err != nil {
			t.Fatal(err)
		}
		got, err := d.GetOption(t.Context(), OptionStringArrowInsertBatchRows)
		if err != nil || got != value {
			t.Fatalf("database %s %v", got, err)
		}
		c := &connectionImpl{store: &store{}}
		if err := c.SetOption(t.Context(), OptionStringArrowInsertBatchRows, value); err != nil {
			t.Fatal(err)
		}
		got, err = c.GetOption(t.Context(), OptionStringArrowInsertBatchRows)
		if err != nil || got != value {
			t.Fatalf("connection %s %v", got, err)
		}
	}
	for _, value := range []string{"", "0", "-1", "8193", "1.5", "AUTO"} {
		if _, err := parseArrowInsertBatchRows(value); err == nil {
			t.Fatalf("accepted %q", value)
		}
	}
	s := &store{}
	if s.requestedArrowInsertRows() != fastestArrowInsertBatchRows {
		t.Fatal("automatic fastest default")
	}
	s.standardArrowProfile = true
	if s.requestedArrowInsertRows() != 128 {
		t.Fatal("standard changed")
	}
	s.arrowInsertBatchRows = 512
	if s.requestedArrowInsertRows() != 512 {
		t.Fatal("override ignored")
	}
	if s.liveExecutionStore(t.Context()).arrowInsertBatchRows != 512 {
		t.Fatal("live execution lost the connection's batch setting")
	}
}

func TestArrowInsertBatchCapabilityIndependent(t *testing.T) {
	for _, available := range []bool{false, true} {
		for _, limit := range []int{47, 48} {
			h := &arrowModuleCapabilityReplies{insertLimits: available, optionalLimit: limit}
			d := newDirectRedisClient(nil, timeouts{})
			d.AddHook(h)
			if err := checkArrowModule(t.Context(), d); err != nil {
				t.Fatal(err)
			}
			if d.insertLimits != (available && limit >= 48) || h.optionalCommands[47] != arrowInsertLimitsCommand {
				t.Fatal("independent insert capability lost")
			}
		}
	}
}
