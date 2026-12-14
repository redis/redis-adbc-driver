// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/binary"
	"os"
	"testing"
)

func TestPackedHashInsertGuardAndPartialAcknowledgments(t *testing.T) {
	if os.Getenv("REDIS_PACKED_HASH_TEST") == "" {
		t.Skip("requires the single-shard Software fixture with ARROW.HINSERT")
	}
	h, raw, _ := newSnapshotHarnessOptions(t, true, false, map[string]string{OptionStringFlex: "false"})
	const registry = "{packed}:registry"
	const existing = "{packed}:existing"
	if err := raw.HSet(h.ctx, registry, "t", "current").Err(); err != nil {
		t.Fatal(err)
	}
	if err := raw.HSet(h.ctx, existing, "v", "preserve").Err(); err != nil {
		t.Fatal(err)
	}

	payload := []byte{1, 0, 2, 0, 1, 'v', 0, 1, 'n'}
	for _, value := range []string{"a\x00", "other", ""} {
		payload = binary.BigEndian.AppendUint32(payload, uint32(len(value)))
		payload = append(payload, value...)
		payload = binary.BigEndian.AppendUint32(payload, ^uint32(0))
	}
	check := func(cmd string, args []any, count int64, state string, index int64) {
		t.Helper()
		reply, err := raw.Do(h.ctx, append([]any{cmd}, args...)...).Slice()
		if err != nil || len(reply) != 4 || reply[0] != count || reply[1] != state || reply[2] != index {
			t.Fatalf("unexpected %s response %v, %v", cmd, reply, err)
		}
	}
	check(packedHashInsertIf, []any{"stop", "t", "stale", payload, registry, "{packed}:a", existing, "{packed}:b"}, 0, "changed", -1)
	if n := raw.Exists(h.ctx, "{packed}:a", "{packed}:b").Val(); n != 0 {
		t.Fatal("a stale guard created rows")
	}
	check(packedHashInsertIf, []any{"stop", "t", "current", payload, registry, "{packed}:a", existing, "{packed}:b"}, 1, "collision", 1)
	if raw.HGet(h.ctx, "{packed}:a", "v").Val() != "a\x00" || raw.Exists(h.ctx, "{packed}:b").Val() != 0 {
		t.Fatal("ordered insertion did not stop at the collision")
	}
	check(packedHashInsert, []any{payload, "{packed}:c", existing, "{packed}:d"}, 2, "collision", 1)
	hasEmpty, err := raw.HGet(h.ctx, "{packed}:d", "v").Result()
	if err != nil || hasEmpty != "" || raw.HExists(h.ctx, "{packed}:d", "n").Val() ||
		raw.HGet(h.ctx, existing, "v").Val() != "preserve" {
		t.Fatal("empty value, missing field, or existing row changed")
	}
	if err := raw.Do(h.ctx, packedHashInsert, payload[:len(payload)-1], "{packed}:e", "{packed}:f", "{packed}:g").Err(); err == nil {
		t.Fatal("truncated payload was accepted")
	}
	if n := raw.Exists(h.ctx, "{packed}:e", "{packed}:f", "{packed}:g").Val(); n != 0 {
		t.Fatal("truncated payload produced partial writes")
	}
}
