//go:build linux || darwin

// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"os"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"
)

// TestManagedStreamingMemory is a separate opt-in control, never a primary
// latency benchmark. Invoke once in a fresh process per case/mode/repetition.
// The same process includes both the actual TCP peer and the driver client.
func TestManagedStreamingMemory(t *testing.T) {
	name := os.Getenv("REDIS_MANAGED_STREAMING_MEMORY_CASE")
	if name == "" {
		t.Skip("set REDIS_MANAGED_STREAMING_MEMORY_CASE for a fresh-process TCP memory control")
	}
	mode := os.Getenv("REDIS_MANAGED_STREAMING_MEMORY_MODE")
	if mode != "raw" && mode != "stream-retain16MiB" {
		t.Fatal("expected raw or stream-retain16MiB mode")
	}
	var fixture managedStreamingCase
	for _, candidate := range managedStreamingCases {
		if candidate.name == name {
			fixture = candidate
		}
	}
	if fixture.name == "" {
		t.Fatal("unknown TCP fixture")
	}
	frame, want := fixture.frame('a')
	keys := fixture.keys()
	client := managedReplyBenchmarkClient(t, frame)
	cursor := &aggCursor{node: searchConn{client}}
	ctx := context.Background()
	// Warm the connection, decoder and permitted retained frame before the
	// measured interval. Oversized frames must still be discarded afterward.
	warm, err := managedStreamingRead(ctx, cursor, mode)
	if err != nil || !managedStreamingRowsMatch(warm, fixture.rows, keys, want) {
		t.Fatal("warm-up did not completely decode", err)
	}
	cursor.releaseRawFrame()
	warm = nil
	runtime.GC()
	var before, after, retained runtime.MemStats
	runtime.ReadMemStats(&before)
	var cpuBefore, cpuAfter syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &cpuBefore); err != nil {
		t.Fatal(err)
	}
	peak, samples := before.HeapAlloc, uint64(1)
	stop, done := make(chan struct{}), make(chan struct{})
	var once sync.Once
	stopSampling := func() { once.Do(func() { close(stop); <-done }) }
	go func() {
		defer close(done)
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				var sample runtime.MemStats
				runtime.ReadMemStats(&sample)
				peak, samples = max(peak, sample.HeapAlloc), samples+1
			}
		}
	}()
	defer stopSampling()
	started := time.Now()
	var first, rows []aggRow
	peakCapacity := 0
	for page := range fixture.pages {
		rows, err = managedStreamingRead(ctx, cursor, mode)
		if err != nil || !managedStreamingRowsMatch(rows, fixture.rows, keys, want) {
			t.Fatal("incomplete or inexact TCP page", err)
		}
		if page == 0 {
			first = rows
		}
		if cursor.rawFrame != nil {
			peakCapacity = max(peakCapacity, cursor.rawFrame.Cap())
		}
		cursor.releaseRawFrame()
	}
	elapsed := time.Since(started)
	stopSampling()
	runtime.ReadMemStats(&after)
	peak, samples = max(peak, after.HeapAlloc), samples+1
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &cpuAfter); err != nil {
		t.Fatal(err)
	}
	rssPeak, err := olapRSSBytes(cpuAfter.Maxrss, runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	if first[0]["c0"] != want {
		t.Fatal("earlier page borrowed reusable storage")
	}
	retainedCapacity := 0
	if cursor.rawFrame != nil {
		retainedCapacity = cursor.rawFrame.Cap()
	}
	if retainedCapacity > managedRawRetainedBytes || (name == "oversized-frame" || name == "oversized-bulk") && retainedCapacity != 0 {
		t.Fatal("retained oversized frame")
	}
	runtime.GC()
	runtime.ReadMemStats(&retained)
	runtime.KeepAlive(first)
	runtime.KeepAlive(rows)
	runtime.KeepAlive(cursor)
	runtime.KeepAlive(client)
	runtime.KeepAlive(frame)
	seconds := func(v syscall.Timeval) float64 { return float64(v.Sec) + float64(v.Usec)/1e6 }
	result := map[string]any{
		"case": name, "mode": mode, "goos": runtime.GOOS, "goarch": runtime.GOARCH, "go_version": runtime.Version(),
		"process_scope": "both synthetic TCP peer and driver client, including full row/key/value validation; not Redis or native Arrow query timing",
		"frame_bytes":   len(frame), "rows_per_page": fixture.rows, "columns": fixture.columns, "pages": fixture.pages,
		"elapsed_seconds_instrumented": elapsed.Seconds(),
		"process_cpu_user_seconds":     seconds(cpuAfter.Utime) - seconds(cpuBefore.Utime),
		"process_cpu_system_seconds":   seconds(cpuAfter.Stime) - seconds(cpuBefore.Stime),
		"allocated_bytes":              after.TotalAlloc - before.TotalAlloc, "allocated_objects": after.Mallocs - before.Mallocs,
		"heap_alloc_before_bytes": before.HeapAlloc, "heap_alloc_after_fetch_bytes": after.HeapAlloc,
		"heap_alloc_post_gc_bytes": retained.HeapAlloc, "sampled_heap_alloc_peak_bytes": peak, "heap_samples": samples,
		"heap_sample_interval_ms": 1, "peak_buffer_capacity_bytes": peakCapacity, "retained_buffer_capacity_bytes": retainedCapacity,
		"process_lifetime_rusage_peak_rss_bytes": rssPeak, "complete_binary_rows_validated": true,
		"limits": []string{"sampled heap peak is a lower bound including uncollected garbage and both TCP endpoints",
			"post-GC heap retains static peer frame, first/last decoded page, connection and permitted cursor buffer",
			"ru_maxrss is process lifetime including fixture construction and warm-up, not a query-only peak",
			"CPU covers both endpoints; sampling and forced GC perturb this separate memory control"},
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(string(encoded))
}
