// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
)

// The stage history and heap profiles of #760 are off by default, bounded, and
// accepted only with valid values.

func readDiagnostics(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	return d
}

func diagnosticsExecutor() *executor {
	var grant atomic.Int64
	return &executor{aggregateMetrics: &partitionMetrics{}, workerGrant: &grant}
}

func withDiagnosticsTiming(t *testing.T, tick time.Duration, ticks, files int) {
	t.Helper()
	oldTick, oldTicks, oldFiles := diagnosticsTick, heapProfileTicks, heapProfileFiles
	diagnosticsTick, heapProfileTicks, heapProfileFiles = tick, ticks, files
	t.Cleanup(func() { diagnosticsTick, heapProfileTicks, heapProfileFiles = oldTick, oldTicks, oldFiles })
}

func TestDiagnosticsAidsDefaultOff(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "execution.json")
	e := diagnosticsExecutor()
	finish := e.startDiagnostics(path, &clientConfig{}, diagnosticsOptions{})
	e.diagnostics.setPlan(map[string]any{"kind": "first"})
	e.diagnostics.setPlan(map[string]any{"kind": "second"})
	finish(nil)
	d := readDiagnostics(t, path)
	for _, key := range []string{"stages", "stages_dropped", "heap_profiles"} {
		if _, ok := d[key]; ok {
			t.Fatalf("%s present by default: %v", key, d)
		}
	}
	if plan, _ := d["plan"].(map[string]any); plan["kind"] != "second" {
		t.Fatalf("plan: %v", d["plan"])
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("only the execution file may be written by default: %v %v", entries, err)
	}
	// With neither a file nor a heap directory nothing starts.
	e = diagnosticsExecutor()
	e.startDiagnosticsStatus("", &clientConfig{}, diagnosticsOptions{stages: 5})("execute_returned")
	if e.diagnostics != nil {
		t.Fatal("diagnostics started without a file or heap directory")
	}
}

func TestDiagnosticsStageHistoryBounded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "execution.json")
	e := diagnosticsExecutor()
	finish := e.startDiagnostics(path, &clientConfig{}, diagnosticsOptions{stages: 3})
	d := e.diagnostics
	for i := 1; i <= 5; i++ {
		d.setPhase(fmt.Sprintf("phase_%d", i))
		d.processed.Add(10)
		d.setPlan(map[string]any{"kind": fmt.Sprintf("plan_%d", i)})
	}
	finish(nil)
	got := readDiagnostics(t, path)
	stages, _ := got["stages"].([]any)
	if len(stages) != 3 || got["stages_dropped"] != float64(2) {
		t.Fatalf("want the newest 3 stages and 2 dropped, got %v", got)
	}
	for i, s := range stages {
		stage := s.(map[string]any)
		want := i + 3
		plan, _ := stage["plan"].(map[string]any)
		if stage["stage"] != float64(want) || plan["kind"] != fmt.Sprintf("plan_%d", want) || stage["current"] != (want == 5) {
			t.Fatalf("stage %d: %v", i, stage)
		}
	}
	// An ended stage keeps the phase and counters from when it was replaced.
	third := stages[0].(map[string]any)
	if third["phase"] != "phase_4" || third["processed_rows"] != float64(40) {
		t.Fatalf("ended stage counters: %v", third)
	}

	// One stage keeps only the current plan; concurrent plans keep a
	// consistent history.
	path = filepath.Join(t.TempDir(), "execution.json")
	e = diagnosticsExecutor()
	finish = e.startDiagnostics(path, &clientConfig{}, diagnosticsOptions{stages: 2})
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.diagnostics.setPlan(map[string]any{"kind": fmt.Sprintf("p%d", i)})
		}()
	}
	wg.Wait()
	finish(nil)
	got = readDiagnostics(t, path)
	stages, _ = got["stages"].([]any)
	if len(stages) != 2 || got["stages_dropped"] != float64(48) {
		t.Fatalf("concurrent stages: %v", got)
	}
	last := stages[1].(map[string]any)
	if top, _ := got["plan"].(map[string]any); last["current"] != true || last["stage"] != float64(50) ||
		last["plan"].(map[string]any)["kind"] != top["kind"] || stages[0].(map[string]any)["stage"] != float64(49) {
		t.Fatalf("current stage differs from the plan: %v", got)
	}
}

func isHeapProfile(t *testing.T, path string) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("%s is not gzip: %v", path, err)
	}
	if b, err := io.ReadAll(zr); err != nil || len(b) == 0 {
		t.Fatalf("%s: empty or unreadable profile: %v", path, err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("%s must be owner-only: %v %v", path, info, err)
	}
}

