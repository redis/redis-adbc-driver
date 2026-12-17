// Copyright (c) 2026 ADBC Drivers Contributors.
// Licensed under the Apache License, Version 2.0.
package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func resourceLimitsReply(postings, queue int64) string {
	base := dynamicInsertLimitsReply(4096, 8<<20, 1<<20)
	return strings.TrimSuffix(base, "}") + fmt.Sprintf(`,"segment-postings-max-memory":%d,"worker-queue-limit":%d}`, postings, queue)
}

func TestArrowModuleLimitsExecutionDiagnostics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "execute.json")
	e := diagnosticsExecutor()
	finish := e.startDiagnostics(path, nil, diagnosticsOptions{})
	ctx := context.WithValue(t.Context(), diagnosticsContextKey{}, e.diagnostics)
	h := &insertLimitsHook{reply: resourceLimitsReply(24<<20, 16)}
	client := newDirectRedisClient(nil, timeouts{})
	defer client.Close()
	client.AddHook(h)
	s := &store{client: client, arrowInsertBatchRows: 512}
	discover := func() error {
		t.Helper()
		n, b, err := s.arrowInsertLimits(ctx, &tableMeta{}, "{private-route}:row", 3)
		if err == nil && (n != 512 || b != 8<<20) {
			t.Fatalf("diagnostics changed admission: rows=%d bytes=%d", n, b)
		}
		return err
	}
	// Register cleanup for failures; finish must run exactly once.
	finished := false
	defer func() {
		if !finished {
			finish(nil)
		}
	}()
	if _, ok := readDiagnostics(t, path)["arrow_module_limits"]; ok {
		t.Fatal("fabricated settings before discovery")
	}
	if err := discover(); err != nil {
		t.Fatal(err)
	}
	first := e.diagnostics.arrowModuleLimits.Load()
	if first == nil || first.PostingsMemory != 24<<20 || first.WorkerQueue != 16 || first.ObservedAt.IsZero() {
		t.Fatalf("initial observation: %+v", first)
	}
	h.reply, h.err = resourceLimitsReply(1, 1), io.EOF
	if err := discover(); err == nil || e.diagnostics.arrowModuleLimits.Load() != first {
		t.Fatal("failed discovery changed observation")
	}
	h.reply, h.err = resourceLimitsReply(0, 1), nil
	if err := discover(); err != nil {
		t.Fatal(err)
	}
	if h.calls != 3 {
		t.Fatalf("unexpected extra Redis requests: %d", h.calls)
	}
	finish(nil)
	finished = true
	data := readDiagnostics(t, path)
	raw, err := json.Marshal(data["arrow_module_limits"])
	if err != nil {
		t.Fatal(err)
	}
	var latest arrowModuleLimitsDiagnostics
	if err := json.Unmarshal(raw, &latest); err != nil || latest.PostingsMemory != 0 || latest.WorkerQueue != 1 || latest.ObservedAt.Before(first.ObservedAt) {
		t.Fatalf("latest snapshot: %s (%v)", raw, err)
	}
	all, _ := json.Marshal(data)
	if strings.Contains(string(all), "private-route") {
		t.Fatal("routing key leaked into diagnostics")
	}
}

func TestArrowModuleLimitsDiagnosticsValidation(t *testing.T) {
	for _, reply := range []string{
		`{`, `{}`, `{"segment-postings-max-memory":0}`, `{"worker-queue-limit":1}`,
		`{"segment-postings-max-memory":null,"worker-queue-limit":1}`,
		`{"segment-postings-max-memory":"0","worker-queue-limit":1}`,
		resourceLimitsReply(-1, 16), resourceLimitsReply((24<<20)+1, 16),
		resourceLimitsReply(0, 0), resourceLimitsReply(0, 1025),
	} {
		t.Run(reply, func(t *testing.T) {
			d := &executionDiagnostics{}
			d.recordArrowModuleLimits(reply)
			if d.arrowModuleLimits.Load() != nil {
				t.Fatal("published invalid settings")
			}
			d.recordArrowModuleLimits(resourceLimitsReply(0, 1024))
			prior := d.arrowModuleLimits.Load()
			d.recordArrowModuleLimits(reply)
			if prior == nil || d.arrowModuleLimits.Load() != prior {
				t.Fatal("invalid metadata overwrote valid settings")
			}
		})
	}
	var disabled *executionDiagnostics
	disabled.recordArrowModuleLimits(resourceLimitsReply(0, 1))
	metricsOnly := &executionDiagnostics{metricsOnly: true}
	metricsOnly.recordArrowModuleLimits(resourceLimitsReply(0, 1))
	if metricsOnly.arrowModuleLimits.Load() != nil {
		t.Fatal("recorded settings in metrics-only mode")
	}
}

func TestArrowModuleLimitsDiagnosticsConcurrentSnapshots(t *testing.T) {
	e := diagnosticsExecutor()
	finish := e.startDiagnostics(filepath.Join(t.TempDir(), "execute.json"), nil, diagnosticsOptions{})
	defer finish(nil)
	var workers sync.WaitGroup
	for _, queue := range []int64{1, 16, 1024} {
		workers.Go(func() {
			for range 100 {
				e.diagnostics.recordArrowModuleLimits(resourceLimitsReply(queue, queue))
				out := e.diagnostics.snapshot("running")["arrow_module_limits"].(*arrowModuleLimitsDiagnostics)
				if out.PostingsMemory != out.WorkerQueue {
					t.Error("mixed settings from different discovery replies")
				}
			}
		})
	}
	workers.Wait()
}

func TestArrowModuleLimitsDiagnosticsDoNotChangeAdmission(t *testing.T) {
	for _, extra := range []string{``, `,"segment-postings-max-memory":"bad","worker-queue-limit":0`} {
		t.Run(extra, func(t *testing.T) {
			e := diagnosticsExecutor()
			finish := e.startDiagnostics(filepath.Join(t.TempDir(), "execute.json"), nil, diagnosticsOptions{})
			defer finish(nil)
			ctx := context.WithValue(t.Context(), diagnosticsContextKey{}, e.diagnostics)
			reply := strings.TrimSuffix(dynamicInsertLimitsReply(4096, 8<<20, 1<<20), "}") + extra + "}"
			hook := &insertLimitsHook{reply: reply}
			client := newDirectRedisClient(nil, timeouts{})
			defer client.Close()
			client.AddHook(hook)
			s := &store{client: client, arrowInsertBatchRows: 128}
			n, b, err := s.arrowInsertLimits(ctx, &tableMeta{}, "{batch}:row", 3)
			if err != nil || n != 128 || b != 8<<20 || hook.calls != 1 || e.diagnostics.arrowModuleLimits.Load() != nil {
				t.Fatalf("diagnostic fields affected admission: rows=%d bytes=%d calls=%d err=%v", n, b, hook.calls, err)
			}
			hook.reply = strings.Replace(resourceLimitsReply(0, 1), `"version":1`, `"version":2`, 1)
			if _, _, err := s.arrowInsertLimits(ctx, &tableMeta{}, "{batch}:row", 3); err == nil || e.diagnostics.arrowModuleLimits.Load() != nil {
				t.Fatal("invalid admission metadata published a diagnostic observation")
			}
		})
	}
}
