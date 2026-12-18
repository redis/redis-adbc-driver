// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

// Run the same module-backed workload against dedicated RAM and Flex v2
// fixtures. The fixture setup must verify 4x QPF and effective Search settings.
func TestArrowStorageParity(t *testing.T) {
	mode := os.Getenv("REDIS_ARROW_PARITY_MODE")
	if mode == "" {
		t.Skip("set REDIS_ARROW_PARITY_MODE=ram or flex-v2 with a verified module-enabled Software fixture")
	}
	if mode != "ram" && mode != "flex-v2" {
		t.Fatalf("invalid REDIS_ARROW_PARITY_MODE %q", mode)
	}
	uri := os.Getenv("REDIS_URI")
	if uri == "" {
		t.Fatal("REDIS_URI is required for Arrow storage parity")
	}
	h := openWith(t, uri, retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "auto"}))
	if h.isFlex() != (mode == "flex-v2") || h.getConnOption(OptionStringBackend) != "arrow" {
		t.Fatalf("expected Arrow backend on %s; got flex=%v", mode, h.isFlex())
	}
	report := h.getConnOption(OptionStringArrowInfo)
	var info struct {
		arrowModuleInfo
		SearchVersion *int `json:"search_version"`
	}
	if err := json.Unmarshal([]byte(report), &info); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(info.StorageModes, mode) || info.SearchVersion == nil || *info.SearchVersion < 1 {
		t.Fatalf("missing %s or Search capability in %s", mode, report)
	}
	for _, feature := range []string{"hash-read-ipc-v1", "hash-write", "compute", "segments", "search-bridge"} {
		if !slices.Contains(info.Features, feature) {
			t.Errorf("missing %s capability on %s", feature, mode)
		}
	}

	t.Run("packed HASH writes", func(t *testing.T) {
		ctx := t.Context()
		raw, err := dialHashes(ctx, retainedTestDatabaseOptions(map[string]string{adbc.OptionKeyURI: uri}))
		if err != nil {
			t.Fatal(err)
		}
		defer raw.close(ctx)
		const key = "{arrow-storage-parity}:packed"
		if err := raw.client.Del(ctx, key).Err(); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := raw.client.Del(ctx, key).Err(); err != nil {
				t.Error(err)
			}
		}()
		value := []byte{'a', 0, 'b'}
		payload := binary.BigEndian.AppendUint32([]byte{1, 0, 1, 0, 1, 'v'}, uint32(len(value)))
		payload = append(payload, value...)
		reply, err := raw.client.Do(ctx, packedHashInsert, payload, key).Slice()
		if err != nil || len(reply) < 2 || reply[0] != int64(1) || reply[1] != "ok" {
			t.Fatalf("packed HASH insert: %v, %v", reply, err)
		}
		got, err := raw.client.HGet(ctx, key, "v").Result()
		if err != nil || got != string(value) {
			t.Fatalf("packed HASH value = %q, %v; want %q", got, err, value)
		}
	})

	t.Setenv("REDIS_ARROW_COMPUTE_TEST", "1")
	t.Run("SQL compute", TestSQLArrowModuleCompute)

	t.Setenv("REDIS_ARROW_FACTREDUCE_TEST", "1")
	t.Run("SQL segments", TestArrowSegmentFactReduceResults)

	t.Setenv("REDIS_ARROW_SEARCH_TEST", "1")
	t.Run("SQL Search bridge", TestSQLArrowSearch)
}
