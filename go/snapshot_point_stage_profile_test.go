// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apache/arrow-go/v18/arrow"
	goredis "github.com/redis/go-redis/v9"
)

const pointStagePackage = "github.com/adbc-drivers/redis/go."

// pointStageCall is one client round trip of a measured statement: its command
// categories, the driver functions on its call stack (names only) and its
// interval relative to the statement start. Command arguments, keys, values,
// endpoints and credentials are never retained.
type pointStageCall struct {
	Shape    string    `json:"shape"`
	Pipeline bool      `json:"pipeline"`
	Frames   []string  `json:"frames"`
	StartMs  float64   `json:"start_ms"`
	Millis   float64   `json:"ms"`
	pcs      []uintptr // symbolized after the statement, outside its timer
}

// pointStageHook attributes round trips to the driver stage that issued them.
// It is innermost on each client it is added to, so its interval covers the
// socket write/read and reply decoding only. The hook records raw program
// counters after the timed interval; symbolization runs after the statement.
// Inactive samples pass straight through.
type pointStageHook struct {
	active   atomic.Bool
	overhead atomic.Int64 // nanoseconds the hook spends after each timed interval
	mu       sync.Mutex
	started  time.Time
	calls    []pointStageCall
}

func (*pointStageHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }

func pointStageFrames(pcs []uintptr) []string {
	frames := runtime.CallersFrames(pcs)
	var out []string
	for {
		f, more := frames.Next()
		if name, ok := strings.CutPrefix(f.Function, pointStagePackage); ok && !strings.HasSuffix(f.File, "_test.go") {
			if len(out) == 0 || out[len(out)-1] != name {
				out = append(out, name)
			}
		}
		if !more || len(out) >= 16 {
			return out
		}
	}
}

func (h *pointStageHook) record(shape string, pipeline bool, began time.Time, elapsed time.Duration) {
	pcs := make([]uintptr, 96)
	pcs = pcs[:runtime.Callers(3, pcs)]
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, pointStageCall{
		Shape: shape, Pipeline: pipeline, pcs: pcs,
		StartMs: float64(began.Sub(h.started)) / float64(time.Millisecond),
		Millis:  float64(elapsed) / float64(time.Millisecond),
	})
}

func (h *pointStageHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		if !h.active.Load() {
			return next(ctx, cmd)
		}
		began := time.Now()
		err := next(ctx, cmd)
		elapsed := time.Since(began)
		h.record(compactionProfileCategory(cmd), false, began, elapsed)
		h.overhead.Add(int64(time.Since(began.Add(elapsed))))
		return err
	}
}

func (h *pointStageHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		if !h.active.Load() {
			return next(ctx, cmds)
		}
		began := time.Now()
		err := next(ctx, cmds)
		elapsed := time.Since(began)
		categories := make([]string, len(cmds))
		for i, c := range cmds {
			categories[i] = compactionProfileCategory(c)
		}
		h.record(compactionProfilePipelineShape(categories), true, began, elapsed)
		h.overhead.Add(int64(time.Since(began.Add(elapsed))))
		return err
	}
}

