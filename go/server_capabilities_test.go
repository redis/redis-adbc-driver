// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"errors"
	"slices"
	"testing"
)

func TestCommandCapabilities(t *testing.T) {
	names := []string{"ARROW.HMGET", "ARROW.HGETALL", "ARROW.SEARCH"}
	found := []any{"arrow.hmget", int64(-1)}
	for _, tc := range []struct {
		name   string
		reply  []any
		err    error
		status []string
	}{
		{"mixed", []any{found, nil, []any{"arrow.search"}}, nil,
			[]string{capabilitySupported, capabilityMissing, capabilitySupported}},
		{"truncated", []any{found, nil}, nil,
			[]string{capabilitySupported, capabilityUnknown, capabilityUnknown}},
		{"malformed", []any{true, []any{"arrow.search"}, []any{}}, nil,
			[]string{capabilityUnknown, capabilityUnknown, capabilityUnknown}},
		{"ACL", nil, directRedisError("NOPERM command discovery hidden"),
			[]string{capabilityDenied, capabilityDenied, capabilityDenied}},
		{"missing discovery", nil, directRedisError("ERR unknown command 'COMMAND'"),
			[]string{capabilityUnknown, capabilityUnknown, capabilityUnknown}},
		{"transport failure", nil, errors.New("read interrupted"),
			[]string{capabilityUnknown, capabilityUnknown, capabilityUnknown}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checks := commandCapabilities(names, tc.reply, tc.err)
			var got []string
			for _, check := range checks {
				got = append(got, check.Status)
			}
			if !slices.Equal(got, tc.status) {
				t.Fatalf("statuses %v, want %v", got, tc.status)
			}
		})
	}
}
