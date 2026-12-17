// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// liveTimer includes operations still in flight. Summed worker seconds may
// exceed wall time; Redis round-trip time includes pool wait and decoding,
// and must never be presented as measured Redis server CPU time.
type liveTimer struct {
	mu     sync.Mutex
	last   time.Time
	nanos  int64
	active int64
}

func (t *liveTimer) update(now time.Time) {
	if t.active > 0 {
		t.nanos += int64(now.Sub(t.last)) * t.active
	}
	t.last = now
}

func (t *liveTimer) start() func() {
	t.mu.Lock()
	t.update(time.Now())
	t.active++
	t.mu.Unlock()
	return func() {
		t.mu.Lock()
		t.update(time.Now())
		t.active--
		t.mu.Unlock()
	}
}

// add records a completed duration measured outside an active interval.
func (t *liveTimer) add(elapsed time.Duration) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.update(time.Now())
	t.nanos += int64(elapsed)
}

func (t *liveTimer) seconds() float64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.update(time.Now())
	return float64(t.nanos) / 1e9
}

type diagnosticsContextKey struct{}

type executionDiagnostics struct {
	arrowModuleLimits                                     atomic.Pointer[arrowModuleLimitsDiagnostics]
	metricsOnly                                           bool
	scanObserved                                          atomic.Bool
	started                                               time.Time
	phase                                                 atomic.Pointer[string]
	plan                                                  atomic.Pointer[json.RawMessage]
	processed, matched, readBytes, writtenBytes, commands atomic.Int64
	pipelines, hmgets, fcallRO                            atomic.Int64
	arrowHashPages, arrowHashRows                         atomic.Int64
	redisWait, socketRead                                 liveTimer
	metrics                                               *partitionMetrics
	grant                                                 *atomic.Int64
	allocatedBefore                                       uint64
	// windowCounts and windowRefusals record Flex row-ID window counts
	// (flexCandidatesOverBudget) and the refusals they proved.
	windowCounts, windowRefusals atomic.Int64
	// stages is the plan history (adbc.redis.execution_diagnostics_stages),
	// nil when off; heapProfiles names the heap profiles' files, "" when off
	// (see execution_diagnostics_extras.go).
	stages       *stageHistory
	heapProfiles string
}

func (d *executionDiagnostics) setPhase(phase string) {
	if d != nil && !d.metricsOnly {
		d.phase.Store(&phase)
	}
}

// currentPhase returns the phase for restorePhase (nil: none set yet).
func (d *executionDiagnostics) currentPhase() *string {
	if d == nil {
		return nil
	}
	return d.phase.Load()
}

// restorePhase sets the phase back to one currentPhase returned.
func (d *executionDiagnostics) restorePhase(phase *string) {
	if d != nil && !d.metricsOnly {
		d.phase.Store(phase)
	}
}

func (d *executionDiagnostics) setPlan(plan any) {
	if d == nil || d.metricsOnly {
		return
	}
	b, err := json.Marshal(plan)
	if err == nil {
		raw := json.RawMessage(b)
		if d.stages != nil {
			d.nextStage(&raw)
			return
		}
		d.plan.Store(&raw)
	}
}

// addWindows records a flexCandidatesOverBudget outcome.
func (d *executionDiagnostics) addWindows(o flexWindowOutcome) {
	if d == nil {
		return
	}
	d.windowCounts.Add(int64(o.counted))
	if o.over {
		d.windowRefusals.Add(1)
	}
}

func (d *executionDiagnostics) snapshot(status string) map[string]any {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	phase := "planning"
	if p := d.phase.Load(); p != nil {
		phase = *p
	}
	var plan any
	if p := d.plan.Load(); p != nil {
		plan = *p
	}
	grant := int64(0)
	if d.grant != nil {
		grant = d.grant.Load()
	}
	out := map[string]any{
		"version": 1, "status": status, "phase": phase, "sampled_at": time.Now().UTC(),
		"execute_elapsed_seconds": time.Since(d.started).Seconds(), "worker_grant": grant,
		"plan": plan, "processed_rows": d.processed.Load(), "matched_rows": d.matched.Load(),
		"aggregate_metrics":         json.RawMessage(d.metrics.json()),
		"redis_pipeline_executions": d.pipelines.Load(), "redis_hmget_commands": d.hmgets.Load(), "redis_fcall_ro_commands": d.fcallRO.Load(),
		"arrow_hash_pages": d.arrowHashPages.Load(), "arrow_hash_rows": d.arrowHashRows.Load(),
		"redis_commands": d.commands.Load(), "redis_round_trip_worker_seconds": d.redisWait.seconds(),
		"socket_read_worker_seconds": d.socketRead.seconds(),
		"connection_read_bytes":      d.readBytes.Load(), "connection_written_bytes": d.writtenBytes.Load(),
		"io_scope":                               "connection RESP bytes during execute, including concurrent connection maintenance; excludes TLS framing",
		"redis_server_profile":                   nil,
		"process_allocated_bytes_during_execute": mem.TotalAlloc - d.allocatedBefore,
		"process_heap_bytes":                     mem.HeapAlloc,
		"flex_window_counts":                     d.windowCounts.Load(),
		"flex_window_refusals":                   d.windowRefusals.Load(),
	}
	if limits := d.arrowModuleLimits.Load(); limits != nil {
		out["arrow_module_limits"] = limits
	}
	if d.stages != nil {
		out["stages"], out["stages_dropped"] = d.stageList()
	}
	if d.heapProfiles != "" {
		out["heap_profiles"] = d.heapProfiles
	}
	return out
}

