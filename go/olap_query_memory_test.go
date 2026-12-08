//go:build linux || darwin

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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func olapRSSBytes(maxRSS int64, goos string) (uint64, error) {
	if maxRSS < 0 {
		return 0, fmt.Errorf("negative RSS")
	}
	switch goos {
	case "linux":
		if uint64(maxRSS) > ^uint64(0)/1024 {
			return 0, fmt.Errorf("RSS size overflow")
		}
		return uint64(maxRSS) * 1024, nil
	case "darwin":
		return uint64(maxRSS), nil
	default:
		return 0, fmt.Errorf("unsupported RSS units")
	}
}

func olapProcRSS(text string) (rss, high uint64, err error) {
	var haveRSS, haveHigh bool
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 3 && (fields[0] == "VmRSS:" || fields[0] == "VmHWM:") && fields[2] == "kB" {
			n, err := strconv.ParseUint(fields[1], 10, 64)
			if err != nil || n > ^uint64(0)/1024 {
				return 0, 0, fmt.Errorf("invalid process RSS size")
			}
			if fields[0] == "VmRSS:" {
				rss, haveRSS = n*1024, true
			} else {
				high, haveHigh = n*1024, true
			}
		}
	}
	if !haveRSS || !haveHigh {
		return 0, 0, fmt.Errorf("missing VmRSS/VmHWM in Linux process status")
	}
	return rss, high, nil
}

func olapProcCPUs(text string) (string, error) {
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "Cpus_allowed_list:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "Cpus_allowed_list:")), nil
		}
	}
	return "", fmt.Errorf("missing CPU allocation in Linux process status")
}

// Opt-in supplemental memory control, one query in one fresh Linux container.
// It never alters the original CPU/allocation profile test or native timing.
func TestOLAPQueryMemory(t *testing.T) {
	path := os.Getenv("REDIS_OLAP_MEMORY_SQL_FILE")
	if path == "" {
		t.Skip("set REDIS_OLAP_MEMORY_SQL_FILE for a verified existing fixture")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("supplemental query memory controls require Linux cgroup v2")
	}
	sql, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	h := openWith(t, os.Getenv("REDIS_URI"), map[string]string{OptionStringQueryWorkers: "4", OptionStringQueryWorkerBudget: "4", OptionStringFlex: "false", "adbc.redis.hash_batch_reads": "false"})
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
	readBytes := func(path string) uint64 {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	rss := func() (uint64, uint64) {
		b, err := os.ReadFile("/proc/self/status")
		if err != nil {
			t.Fatal(err)
		}
		n, high, err := olapProcRSS(string(b))
		if err != nil {
			t.Fatal(err)
		}
		return n, high
	}
	data := map[string]any{"memory_control": true, "goos": runtime.GOOS, "gomaxprocs": runtime.GOMAXPROCS(0)}
	stop, done := make(chan struct{}), make(chan struct{})
	var stopOnce sync.Once
	stopSampling := func() { stopOnce.Do(func() { close(stop); <-done }) }
	runtime.GC()
	var before, after, retained runtime.MemStats
	runtime.ReadMemStats(&before)
	beforeRSS, beforeHWM := rss()
	data["process_rss_before_bytes"], data["process_proc_status_hwm_before_bytes"] = beforeRSS, beforeHWM
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		t.Fatal(err)
	}
	data["client_cpu_allowed_list"], err = olapProcCPUs(string(status))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"current", "peak", "max"} {
		data["client_cgroup_before_"+name+"_bytes"] = readBytes("/sys/fs/cgroup/memory." + name)
	}
	peak, samples := before.HeapAlloc, uint64(1)
	go func() {
		defer close(done)
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				var m runtime.MemStats
				runtime.ReadMemStats(&m)
				peak, samples = max(peak, m.HeapAlloc), samples+1
			}
		}
	}()
	defer stopSampling()
	started := time.Now()
	r, _, err := st.ExecuteQuery(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if r != nil {
			r.Release()
		}
	}()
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
			b, err := json.Marshal(cells)
			if err != nil {
				t.Fatal(err)
			}
			rows = append(rows, string(b))
		}
	}
	err = r.Err()
	r.Release()
	r = nil
	elapsed := time.Since(started)
	stopSampling()
	runtime.ReadMemStats(&after)
	peak, samples = max(peak, after.HeapAlloc), samples+1
	if err != nil {
		t.Fatal(err)
	}
	afterRSS, afterHWM := rss()
	data["process_rss_after_fetch_bytes"], data["process_proc_status_hwm_after_fetch_bytes"] = afterRSS, afterHWM
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		t.Fatal(err)
	}
	maxRSS, err := olapRSSBytes(usage.Maxrss, runtime.GOOS)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"current", "peak", "max"} {
		data["client_cgroup_after_fetch_"+name+"_bytes"] = readBytes("/sys/fs/cgroup/memory." + name)
	}
	runtime.GC()
	runtime.ReadMemStats(&retained)
	// These roots stay alive consistently: retained heap includes the fetched
	// result strings plus the open statement/connection, after reader Release.
	runtime.KeepAlive(rows)
	runtime.KeepAlive(schema)
	runtime.KeepAlive(st)
	runtime.KeepAlive(h)
	data["heap_alloc_before_bytes"], data["heap_alloc_after_fetch_bytes"], data["heap_alloc_post_gc_bytes"] = before.HeapAlloc, after.HeapAlloc, retained.HeapAlloc
	data["sampled_heap_alloc_peak_bytes"], data["heap_samples"] = peak, samples
	// Linux ru_maxrss and proc-status RSS use different accounting snapshots;
	// keep both, but compare current/high-water RSS from each same proc read.
	data["process_rusage_peak_rss_bytes"] = maxRSS
	data["process_lifetime_peak_rss_bytes"] = max(beforeHWM, afterHWM)
	data["elapsed_seconds_instrumented"] = elapsed.Seconds()
	sort.Strings(rows)
	encoded, _ := json.Marshal([]any{schema, rows})
	data["rows"], data["typed_multiset_sha256"] = len(rows), fmt.Sprintf("%x", sha256.Sum256(encoded))
	result, _ := json.Marshal(data)
	t.Log(string(result))
}

func TestOLAPMemoryUnits(t *testing.T) {
	for _, tc := range []struct {
		goos string
		want uint64
	}{{"linux", 7168}, {"darwin", 7}} {
		got, err := olapRSSBytes(7, tc.goos)
		if err != nil || got != tc.want {
			t.Fatal(got, err)
		}
	}
	if _, err := olapRSSBytes(-1, "linux"); err == nil {
		t.Fatal("negative RSS accepted")
	}
	if _, err := olapRSSBytes(1, "unknown"); err == nil {
		t.Fatal("unknown units accepted")
	}
	if n, high, err := olapProcRSS("Name:\ttest\nVmHWM:\t200 kB\nVmRSS:\t123 kB\n"); err != nil || n != 123*1024 || high != 200*1024 {
		t.Fatal(n, high, err)
	}
	for _, text := range []string{"", "VmRSS: -1 kB\nVmHWM: 2 kB", "VmRSS: 1 MB\nVmHWM: 2 kB", "VmRSS: 1 kB"} {
		if _, _, err := olapProcRSS(text); err == nil {
			t.Fatal("invalid RSS accepted")
		}
	}
	if cpus, err := olapProcCPUs("Name:\ttest\nCpus_allowed_list:\t4-7\n"); err != nil || cpus != "4-7" {
		t.Fatal(cpus, err)
	}
	if _, err := olapProcCPUs("VmRSS: 1 kB"); err == nil {
		t.Fatal("missing CPU allocation accepted")
	}
}
