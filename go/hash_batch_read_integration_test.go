// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// Runs on the verified Software fixture. Normal SQL/snapshot integration tests
// additionally exercise visibility, tombstones, missing rows and cancellation.
func TestHashBatchSoftwareRoundTripAndBudgets(t *testing.T) {
	h := newSQLHarness(t)
	raw := h.rawClient()
	prefix := snapshotRows(snapshotID(), "binary:{different}")
	keys := make([]string, 16)
	for i := range keys {
		keys[i] = prefix + fmt.Sprint(i+1)
	}
	t.Cleanup(func() { _ = raw.Del(context.Background(), keys...).Err() })
	field := string([]byte{'f', 0, 'x'})
	value := string([]byte{'a', 0, 255, 'b'})
	for i, key := range keys[:15] {
		if err := raw.HSet(h.ctx, key, rowIDField, fmt.Sprint(i+1), field, value, "decimal", "9007199254740993.000000000000000001").Err(); err != nil {
			t.Fatal(err)
		}
	}
	s := &store{client: raw, snapshots: true}
	ctx := context.WithValue(h.ctx, snapshotContextKey{}, &snapshotScope{store: s, pin: &snapshotPin{}})
	fields := []string{rowIDField, field, "missing", field, "decimal"}
	got, err := s.fetchHashValues(ctx, keys, fields)
	if err != nil {
		t.Fatal(err)
	}
	s.hashBatchReadsDisabled = true
	want, err := s.fetchHashValues(ctx, keys, fields)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatal("RESP3 binary/NULL/duplicates/exact values changed")
	}
	s.hashBatchReadsDisabled = false
	// A response-budget boundary returns a confirmed prefix. A first row larger
	// than the budget selects the original one-row reader, preserving large data.
	for _, size := range []int{90 << 10, 300 << 10} {
		for _, key := range keys[:15] {
			if err := raw.HSet(h.ctx, key, "big", strings.Repeat("x", size)).Err(); err != nil {
				t.Fatal(err)
			}
		}
		got, err = s.fetchHashValues(ctx, keys, []string{rowIDField, "big"})
		if err != nil {
			t.Fatal(err)
		}
		for i, row := range got[:15] {
			if row[0] != fmt.Sprint(i+1) || row[1] != strings.Repeat("x", size) {
				t.Fatal("budget continuation lost/changed row", i)
			}
		}
		if !reflect.DeepEqual(got[15], []any{nil, nil}) {
			t.Fatal("missing row changed", got[15])
		}
	}
	if err := raw.Del(h.ctx, keys[0]).Err(); err != nil {
		t.Fatal(err)
	}
	if err := raw.Set(h.ctx, keys[0], "wrong type", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.fetchHashValues(ctx, keys, []string{rowIDField}); err == nil || !strings.Contains(err.Error(), "WRONGTYPE") {
		t.Fatal("inner native failure was suppressed", err)
	}
}
