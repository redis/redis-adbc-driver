// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"fmt"
	"testing"
)

func TestLiveScratchKeySlots(t *testing.T) {
	for slot, tag := range liveScratchTags() {
		if tag == "" || liveRedisSlot("adbc:{"+tag+"}:live:wide:stage") != uint16(slot) {
			t.Fatalf("scratch tag %q does not route to slot %d", tag, slot)
		}
	}
	for key, want := range map[string]uint16{
		"123456789": 0x31c3,
		"foo":       12182,
		"b{foo}ar":  12182,
	} {
		if got := liveRedisSlot(key); got != want {
			t.Fatalf("slot for %q = %d, want %d", key, got, want)
		}
	}
}

func TestLiveLuaArgsRefused(t *testing.T) {
	const function = "adbc_test"
	refusal := redisErr("ERR Error running script adbc_test: keys and arguments would exceed Lua memory limit")
	for _, tt := range []struct {
		err  error
		want bool
	}{
		{refusal, true},
		{fmt.Errorf("uncertain reply: %w", refusal), false},
		{redisErr("ERR Error running script adbc_other: keys and arguments would exceed Lua memory limit"), false},
		{redisErr("ERR Error running script adbc_test, not enough memory"), false},
		{nil, false},
	} {
		if got := liveLuaArgsRefused(tt.err, function); got != tt.want {
			t.Errorf("liveLuaArgsRefused(%v) = %t, want %t", tt.err, got, tt.want)
		}
	}
}
