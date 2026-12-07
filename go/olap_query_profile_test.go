// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"sort"
	"testing"
	"time"
)

// Opt-in read-only profile over an already loaded SF 0.1 fixture. Run only
// after independently verifying Software/QPF. Native harness runs perform the
// independent DuckDB comparison; this digest also checks paired Go profiles.
// Use go test -cpuprofile/-memprofile, keeping profiles and paths private.
func TestOLAPQueryProfile(t *testing.T) {
	path := os.Getenv("REDIS_OLAP_PROFILE_SQL_FILE")
	if path == "" {
		t.Skip("set REDIS_OLAP_PROFILE_SQL_FILE for an existing verified fixture")
	}
	sql, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	h := openWith(t, os.Getenv("REDIS_URI"), map[string]string{OptionStringQueryWorkers: "4", OptionStringQueryWorkerBudget: "4", OptionStringFlex: "false"})
	ctx, cancel := context.WithTimeout(h.ctx, 60*time.Second)
	defer cancel()
	st, err := h.conn.NewStatement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	if err := st.SetSqlQuery(ctx, string(sql)); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	started := time.Now()
	r, _, err := st.ExecuteQuery(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var rows []string
	schema := r.Schema().String()
	for r.Next() {
		rec := r.RecordBatch()
		for i := 0; i < int(rec.NumRows()); i++ {
			cells := make([]any, rec.NumCols())
			for j := range cells {
				if !rec.Column(j).IsNull(i) {
					cells[j] = rec.Column(j).ValueStr(i)
				}
			}
			data, err := json.Marshal(cells)
			if err != nil {
				t.Fatal(err)
			}
			rows = append(rows, string(data))
		}
	}
	err = r.Err()
	r.Release()
	elapsed := time.Since(started)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(rows)
	encoded, _ := json.Marshal([]any{schema, rows})
	result, _ := json.Marshal(map[string]any{"rows": len(rows), "typed_multiset_sha256": fmt.Sprintf("%x", sha256.Sum256(encoded)),
		"elapsed_seconds": elapsed.Seconds(), "allocated_bytes": after.TotalAlloc - before.TotalAlloc,
		"allocations": after.Mallocs - before.Mallocs, "gcs": after.NumGC - before.NumGC,
		"gc_pause_ns": after.PauseTotalNs - before.PauseTotalNs, "allocator": "Go Arrow; native benchmark uses C Arrow"})
	t.Log(string(result))
}
