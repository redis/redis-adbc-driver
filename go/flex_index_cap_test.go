// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

// #862: at the shard's disk-index cap, Flex mode's capability probe index is
// refused with a direct SEARCH_DISK_CREATION reply. The connection opens in
// Flex mode without the probe, so it can still drop tables and reclaim
// indexes. Nothing was created, so nothing is cleaned up or resent. A reply
// that isn't direct still fails the probe.
func TestFlexCapabilityIndexCap(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		reply  error
		failed bool
	}{
		{"direct", redisErr(flexDiskCapRefusal), false},
		{"wrapped", fmt.Errorf("reply: %w", redisErr(flexDiskCapRefusal)), true},
		{"joined", errors.Join(redisErr(flexDiskCapRefusal), io.EOF), true},
		{"plain text", errors.New(flexDiskCapRefusal), true},
		{"another refusal", redisErr("SEARCH_INDEX_LIMIT too many indexes"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, hook := flexDetectStore(t, flexProbePermitted, tc.reply)
			probe, err := s.configureSearch(ctx, true)
			if got := strings.Join(hook.names(), " "); got != "FCALL_RO FT.CREATE" || len(hook.replies) != 0 {
				t.Fatalf("commands %s, unused replies %v", got, hook.replies)
			}
			if !tc.failed {
				if err != nil || probe != flexProbeIndexCap || !s.flex {
					t.Fatalf("probe %v, flex %v, err %v; want Flex mode without the probe", probe, s.flex, err)
				}
				return
			}
			if err == nil || s.flex || probe == flexProbeIndexCap {
				t.Fatalf("probe %v, flex %v, err %v; want a failed probe", probe, s.flex, err)
			}
		})
	}
}

// #862: a direct SEARCH_DISK_CREATION reply to FT.CREATE is a resource error
// (SQLSTATE 53000) that names the cause, the number of indexes on FT._LIST
// and the remedies. Any other error, including a wrapped one, keeps its
// ordinary I/O error, and FT._LIST is not read.
func TestIndexCreateErrorDiskCap(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		err     error
		replies []any // FT._LIST
		state   string
		want    []string
	}{
		{"cap", redisErr(flexDiskCapRefusal), []any{[]any{"a", "b", "c"}}, "53000",
			[]string{"failed to index final snapshot rows: Search on disk refused a new index", "FT._LIST shows 3 indexes", "redis-adbc sweep -apply", flexDiskCapRefusal}},
		{"cap, FT._LIST fails", redisErr(flexDiskCapRefusal), []any{io.EOF}, "53000",
			[]string{"no room for another. Drop unused tables", flexDiskCapRefusal}},
		{"wrapped", fmt.Errorf("reply: %w", redisErr(flexDiskCapRefusal)), nil, "",
			[]string{"failed to index final snapshot rows: reply: " + flexDiskCapRefusal}},
		{"other", redisErr("ERR other"), nil, "", []string{"failed to index final snapshot rows: ERR other"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, hook := flexDetectStore(t, tc.replies...)
			err := s.indexCreateError(ctx, tc.err, "failed to index final snapshot rows")
			var ae adbc.Error
			if !errors.As(err, &ae) {
				t.Fatalf("%T %v, want an adbc.Error", err, err)
			}
			if len(hook.replies) != 0 || (tc.replies == nil) != (len(hook.cmds) == 0) {
				t.Fatalf("commands %v, unused replies %v", hook.names(), hook.replies)
			}
			if tc.replies != nil && fmt.Sprint(hook.cmds[0]) != "[FT._LIST]" {
				t.Fatalf("sent %v, want FT._LIST", hook.cmds)
			}
			if got := sqlState(err); got != tc.state {
				t.Fatalf("SQLSTATE %q, want %q: %v", got, tc.state, err)
			}
			if ae.Code != adbc.StatusIO {
				t.Fatalf("status %v, want I/O", ae.Code)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("%q lacks %q", err, want)
				}
			}
			if tc.state == "" && strings.Contains(err.Error(), "sweep") {
				t.Fatalf("%q names the cap", err)
			}
		})
	}
}
