// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

const tpchQ19SQLSHA256 = "341f97d1f74deb30aca2a8b0ee849772a3b0e098a06cf12266c63573cb985478"

type tpchQ19Dispatch struct {
	Client   string         `json:"client"`
	Commands map[string]int `json:"commands"`
	Pipeline bool           `json:"pipeline"`
	StartNS  int64          `json:"start_ns"`
	Elapsed  int64          `json:"elapsed_ns"`
}

func tpchQ19CommandRole(command string, frames []string) string {
	called := func(names ...string) bool {
		return slices.ContainsFunc(frames, func(frame string) bool {
			for _, name := range names {
				if strings.HasSuffix(frame, "."+name) {
					return true
				}
			}
			return false
		})
	}
	switch strings.ToLower(command) {
	case "ft.search":
		switch {
		case called("countMatches", "countSnapshotCandidates"):
			return "search_cost_count"
		case called("readCompleteUnion"):
			return "search_complete_candidates"
		case called("head"):
			return "search_candidate_window"
		default:
			return "search_other"
		}
	case "ft.info":
		if called("keyTagAttrs") {
			return "search_key_mirror_info"
		}
		return "search_index_info"
	case "ft.aggregate":
		return "search_aggregate_open"
	case "ft.cursor":
		if called("close") {
			return "search_cursor_close"
		}
		return "search_cursor_read"
	case "get":
		if called("snapshotSearchable", "rowSequence") {
			return "row_sequence"
		}
		return "get"
	case "control_acquire", "control_valid", "control_release", "control_renew",
		"hget", "hmget", "hgetall", "hlen", "exists", "zcard", "zmscore",
		"config", "fcall", "fcall_ro", "arrow.hmget", "arrow.hashfilter":
		return strings.ToLower(command)
	default:
		return "other"
	}
}

func tpchQ19Dispatches(hook *pointStageHook, client string) []tpchQ19Dispatch {
	hook.mu.Lock()
	defer hook.mu.Unlock()
	out := make([]tpchQ19Dispatch, 0, len(hook.calls))
	for _, call := range hook.calls {
		counts := make(map[string]int)
		frames := pointStageFrames(call.pcs)
		for _, entry := range strings.Split(call.Shape, ",") {
			command, rawCount, listed := strings.Cut(entry, "*")
			count := 1
			if listed {
				if n, err := strconv.Atoi(rawCount); err == nil && n > 0 {
					count = n
				}
			}
			counts[tpchQ19CommandRole(command, frames)] += count
		}
		out = append(out, tpchQ19Dispatch{client, counts, call.Pipeline,
			int64(call.StartMs * float64(time.Millisecond)), int64(call.Millis * float64(time.Millisecond))})
	}
	return out
}

