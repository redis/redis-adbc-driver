// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
)

// Opt-in execution diagnostics aids (#760). Both are database and connection
// options, inherited like adbc.redis.execution_diagnostics_file's directory,
// and both are off by default.
//
//   - adbc.redis.execution_diagnostics_stages (0 to maxDiagnosticsStages)
//     keeps a bounded plan history in the diagnostics file: each stage's plan
//     with the phase and counters at the time a later plan replaced it.
//   - adbc.redis.execution_heap_profile_dir names a directory for Go heap
//     profiles (pprof): one every heapProfileTicks diagnostics ticks while an
//     execution runs, numbered from 0001, of which the newest heapProfileFiles
//     are kept, and one when it ends. The profiles are of the whole process.
//
// Neither records SQL text or values beyond what diagnostics already record:
// stages are the plans the file already shows, and heap profiles hold
// allocation sites and sizes only.
const (
	OptionIntExecutionDiagnosticsStages = "adbc.redis.execution_diagnostics_stages"
	OptionStringExecutionHeapProfileDir = "adbc.redis.execution_heap_profile_dir"

	maxDiagnosticsStages = 1000
)

var (
	// diagnosticsTick is the sampler's interval. Tests shorten it.
	diagnosticsTick = time.Second
	// heapProfileTicks is how many ticks apart heap profiles are written.
	heapProfileTicks = 10
	// heapProfileFiles bounds one execution's periodic profiles.
	heapProfileFiles = 30
)

type diagnosticsOptions struct {
	stages  int
	heapDir string
}

func (o diagnosticsOptions) get(key string) (string, bool) {
	switch key {
	case OptionIntExecutionDiagnosticsStages:
		return strconv.Itoa(o.stages), true
	case OptionStringExecutionHeapProfileDir:
		return o.heapDir, true
	}
	return "", false
}

// set applies key if it is one of these options.
func (o *diagnosticsOptions) set(key, value string) (bool, error) {
	switch key {
	case OptionIntExecutionDiagnosticsStages:
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil || n < 0 || n > maxDiagnosticsStages {
			return true, errorf(adbc.StatusInvalidArgument, "%s must be an integer from 0 (off) to %d", key, maxDiagnosticsStages)
		}
		o.stages = n
		return true, nil
	case OptionStringExecutionHeapProfileDir:
		if value != "" {
			if info, err := os.Stat(value); err == nil && !info.IsDir() {
				return true, errorf(adbc.StatusInvalidArgument, "%s: %s is not a directory", key, value)
			}
		}
		o.heapDir = value
		return true, nil
	}
	return false, nil
}

// stageHistory is the bounded list of an execution's earlier plan stages.
type stageHistory struct {
	mu      sync.Mutex
	limit   int // stages in the file, the current one included
	seq     int // the current stage's number, from 1; 0 before the first plan
	ended   []json.RawMessage
	dropped int
}

// stageSnapshot is a stage's plan with the phase and the execution's
// cumulative counters when it ended (or now, for the current stage).
func (d *executionDiagnostics) stageSnapshot(seq int, plan *json.RawMessage, current bool) json.RawMessage {
	phase := "planning"
	if p := d.phase.Load(); p != nil {
		phase = *p
	}
	var p any
	if plan != nil {
		p = *plan
	}
	b, err := json.Marshal(map[string]any{
		"stage": seq, "current": current, "phase": phase, "plan": p,
		"elapsed_seconds": time.Since(d.started).Seconds(),
		"processed_rows":  d.processed.Load(), "matched_rows": d.matched.Load(),
		"redis_commands": d.commands.Load(), "connection_read_bytes": d.readBytes.Load(),
	})
	if err != nil {
		return nil
	}
	return b
}

// nextStage ends the current stage and makes plan the current one. The lock
// keeps the two together when sub-plans set their plans concurrently.
func (d *executionDiagnostics) nextStage(plan *json.RawMessage) {
	h := d.stages
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.seq > 0 {
		if s := d.stageSnapshot(h.seq, d.plan.Load(), false); s != nil {
			h.ended = append(h.ended, s)
		}
		if keep := h.limit - 1; len(h.ended) > keep {
			h.dropped += len(h.ended) - keep
			h.ended = append([]json.RawMessage(nil), h.ended[len(h.ended)-keep:]...)
		}
	}
	h.seq++
	d.plan.Store(plan)
}

// stageList is the stages for a snapshot: the ended ones kept, then the
// current one.
func (d *executionDiagnostics) stageList() ([]json.RawMessage, int) {
	h := d.stages
	h.mu.Lock()
	defer h.mu.Unlock()
	out := append([]json.RawMessage(nil), h.ended...)
	if h.seq > 0 {
		if s := d.stageSnapshot(h.seq, d.plan.Load(), true); s != nil {
			out = append(out, s)
		}
	}
	return out, h.dropped
}

// heapProfiler writes one execution's heap profiles.
type heapProfiler struct {
	prefix  string // <dir>/<start>-<pid>-<sequence>.heap-
	ticks   int
	written int // periodic profiles written so far
}

func newHeapProfiler(dir string, start time.Time) *heapProfiler {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil
	}
	name := strings.TrimSuffix(filepath.Base(diagnosticsExecutionFile(dir, start)), ".execution.json")
	return &heapProfiler{prefix: filepath.Join(dir, name) + ".heap-"}
}

func (p *heapProfiler) periodic(n int) string { return fmt.Sprintf("%s%04d.pb.gz", p.prefix, n) }

// tick writes a periodic profile every heapProfileTicks calls and removes the
// one heapProfileFiles before it, so at most heapProfileFiles remain.
func (p *heapProfiler) tick() {
	p.ticks++
	if p.ticks%heapProfileTicks != 0 {
		return
	}
	p.written++
	writeHeapProfile(p.periodic(p.written))
	if old := p.written - heapProfileFiles; old > 0 {
		_ = os.Remove(p.periodic(old))
	}
}

func (p *heapProfiler) final() { writeHeapProfile(p.prefix + "final.pb.gz") }

// writeHeapProfile replaces path atomically with a gzipped pprof heap
// profile. Failures are ignored, like other diagnostics file failures.
func writeHeapProfile(path string) {
	f, err := os.CreateTemp(filepath.Dir(path), ".redis-adbc-heap-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	err = pprof.Lookup("heap").WriteTo(f, 0)
	closeErr := f.Close()
	if err == nil && closeErr == nil {
		_ = os.Rename(f.Name(), path)
	}
}
