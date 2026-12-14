// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/apache/arrow-adbc/go/adbc"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestHashBatchSoftwareSQLVisibilityAndCorruption(t *testing.T) {
	diagnostics := t.TempDir()
	h := newSQLHarnessWithOptions(t, map[string]string{OptionStringHashBatchReads: "true"})
	const table = "it_hash_batch_visibility"
	h.dropTables(table)
	t.Cleanup(func() { h.dropTables(table) })
	h.exec("CREATE TABLE " + table + " (id INTEGER,v DECIMAL(38,18) NOINDEX,note VARCHAR NOINDEX)")
	h.exec("INSERT INTO " + table + " SELECT i,9007199254740993.000000000000000001,'old' FROM generate_series(1,300) AS g(i)")
	h.exec("UPDATE " + table + " SET note='changed' WHERE id=1")
	h.exec("DELETE FROM " + table + " WHERE id=2")
	if err := h.conn.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, diagnostics); err != nil {
		t.Fatal(err)
	}
	rows, _ := h.query("SELECT id,v,note FROM " + table + " ORDER BY id")
	if len(rows) != 299 || rows[0] != "1|9007199254740993.000000000000000001|changed" || rows[1] != "3|9007199254740993.000000000000000001|old" {
		t.Fatal("visibility/exact decimal changed", len(rows))
	}
	files, err := filepath.Glob(filepath.Join(diagnostics, "*.execution.json"))
	if err != nil || len(files) != 1 {
		t.Fatal("expected one diagnostic execution", len(files), err)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	var counts map[string]any
	if err := json.Unmarshal(data, &counts); err != nil {
		t.Fatal(err)
	}
	// Flex mode never batches HASH reads (hashBatchEligible refuses it), so
	// on the Flex fixture this checks the same visibility and corruption on
	// Flex's ordinary reads.
	if n, _ := counts["redis_fcall_ro_commands"].(float64); n == 0 && !h.isFlex() {
		t.Fatal("SQL fixture did not exercise batch transport")
	}
	raw := h.rawClient()
	m := h.inspectTable(raw, defaultSchema, table)
	// The winning updated row must not silently expose its older value after
	// corruption, even though this scan reads hundreds of older physical rows.
	var key string
	for _, seg := range m.snapshotSegments() {
		candidate := seg.Prefix + "1"
		if v, err := raw.HGet(h.ctx, candidate, "note").Result(); err == nil && v == "changed" {
			key = candidate
		}
	}
	if key == "" {
		t.Fatal("updated physical row not found")
	}
	image, err := raw.HGetAll(h.ctx, key).Result()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Del(h.ctx, key).Err(); _ = raw.HSet(h.ctx, key, image).Err() }()
	for _, kind := range []string{"missing", "identity"} {
		if kind == "missing" {
			err = raw.Del(h.ctx, key).Err()
		} else {
			err = raw.HSet(h.ctx, key, image).Err()
			if err == nil {
				err = raw.HSet(h.ctx, key, rowIDField, "999").Err()
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := h.queryErr("SELECT id,v,note FROM " + table); err == nil {
			t.Fatal("corruption exposed an older image", kind)
		}
	}
}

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
	if !strings.ContainsRune(field, 0) || !strings.ContainsRune(value, 0) {
		t.Fatal("binary fixtures lack a zero byte")
	}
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
