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
	"context"
	"os"
	"sync"
	"time"
)

// Partitioned reads record execution diagnostics as SQL executions do (#767).
// DuckDB's adbc_scanner reads READ_ONLY attachments through ExecutePartitions
// and ReadPartition. Each entry point owns one execution file; the executor its
// path creates later adopts it, so the scan counters, Redis wait timers and the
// connection's byte and command counters all reach that file.

// diagnosticsSlot is one entry point's pending execution file.
type diagnosticsSlot struct {
	path  string
	cfg   *clientConfig
	opts  diagnosticsOptions
	phase string

	mu       sync.Mutex
	d        *executionDiagnostics
	finish   func(string)
	finished bool
}

type diagnosticsSlotKey struct{}

// withDiagnosticsSlot reserves path for this execution. With no path and no
// heap profile directory there is no slot, and adoption and ending do nothing.
func withDiagnosticsSlot(ctx context.Context, path string, cfg *clientConfig, opts diagnosticsOptions, phase string) (context.Context, *diagnosticsSlot) {
	if path == "" && opts.heapDir == "" {
		return ctx, nil
	}
	slot := &diagnosticsSlot{path: path, cfg: cfg, opts: opts, phase: phase}
	return context.WithValue(ctx, diagnosticsSlotKey{}, slot), slot
}

// adoptDiagnostics starts ctx's slot on e, the executor the execution runs. A
// later executor of the same execution shares the started diagnostics. The
// returned context carries them for the Redis wait timers.
func adoptDiagnostics(ctx context.Context, e *executor) context.Context {
	slot, _ := ctx.Value(diagnosticsSlotKey{}).(*diagnosticsSlot)
	if slot == nil {
		return ctx
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.finished {
		return ctx
	}
	if slot.d == nil {
		slot.finish = e.startDiagnosticsStatus(slot.path, slot.cfg, slot.opts)
		slot.d = e.diagnostics
		slot.d.setPhase(slot.phase)
	} else {
		e.diagnostics = slot.d
	}
	return context.WithValue(ctx, diagnosticsContextKey{}, slot.d)
}

// end writes the final status once. A slot that no executor adopted (the
// execution failed before it planned) still records the outcome.
func (slot *diagnosticsSlot) end(status string) {
	if slot == nil {
		return
	}
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.finished {
		return
	}
	slot.finished = true
	if slot.finish == nil {
		slot.finish = (&executor{}).startDiagnosticsStatus(slot.path, slot.cfg, slot.opts)
	}
	slot.finish(status)
}

func (slot *diagnosticsSlot) endWith(err error) {
	if err != nil {
		slot.end("execute_failed")
	} else {
		slot.end("execute_returned")
	}
}

// endWithStream ends a partition read's slot when its execution transport
// finishes, which the returned reader's own close path does (see
// executionTransport.reader): at its end, on Release, or when it closes for an
// error or cancellation. The final status is written before that close
// returns. The reader's lifecycle is unchanged. stream_failed means it closed
// with an error.
func (slot *diagnosticsSlot) endWithStream(transport *executionTransport) {
	if slot == nil {
		return
	}
	if transport == nil {
		slot.end("execute_returned")
		return
	}
	transport.onEnd(func(err error) {
		if err != nil {
			slot.end("stream_failed")
		} else {
			slot.end("stream_closed")
		}
	})
}

// connectionDiagnosticsPath is a new execution file in the connection's
// diagnostics directory, or "" without one. Partition reads have no statement.
func connectionDiagnosticsPath(c *connectionImpl, start time.Time) string {
	if c.diagnosticsDir == "" {
		return ""
	}
	_ = os.MkdirAll(c.diagnosticsDir, 0o700)
	return diagnosticsExecutionFile(c.diagnosticsDir, start)
}