// Read only an already-loaded owned TPC-H fixture with its benchmark
// principal and settings. Export fixed command roles, counts and monotonic
// intervals. Raw commands, SQL, stacks, keys, values and endpoints stay local.
func TestTPCHQ19SearchPhaseProfile(t *testing.T) {
	path := os.Getenv("REDIS_TPCH_Q19_PHASE_SQL")
	if path == "" {
		t.Skip("set REDIS_TPCH_Q19_PHASE_SQL for a verified, loaded dedicated fixture")
	}
	sql, err := os.ReadFile(path)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(sql)) != tpchQ19SQLSHA256 {
		t.Fatal("the diagnostic requires the exact canonical TPC-H Q19 SQL")
	}
	expected, ok := new(big.Rat).SetString(os.Getenv("REDIS_TPCH_Q19_PHASE_EXPECTED_REVENUE"))
	if !ok {
		t.Fatal("the diagnostic requires the independently verified Q19 revenue")
	}
	uri := os.Getenv("REDIS_URI")
	if uri == "" {
		t.Fatal("the loaded fixture URI is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	options := retainedTestDatabaseOptions(map[string]string{
		adbc.OptionKeyURI: uri, OptionStringBackend: "arrow", OptionStringFlex: "false",
		OptionStringStatementTimeout: "60s", OptionStringTelemetryEnabled: "false",
	})
	for key, env := range map[string]string{
		OptionStringQueryWorkers:      "REDIS_TPCH_Q19_PHASE_WORKERS",
		OptionStringQueryWorkerBudget: "REDIS_TPCH_Q19_PHASE_WORKER_BUDGET",
	} {
		if value := os.Getenv(env); value != "" {
			options[key] = value
		}
	}
	db, err := NewDriver(memory.DefaultAllocator).NewDatabaseWithContext(ctx, options)
	if err != nil {
		t.Fatal("failed to configure the fixture connection")
	}
	defer db.Close(context.Background())
	con, err := db.Open(ctx)
	if err != nil {
		t.Fatal("failed to open the fixture connection")
	}
	defer con.Close(context.Background())
	st, err := con.NewStatement(ctx)
	if err != nil {
		t.Fatal("failed to create the fixture statement")
	}
	store := st.(*statementImpl).conn.store
	st.Close(ctx)
	run := func() map[string]int64 {
		t.Helper()
		st, err := con.NewStatement(ctx)
		if err != nil {
			t.Fatal("failed to create the fixture statement")
		}
		defer st.Close(context.Background())
		set := st.(adbc.GetSetOptionsWithContext)
		for key, value := range map[string]string{
			OptionStringScanTransport: "arrow", OptionStringArrowCompute: "true",
			OptionStringStreamResults: "false", OptionStringAggregatePushdown: PushdownExact,
		} {
			if set.SetOption(ctx, key, value) != nil {
				t.Fatal("failed to configure the fixture statement")
			}
		}
		if st.SetSqlQuery(ctx, string(sql)) != nil {
			t.Fatal("the fixture statement rejected canonical SQL")
		}
		reader, _, err := st.ExecuteQuery(ctx)
		if err != nil {
			t.Fatal("the fixture statement failed")
		}
		defer reader.Release()
		var rows int64
		for reader.Next() {
			batch := reader.RecordBatch()
			if batch.NumCols() != 1 || batch.NumRows() != 1 || batch.Column(0).IsNull(0) {
				t.Fatal("unexpected Q19 result shape")
			}
			got, ok := new(big.Rat).SetString(batch.Column(0).ValueStr(0))
			if !ok || got.Cmp(expected) != 0 {
				t.Fatal("Q19 result differs from its independently verified revenue")
			}
			rows++
		}
		if rows != 1 || reader.Err() != nil {
			t.Fatal("Q19 did not return its complete single row")
		}
		raw, err := set.GetOption(ctx, OptionStringArrowScanMetrics)
		var metrics map[string]int64
		if err != nil || json.Unmarshal([]byte(raw), &metrics) != nil {
			t.Fatal("Q19 Arrow counters unavailable")
		}
		return metrics
	}
	run()
	run()
	idle := func() *executionPool {
		store.mu.Lock()
		defer store.mu.Unlock()
		return store.idleExecution
	}
	pool := idle()
	if pool == nil || pool.client == store.client {
		t.Fatal("Q19 did not create a separate reusable execution client")
	}
	var maintenance, foreground pointStageHook
	addTestHook(store.client, &maintenance)
	addTestHook(pool.client, &foreground)
	start := time.Now()
	maintenance.started, foreground.started = start, start
	maintenance.active.Store(true)
	foreground.active.Store(true)
	work := run()
	elapsed := time.Since(start)
	maintenance.active.Store(false)
	foreground.active.Store(false)
	if idle() != pool || work["compute_semijoin_pages"] == 0 || work["managed_table_join_plans"] != 0 {
		t.Fatal("Q19 did not retain the warmed selective Search and Arrow membership route")
	}
	dispatches := append(tpchQ19Dispatches(&maintenance, "maintenance"), tpchQ19Dispatches(&foreground, "execution")...)
	slices.SortStableFunc(dispatches, func(a, b tpchQ19Dispatch) int { return cmp.Compare(a.StartNS, b.StartNS) })
	if len(dispatches) == 0 || len(dispatches) > 256 {
		t.Fatal("unexpected diagnostic dispatch count")
	}
	counters := map[string]int64{}
	for _, name := range []string{"wire_batches", "ipc_bytes", "compute_rows", "compute_semijoin_pages", "request_ns", "decode_ns"} {
		counters[name] = work[name]
	}
	payload, err := json.Marshal(map[string]any{
		"elapsed_ns": elapsed.Nanoseconds(), "verified_rows": 1, "dispatches": dispatches, "arrow": counters,
		"hook_overhead_ns": maintenance.overhead.Load() + foreground.overhead.Load(),
	})
	if err != nil {
		t.Fatal("failed to encode Q19 dispatch counts")
	}
	t.Logf("TPCH_Q19_SEARCH_PHASES %s", payload)
}