// Attribute complete public Go SQL point reads (statement creation, planning,
// full Arrow fetch, release and close) to the driver stages that issue their
// round trips. Unlike TestSnapshotPointProtocolProfile, each statement acquires
// and returns the connection's reusable execution pool as in production; the
// hook is added to that pool's client and to the connection's own client.
// Attributed and plain samples alternate so stack-capture cost is visible.
// This is diagnostic attribution, not Python/ADBC latency or server CPU.
func TestSnapshotPointStageProfile(t *testing.T) {
	if os.Getenv("REDIS_POINT_STAGE_PROFILE") == "" {
		t.Skip("set REDIS_POINT_STAGE_PROFILE on an exclusively owned, verified Software fixture")
	}
	h, raw, _ := newSnapshotHarnessMode(t, true, false)
	h.exec("CREATE TABLE point_stage(id BIGINT, amount BIGINT, label VARCHAR)")
	h.exec("INSERT INTO point_stage VALUES(1,9007199254740993,'first'),(2,-9223372036854775808,NULL),(3,9223372036854775807,'')")
	control := "point-stage:control"
	if err := raw.HSet(h.ctx, control, "id", "3", "amount", "9223372036854775807", "label", "").Err(); err != nil {
		t.Fatal(err)
	}
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	impl := stmt.(*statementImpl).conn
	_ = stmt.Close(h.ctx)
	hook := &pointStageHook{}
	addTestHook(impl.store.client, hook)
	hooked := map[*executionPool]bool{}
	idle := func() *executionPool {
		impl.store.mu.Lock()
		defer impl.store.mu.Unlock()
		return impl.store.idleExecution
	}
	type sample struct {
		Case          string           `json:"case"`
		Index         int              `json:"index"`
		Attributed    bool             `json:"attributed"`
		Millis        float64          `json:"ms"`
		ControlMillis float64          `json:"control_ms"`
		HookMillis    float64          `json:"hook_overhead_ms"`
		PoolReused    bool             `json:"pool_reused"`
		Calls         []pointStageCall `json:"calls,omitempty"`
	}
	var samples []sample
	samplesPerCase := 40
	run := func(name, predicate string, expected []string) {
		t.Helper()
		query := "SELECT id,amount,label FROM point_stage WHERE " + predicate
		check := func(rows []string, schema *arrow.Schema, i int) {
			if schema.NumFields() != 3 || schema.Field(0).Type.ID() != arrow.INT64 || schema.Field(1).Type.ID() != arrow.INT64 || schema.Field(2).Type.ID() != arrow.STRING || !reflect.DeepEqual(rows, expected) {
				t.Fatal("point result mismatch", name, i, rows)
			}
		}
		// Warm the execution pool and script policy. Each statement still takes
		// a fresh pin and performs current native ACL/ownership proofs.
		for i := 0; i < 8; i++ {
			rows, schema := h.query(query)
			check(rows, schema, -1)
		}
		for i := 0; i < samplesPerCase; i++ {
			before := idle()
			if before == nil {
				t.Fatal("no reusable execution pool before a measured statement")
			}
			if !hooked[before] {
				addTestHook(before.client, hook)
				hooked[before] = true
			}
			attributed := i%2 == 0
			hook.mu.Lock()
			hook.calls = nil
			hook.started = time.Now()
			hook.mu.Unlock()
			hook.overhead.Store(0)
			hook.active.Store(attributed)
			began := time.Now()
			rows, schema := h.query(query)
			elapsed := time.Since(began)
			hook.active.Store(false)
			check(rows, schema, i)
			hook.mu.Lock()
			calls := hook.calls
			hook.calls = nil
			hook.mu.Unlock()
			for j := range calls {
				calls[j].Frames = pointStageFrames(calls[j].pcs)
			}
			controlBegan := time.Now()
			values, err := raw.HGetAll(h.ctx, control).Result()
			controlMs := float64(time.Since(controlBegan)) / float64(time.Millisecond)
			if err != nil || len(values) != 3 || values["id"] != "3" || values["amount"] != "9223372036854775807" || values["label"] != "" {
				t.Fatal("invalid transport control")
			}
			hookMs := float64(hook.overhead.Load()) / float64(time.Millisecond)
			samples = append(samples, sample{name, i, attributed, float64(elapsed) / float64(time.Millisecond), controlMs, hookMs, idle() == before, calls})
		}
	}
	run("single_segment_hit", "__rowid=1", []string{"1|9007199254740993|first"})
	run("single_segment_absent", "__rowid=999", nil)
	// Two overlays stay below the four-segment background compaction trigger.
	h.exec("DELETE FROM point_stage WHERE __rowid=2")
	h.exec("UPDATE point_stage SET amount=9223372036854775807,label='' WHERE __rowid=1")
	s := snapshotTestStore(t, raw)
	check, pin, err := s.acquireSnapshot(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	meta, err := s.getTable(check, "public", "point_stage")
	if err != nil {
		pin.release()
		t.Fatal(err)
	}
	segments := len(meta.snapshotSegments())
	pin.release()
	if segments != 3 {
		t.Fatalf("overlay profile requires exactly three segments, got %d", segments)
	}
	run("overlay_newest", "__rowid=1", []string{"1|9223372036854775807|"})
	run("overlay_oldest", "__rowid=3", []string{"3|9223372036854775807|"})
	payload, err := json.Marshal(map[string]any{
		"scope":            "complete public Go SQL point reads with per-statement execution-pool reuse; hook innermost on the execution pool and connection clients; background compaction on its own unhooked pool; not Python/native timing or server CPU",
		"go":               runtime.Version(),
		"gomaxprocs":       runtime.GOMAXPROCS(0),
		"goos":             runtime.GOOS,
		"goarch":           runtime.GOARCH,
		"samples_per_case": samplesPerCase,
		"warmups_per_case": 8,
		"overlay_segments": segments,
		"samples":          samples,
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(payload), "rediss://") || strings.Contains(string(payload), snapshotPrefix) || strings.Contains(string(payload), control) {
		t.Fatal("private runtime identity in profile")
	}
	if out := os.Getenv("REDIS_POINT_STAGE_OUT"); out != "" {
		if err := os.WriteFile(out, payload, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("snapshot_point_stage_profile samples=%d bytes=%d", len(samples), len(payload))
}