func TestDiagnosticsHeapProfilesBounded(t *testing.T) {
	withDiagnosticsTiming(t, 2*time.Millisecond, 2, 3)
	root := t.TempDir()
	heapDir := filepath.Join(root, "heap")
	path := filepath.Join(root, "execution.json")
	e := diagnosticsExecutor()
	finish := e.startDiagnostics(path, &clientConfig{}, diagnosticsOptions{heapDir: heapDir})
	prefix := strings.TrimSuffix(e.diagnostics.heapProfiles, "*.pb.gz")
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(prefix + "0006.pb.gz"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no sixth periodic profile")
		}
		time.Sleep(5 * time.Millisecond)
	}
	finish(nil)
	if info, err := os.Stat(heapDir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatal("heap directory", info, err)
	}
	periodic, _ := filepath.Glob(prefix + "[0-9][0-9][0-9][0-9].pb.gz")
	if len(periodic) > 3 || len(periodic) == 0 {
		t.Fatalf("want at most 3 periodic profiles, got %v", periodic)
	}
	if _, err := os.Stat(prefix + "0001.pb.gz"); !os.IsNotExist(err) {
		t.Fatal("the oldest profile was not removed")
	}
	for _, p := range append(periodic, prefix+"final.pb.gz") {
		isHeapProfile(t, p)
	}
	if leftovers, _ := filepath.Glob(filepath.Join(heapDir, ".redis-adbc-heap-*")); len(leftovers) != 0 {
		t.Fatalf("temporary files left: %v", leftovers)
	}
	d := readDiagnostics(t, path)
	// The names follow the execution files': start time, process ID, sequence.
	if d["heap_profiles"] != prefix+"*.pb.gz" || filepath.Dir(prefix) != heapDir ||
		!regexp.MustCompile(`^[0-9]{8}T[0-9]{6}\.[0-9]{3}Z-[0-9]+-[0-9]{6,}\.heap-$`).MatchString(filepath.Base(prefix)) {
		t.Fatalf("heap_profiles: %v", d["heap_profiles"])
	}

	// Heap profiles need no diagnostics file; a profile directory that cannot
	// be created never fails the execution.
	withDiagnosticsTiming(t, time.Hour, 10, 30)
	heapOnly := filepath.Join(root, "heap-only")
	e = diagnosticsExecutor()
	e.startDiagnosticsStatus("", &clientConfig{}, diagnosticsOptions{heapDir: heapOnly})("execute_returned")
	finals, _ := filepath.Glob(filepath.Join(heapOnly, "*.heap-final.pb.gz"))
	if len(finals) != 1 {
		t.Fatalf("heap profiles without a diagnostics file: %v", finals)
	}
	if entries, _ := os.ReadDir(heapOnly); len(entries) != 1 {
		t.Fatalf("a heap-only execution wrote more than its final profile: %v", entries)
	}
	blocked := filepath.Join(root, "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e = diagnosticsExecutor()
	e.startDiagnostics(filepath.Join(root, "blocked.json"), &clientConfig{}, diagnosticsOptions{heapDir: filepath.Join(blocked, "sub")})(fmt.Errorf("original"))
	if d := readDiagnostics(t, filepath.Join(root, "blocked.json")); d["heap_profiles"] != nil || d["status"] != "execute_failed" {
		t.Fatalf("an unusable heap directory: %v", d)
	}
}

func TestDiagnosticsOptionsValues(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "plain")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var o diagnosticsOptions
	if v, ok := o.get(OptionIntExecutionDiagnosticsStages); !ok || v != "0" {
		t.Fatal("default stages", v, ok)
	}
	if v, ok := o.get(OptionStringExecutionHeapProfileDir); !ok || v != "" {
		t.Fatal("default heap directory", v, ok)
	}
	for _, bad := range []string{"-1", "1001", "x", "1.5", ""} {
		if ok, err := o.set(OptionIntExecutionDiagnosticsStages, bad); !ok || !isStatus(err, adbc.StatusInvalidArgument) {
			t.Fatalf("stages %q: %v %v", bad, ok, err)
		}
	}
	for _, good := range []string{"0", "1", " 1000 "} {
		if _, err := o.set(OptionIntExecutionDiagnosticsStages, good); err != nil {
			t.Fatalf("stages %q: %v", good, err)
		}
	}
	if v, _ := o.get(OptionIntExecutionDiagnosticsStages); v != "1000" {
		t.Fatal("stages value", v)
	}
	if _, err := o.set(OptionStringExecutionHeapProfileDir, file); !isStatus(err, adbc.StatusInvalidArgument) {
		t.Fatal("an existing file must be refused as a heap directory", err)
	}
	for _, good := range []string{dir, filepath.Join(dir, "later"), ""} {
		if _, err := o.set(OptionStringExecutionHeapProfileDir, good); err != nil {
			t.Fatalf("heap directory %q: %v", good, err)
		}
	}
	if ok, _ := o.set("adbc.redis.other", "1"); ok {
		t.Fatal("an unrelated option was claimed")
	}
	// Database values reach new connections; a later database change does not
	// reach an open connection's statements.
	db := &databaseImpl{}
	if err := db.SetOption(t.Context(), OptionIntExecutionDiagnosticsStages, "7"); err != nil {
		t.Fatal(err)
	}
	if err := db.SetOption(t.Context(), OptionStringExecutionHeapProfileDir, dir); err != nil {
		t.Fatal(err)
	}
	if v, _ := db.GetOption(t.Context(), OptionIntExecutionDiagnosticsStages); v != "7" {
		t.Fatal("database stages", v)
	}
	if v, _ := db.GetOption(t.Context(), OptionStringExecutionHeapProfileDir); v != dir {
		t.Fatal("database heap directory", v)
	}
	if err := db.SetOption(t.Context(), OptionIntExecutionDiagnosticsStages, "1001"); !isStatus(err, adbc.StatusInvalidArgument) {
		t.Fatal("database accepted 1001", err)
	}
}
