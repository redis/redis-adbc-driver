// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

type insertLimitsHook struct {
	calls int
	reply any
	err   error
}

func (*insertLimitsHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (*insertLimitsHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}
func (h *insertLimitsHook) ProcessHook(goredis.ProcessHook) goredis.ProcessHook {
	return func(_ context.Context, cmd goredis.Cmder) error {
		h.calls++
		if cmd.Name() != strings.ToLower(arrowInsertLimitsCommand) {
			panic("unexpected command")
		}
		cmd.(interface{ SetVal(any) }).SetVal(h.reply)
		cmd.SetErr(h.err)
		return h.err
	}
}

func dynamicInsertLimitsReply(rows, bytes, cells int) string {
	return fmt.Sprintf(`{"version":1,"hash-insert-max-rows":%d,"bulk-request-max-bytes":%d,"bulk-max-array-values":%d,"future-limit":42}`, rows, bytes, cells)
}

func TestArrowInsertBatchNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name                         string
		reply                        any
		err                          error
		fields, request, want, bytes int
		fail                         bool
	}{
		{name: "clamp", reply: dynamicInsertLimitsReply(512, 8<<20, 1<<20), fields: 3, request: 1024, want: 512, bytes: 8 << 20},
		{name: "requested", reply: dynamicInsertLimitsReply(8192, 8<<20, 1<<20), fields: 3, request: 1024, want: 1024, bytes: 8 << 20},
		{name: "ceiling_8192", reply: dynamicInsertLimitsReply(8192, 8<<20, 1<<20), fields: 3, request: 8192, want: 8192, bytes: 8 << 20},
		{name: "ceiling_16384", reply: dynamicInsertLimitsReply(16384, 16<<20, 2<<20), fields: 105, request: 16384, want: 16384, bytes: 16 << 20},
		{name: "new_ceiling_small_preference", reply: dynamicInsertLimitsReply(16384, 16<<20, 2<<20), fields: 105, request: 4096, want: 4096, bytes: 16 << 20},
		{name: "wide_new_ceiling_default_values_clamp", reply: dynamicInsertLimitsReply(16384, 16<<20, 1<<20), fields: 105, request: 16384, want: (1 << 20) / 105, bytes: 16 << 20},
		{name: "wide_4096", reply: dynamicInsertLimitsReply(4096, 8<<20, 1<<20), fields: 105, request: 4096, want: 4096, bytes: 8 << 20},
		{name: "values_clamp", reply: dynamicInsertLimitsReply(4096, 8<<20, 105*128), fields: 105, request: 4096, want: 128, bytes: 8 << 20},
		{name: "tiny_request_still_discovers", reply: dynamicInsertLimitsReply(4096, 1024, 1), fields: 1, request: 1, want: 1, bytes: 1024},
		{name: "old", err: directRedisError("ERR unknown command 'ARROW.LIMITS'"), fail: true},
		{name: "acl", err: directRedisError("NOPERM no permissions to run the 'arrow.limits' command"), fail: true},
		{name: "key_acl", err: directRedisError("NOPERM no permissions to access a key"), fail: true},
		{name: "lost_reply", err: io.EOF, fail: true},
		{name: "joined", err: errors.Join(directRedisError("ERR unknown command 'ARROW.LIMITS'"), io.EOF), fail: true},
		{name: "array", reply: []any{int64(1), int64(512)}, fail: true},
		{name: "missing", reply: `{"version":1}`, fail: true},
		{name: "version", reply: `{"version":2}`, fail: true},
		{name: "zero", reply: dynamicInsertLimitsReply(0, 8<<20, 1<<20), fail: true},
		{name: "excess_rows", reply: dynamicInsertLimitsReply(16385, 8<<20, 1<<20), fail: true},
		{name: "excess_bytes", reply: dynamicInsertLimitsReply(4096, (64<<20)+1, 1<<20), fail: true},
		{name: "excess_values", reply: dynamicInsertLimitsReply(4096, 8<<20, 16777217), fail: true},
		{name: "cannot_fit_row", reply: dynamicInsertLimitsReply(4096, 8<<20, 1), fields: 3, fail: true},
		{name: "truncated", reply: `{"version":1`, fail: true},
		{name: "metadata_too_large", reply: strings.Repeat(" ", 65537), fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &insertLimitsHook{reply: tc.reply, err: tc.err}
			d := newDirectRedisClient(nil, timeouts{})
			d.AddHook(h)
			if tc.request == 0 {
				tc.request = 4096
			}
			if tc.fields == 0 {
				tc.fields = 3
			}
			s := &store{client: d, arrowInsertBatchRows: tc.request}
			n, b, err := s.arrowInsertLimits(t.Context(), &tableMeta{}, "{batch}:1", tc.fields)
			if (err != nil) != tc.fail || !tc.fail && (n != tc.want || b != tc.bytes) || h.calls != 1 {
				t.Fatalf("rows=%d bytes=%d err=%v calls=%d", n, b, err, h.calls)
			}
		})
	}
}

func TestArrowInsertBatchOptions(t *testing.T) {
	d := &databaseImpl{}
	for _, value := range []string{"auto", "1", "128", "512", "8192", "16384"} {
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
	for _, value := range []string{"", "0", "-1", "16385", "1.5", "AUTO"} {
		if _, err := parseArrowInsertBatchRows(value); err == nil {
			t.Fatalf("accepted %q", value)
		}
	}
	s := &store{}
	if s.requestedArrowInsertRows() != maxArrowInsertBatchRows {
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

func TestArrowInsertBatchAutomaticDefaultsWithRaisedModuleCeiling(t *testing.T) {
	for _, tc := range []struct {
		name     string
		standard bool
		want     int
	}{
		{"fastest", false, 16384}, {"standard", true, 128},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := &insertLimitsHook{reply: dynamicInsertLimitsReply(16384, 16<<20, 2<<20)}
			d := newDirectRedisClient(nil, timeouts{})
			d.AddHook(h)
			s := &store{client: d, standardArrowProfile: tc.standard}
			rows, bytes, err := s.arrowInsertLimits(t.Context(), &tableMeta{}, "{batch}:1", 105)
			if err != nil || rows != tc.want || bytes != 16<<20 || h.calls != 1 {
				t.Fatalf("rows=%d bytes=%d err=%v calls=%d", rows, bytes, err, h.calls)
			}
		})
	}
}
