// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow/memory"
	goredis "github.com/redis/go-redis/v9"
)

const tpchQ19ReceiverSQLSHA256 = "341f97d1f74deb30aca2a8b0ee849772a3b0e098a06cf12266c63573cb985478"

// Inspect only replies the ordinary complete candidate reader actually
// receives. The hook does not issue another command or modify the reply.
type tpchQ19CompleteReceiverHook struct {
	mu      sync.Mutex
	counts  []int64
	invalid bool
}

func (*tpchQ19CompleteReceiverHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }

func (*tpchQ19CompleteReceiverHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}

func q19CompleteReceiverCall() bool {
	var pcs [32]uintptr
	n := runtime.Callers(2, pcs[:])
	frames := runtime.CallersFrames(pcs[:n])
	for {
		frame, more := frames.Next()
		if strings.HasSuffix(frame.Function, ".readCompleteUnion") {
			return true
		}
		if !more {
			return false
		}
	}
}

func (h *tpchQ19CompleteReceiverHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, command goredis.Cmder) error {
		complete := strings.EqualFold(command.Name(), "FT.SEARCH") && q19CompleteReceiverCall()
		err := next(ctx, command)
		if !complete {
			return err
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		reply, ok := command.(*goredis.Cmd)
		if !ok || err != nil || reply.Err() != nil || len(h.counts) >= 2 || snapshotReplyWarning(reply.Val()) {
			h.invalid = true
			return err
		}
		count, countErr := parseSearchCount(reply.Val())
		keys, keyErr := parseSearchKeys(reply.Val())
		if countErr != nil || keyErr != nil || count != int64(len(keys)) {
			h.invalid = true
			return err
		}
		h.counts = append(h.counts, count)
		return err
	}
}

type tpchQ19CompleteReceiverCase struct {
	Gate                 int   `json:"gate"`
	FirstReceiverRows    int64 `json:"first_receiver_rows"`
	LookupReceiverRows   int64 `json:"lookup_receiver_rows"`
	CompleteReads        int64 `json:"complete_reads"`
	CompleteHits         int64 `json:"complete_hits"`
	CandidateWindowReads int64 `json:"candidate_window_reads"`
	ArrowPages           int64 `json:"arrow_semijoin_pages"`
	ArrowRows            int64 `json:"arrow_rows"`
	WireBatches          int64 `json:"wire_batches"`
	IPCBytes             int64 `json:"ipc_bytes"`
	RangeMerges          int64 `json:"range_merges"`
	RangeInputArms       int64 `json:"range_input_arms"`
}

func TestTPCHQ19CompleteReceiverCounts(t *testing.T) {
	path := os.Getenv("REDIS_TPCH_Q19_PHASE_SQL")
	if path == "" {
		t.Skip("set REDIS_TPCH_Q19_PHASE_SQL for a verified, loaded dedicated fixture")
	}
	sql, err := os.ReadFile(path)
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(sql)) != tpchQ19ReceiverSQLSHA256 {
		t.Fatal("the diagnostic requires the exact canonical TPC-H Q19 SQL")
	}
	expected, ok := new(big.Rat).SetString(os.Getenv("REDIS_TPCH_Q19_PHASE_EXPECTED_REVENUE"))
	canonical, _ := new(big.Rat).SetString("168597.2860")
	if !ok || expected.Cmp(canonical) != 0 {
		t.Fatal("the diagnostic requires the independently verified canonical Q19 revenue")
	}
	for _, gate := range []string{localJoinDisjunctionOption, boundedJoinSearchCostOption, "REDIS_ARROW_SMALL_JOIN_COMPLETE_CANDIDATES"} {
		if os.Getenv(gate) != "1" {
			t.Fatal("the diagnostic requires the pinned Q19 optimizer settings")
		}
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
	t.Setenv(localJoinSearchRangeUnionOption, "0")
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
	hook := &tpchQ19CompleteReceiverHook{}
	addTestHook(pool.client, hook)
	var cases []tpchQ19CompleteReceiverCase
	for mode := range 2 {
		t.Setenv(localJoinSearchRangeUnionOption, strconv.Itoa(mode))
		work := run()
		hook.mu.Lock()
		counts := slices.Clone(hook.counts)
		invalid := hook.invalid
		hook.counts, hook.invalid = nil, false
		hook.mu.Unlock()
		if invalid || idle() != pool || !slices.Equal(counts, []int64{42, 25}) {
			t.Fatalf("unexpected complete receiver cardinalities in gate %d", mode)
		}
		// The receiver parses every row ID and validates its directory before
		// reporting each ordinary hit. Check the existing raw route counters.
		keys := []string{"small_join_complete_candidate_reads", "small_join_complete_candidate_hits",
			"snapshot_candidate_window_reads", "compute_semijoin_pages", "compute_rows",
			"wire_batches", "ipc_bytes", "local_join_search_range_merges", "local_join_search_range_input_arms"}
		expected := []int64{2, 2, 0, 1, 67, 2, 14288, int64(mode), int64(3 * mode)}
		for i, key := range keys {
			got, present := work[key]
			if !present || got != expected[i] {
				t.Fatalf("unexpected numeric counter %s in gate %d", key, mode)
			}
		}
		cases = append(cases, tpchQ19CompleteReceiverCase{mode, counts[0], counts[1],
			work[keys[0]], work[keys[1]], work[keys[2]], work[keys[3]], work[keys[4]],
			work[keys[5]], work[keys[6]], work[keys[7]], work[keys[8]]})
	}
	receipt, err := json.Marshal(struct {
		Query          int                           `json:"query"`
		DiagnosticOnly bool                          `json:"diagnostic_only"`
		SQLSHA256      string                        `json:"sql_sha256"`
		ExactScalar    bool                          `json:"exact_scalar"`
		Cases          []tpchQ19CompleteReceiverCase `json:"cases"`
	}{19, true, tpchQ19ReceiverSQLSHA256, true, cases})
	if err != nil {
		t.Fatal("could not encode the numeric receipt")
	}
	t.Logf("Q19_COMPLETE_RECEIVERS %s", receipt)
}