// The sampler reads only atomics/immutable plan snapshots. It never calls the
// busy ADBC connection. Atomic replacement leaves the last complete sample
// usable after SIGKILL. File failures are optional diagnostic failures only.
func (e *executor) startDiagnostics(path string, cfg *clientConfig, opts diagnosticsOptions) func(error) {
	finish := e.startDiagnosticsStatus(path, cfg, opts)
	return func(err error) {
		status := "execute_returned"
		if err != nil {
			status = "execute_failed"
		}
		finish(status)
	}
}

// startDiagnosticsStatus is startDiagnostics with the final status chosen by
// the caller; partitioned reads end with their stream (see partition_diagnostics.go).
// Heap profiles (opts.heapDir) are written with or without a diagnostics file.
func (e *executor) startDiagnosticsStatus(path string, cfg *clientConfig, opts diagnosticsOptions) func(string) {
	if path == "" && opts.heapDir == "" {
		return func(string) {}
	}
	var active *atomic.Pointer[executionDiagnostics]
	if cfg != nil {
		active = &cfg.diagnostics
	}
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	d := &executionDiagnostics{started: time.Now(), metrics: e.aggregateMetrics, grant: e.workerGrant, allocatedBefore: mem.TotalAlloc}
	if opts.stages > 0 && path != "" {
		d.stages = &stageHistory{limit: opts.stages}
	}
	var heap *heapProfiler
	if opts.heapDir != "" {
		if heap = newHeapProfiler(opts.heapDir, d.started); heap != nil {
			d.heapProfiles = heap.prefix + "*.pb.gz"
		}
	}
	e.diagnostics = d
	if active != nil {
		active.Store(d)
	}
	write := func(status string) {
		if path == "" {
			return
		}
		b, err := json.Marshal(d.snapshot(status))
		if err != nil {
			return
		}
		f, err := os.CreateTemp(filepath.Dir(path), ".redis-adbc-diagnostics-*")
		if err != nil {
			return
		}
		defer os.Remove(f.Name())
		_, err = f.Write(append(b, '\n'))
		closeErr := f.Close()
		if err == nil && closeErr == nil {
			_ = os.Rename(f.Name(), path)
		}
	}
	write("running")
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(diagnosticsTick)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				write("running")
				if heap != nil {
					heap.tick()
				}
			case <-stop:
				return
			}
		}
	}()
	return func(status string) {
		close(stop)
		<-done
		write(status)
		if heap != nil {
			heap.final()
		}
		if active != nil {
			active.CompareAndSwap(d, nil)
		}
	}
}

func (e *executor) recordSelectPlan(plan *selectPlan, sc selectScan) {
	if e.diagnostics == nil {
		return
	}
	columns := make([]map[string]any, 0)
	for _, c := range plan.meta.Columns {
		if sc.req.need[c.Name] {
			columns = append(columns, map[string]any{"name": c.Name, "field": c.field(), "indexed": c.Indexed,
				"sorts_exactly": c.sortsExactly(), "loads_exactly": loadsExactly(c),
				"tag_values": c.TagValues, "tags_checked": c.TagsChecked, "missing_through": c.MissingThrough})
		}
	}
	sort := make([]map[string]any, 0)
	for _, key := range sc.req.sortBy {
		sort = append(sort, map[string]any{"field": key.field, "descending": key.desc})
	}
	e.diagnostics.setPlan(map[string]any{"kind": "select_scan", "hash_scan": sc.req.hashScan, "index_sort": sc.indexSort,
		"search_result_cap": sc.caps[0], "aggregate_result_cap": sc.caps[1],
		"search_query": sc.req.where.query, "residual": sc.req.where.residual, "pushed_limit": sc.req.limit,
		"sql_limit": plan.sel.Limit, "sql_offset": plan.sel.Offset, "late_projection": sc.req.late != nil,
		"tie_sort": sc.req.ties != nil, "columns": columns, "sort": sort})
	e.diagnostics.setPhase("select_scan")
}

type diagnosticsHook struct {
	active *atomic.Pointer[executionDiagnostics]
}

func (h diagnosticsHook) DialHook(next goredis.DialHook) goredis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := next(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &diagnosticConn{Conn: conn, active: h.active}, nil
	}
}

func (h diagnosticsHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		if d, _ := ctx.Value(diagnosticsContextKey{}).(*executionDiagnostics); d != nil && !d.metricsOnly {
			d.commands.Add(1)
			d.observeCommand(cmd)
			defer d.redisWait.start()()
		}
		return next(ctx, cmd)
	}
}

func (h diagnosticsHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		if d, _ := ctx.Value(diagnosticsContextKey{}).(*executionDiagnostics); d != nil && !d.metricsOnly {
			d.commands.Add(int64(len(cmds)))
			d.pipelines.Add(1)
			for _, cmd := range cmds {
				d.observeCommand(cmd)
			}
			defer d.redisWait.start()()
		}
		return next(ctx, cmds)
	}
}

type diagnosticConn struct {
	net.Conn
	active *atomic.Pointer[executionDiagnostics]
}

func (c *diagnosticConn) Read(b []byte) (int, error) {
	d := c.active.Load()
	if d != nil {
		defer d.socketRead.start()()
	}
	n, err := c.Conn.Read(b)
	if d != nil {
		d.readBytes.Add(int64(n))
	}
	return n, err
}

func (c *diagnosticConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if d := c.active.Load(); d != nil {
		d.writtenBytes.Add(int64(n))
	}
	return n, err
}

// These are client command dispatches, excluding commands executed inside functions.
// Pipeline executions are not a measurement of TCP packets or server CPU.
func (d *executionDiagnostics) observeCommand(cmd goredis.Cmder) {
	switch cmd.Name() {
	case "hmget":
		d.hmgets.Add(1)
	case "fcall_ro":
		d.fcallRO.Add(1)
	}
}
