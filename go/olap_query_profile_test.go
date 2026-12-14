//go:build linux || darwin

// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/apache/arrow-adbc/go/adbc"
	"os"
	"runtime"
	"sort"
	"sync"
	"syscall"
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
	opts := map[string]string{OptionStringQueryWorkers: "4", OptionStringQueryWorkerBudget: "4", OptionStringFlex: "false"}
	// Literal option keeps this profiling harness compilable against #870.
	if mode := os.Getenv("REDIS_OLAP_HASH_BATCH_READS"); mode != "" {
		opts["adbc.redis.hash_batch_reads"] = mode
	}
	diagnostics := os.Getenv("REDIS_OLAP_PROFILE_DIAGNOSTICS")
	h := openWith(t, os.Getenv("REDIS_URI"), opts)
	ctx, cancel := context.WithTimeout(h.ctx, 60*time.Second)
	defer cancel()
	st, err := h.conn.NewStatement(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(context.Background())
	if diagnostics != "" {
		if err := st.(adbc.GetSetOptionsWithContext).SetOption(ctx, OptionStringExecutionDiagnosticsFile, diagnostics); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetSqlQuery(ctx, string(sql)); err != nil {
		t.Fatal(err)
	}
	// A separate authenticated connection probes server latency at 100 Hz in
	// profile runs only. It has no driver diagnostics hook. These samples include
	// network/scheduling time; they are not server-only execution latency.
	var pingLatencies []float64
	var pingErrors int
	stopProbe, probeDone := make(chan struct{}), make(chan struct{})
	if os.Getenv("REDIS_OLAP_PROFILE_PING") == "true" {
		probe := h.rawClient()
		if err := probe.Ping(ctx).Err(); err != nil {
			t.Fatal(err)
		}
		go func() {
			defer close(probeDone)
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-stopProbe:
					return
				case <-ticker.C:
					probeCtx, cancel := context.WithTimeout(ctx, time.Second)
					start := time.Now()
					err := probe.Ping(probeCtx).Err()
					cancel()
					if err != nil {
						pingErrors++
					} else {
						pingLatencies = append(pingLatencies, time.Since(start).Seconds())
					}
				}
			}
		}()
	} else {
		close(probeDone)
	}
	var stopOnce sync.Once
	stopPing := func() { stopOnce.Do(func() { close(stopProbe); <-probeDone }) }
	defer stopPing()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	var cpuBefore, cpuAfter syscall.Rusage
	cpuBeforeErr := syscall.Getrusage(syscall.RUSAGE_SELF, &cpuBefore)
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
	cpuAfterErr := syscall.Getrusage(syscall.RUSAGE_SELF, &cpuAfter)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(rows)
	encoded, _ := json.Marshal([]any{schema, rows})
	// Stop before reading the goroutine's owned samples.
	stopPing()
	sort.Float64s(pingLatencies)
	percentile := func(p float64) float64 {
		if len(pingLatencies) == 0 {
			return 0
		}
		return pingLatencies[min(len(pingLatencies)-1, int(p*float64(len(pingLatencies))))]
	}
	data := map[string]any{"rows": len(rows), "typed_multiset_sha256": fmt.Sprintf("%x", sha256.Sum256(encoded)),
		"elapsed_seconds": elapsed.Seconds(), "allocated_bytes": after.TotalAlloc - before.TotalAlloc,
		"allocations": after.Mallocs - before.Mallocs, "gcs": after.NumGC - before.NumGC,
		"gc_pause_ns": after.PauseTotalNs - before.PauseTotalNs, "allocator": "Go Arrow; native benchmark uses C Arrow",
		"ping_samples": len(pingLatencies), "ping_errors": pingErrors, "ping_p50_seconds": percentile(.5), "ping_p95_seconds": percentile(.95), "ping_p99_seconds": percentile(.99), "ping_max_seconds": percentile(1)}
	if cpuBeforeErr == nil && cpuAfterErr == nil {
		data["client_user_cpu_seconds"] = float64(cpuAfter.Utime.Sec-cpuBefore.Utime.Sec) + float64(cpuAfter.Utime.Usec-cpuBefore.Utime.Usec)/1e6
		data["client_system_cpu_seconds"] = float64(cpuAfter.Stime.Sec-cpuBefore.Stime.Sec) + float64(cpuAfter.Stime.Usec-cpuBefore.Stime.Usec)/1e6
	}
	if diagnostics != "" {
		b, err := os.ReadFile(diagnostics)
		if err != nil {
			t.Fatal(err)
		}
		var d map[string]any
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(err)
		}
		// Whitelist only numeric counters. SQL, keys, paths and plans stay private.
		for _, key := range []string{"redis_commands", "redis_pipeline_executions", "redis_hmget_commands", "redis_fcall_ro_commands", "connection_read_bytes", "connection_written_bytes", "redis_round_trip_worker_seconds"} {
			if v, ok := d[key].(float64); ok {
				data[key] = v
			}
		}
	}
	result, _ := json.Marshal(data)
	t.Log(string(result))
}
