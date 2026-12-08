// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// unionTermsHook records the largest key union one FT.SEARCH sends, and how
// many send more than half of flexUnionMinBatchTerms terms.
type unionTermsHook struct{ most, large atomic.Int64 }

func (h *unionTermsHook) see(c goredis.Cmder) {
	if c.Name() != "ft.search" || len(c.Args()) < 3 {
		return
	}
	n := int64(strings.Count(fmt.Sprint(c.Args()[2]), " | ") + 1)
	if n > flexUnionMinBatchTerms/2 {
		h.large.Add(1)
	}
	for {
		m := h.most.Load()
		if n <= m || h.most.CompareAndSwap(m, n) {
			return
		}
	}
}
func (h *unionTermsHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *unionTermsHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, c goredis.Cmder) error { h.see(c); return next(ctx, c) }
}
func (h *unionTermsHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cs []goredis.Cmder) error {
		for _, c := range cs {
			h.see(c)
		}
		return next(ctx, cs)
	}
}

// With Flex, a streamed join's large fact key demand reads its complete
// candidates as batches, a 1,000-key demand's of flexUnionMinBatchTerms keys
// (flexUnionBatchSize), and returns exactly the join's rows. At SF1, TPC-H
// Q9's 10,664 green parts took 151 s with one FT.SEARCH and 47 s with batches.
func TestSQLFlexKeyUnionBatches(t *testing.T) {
	h := newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "true", OptionStringQueryWorkers: "4", OptionStringQueryWorkerBudget: "4"})
	// An index created as before TAG key mirrors (keyTagMirrors), as an older
	// driver's is: the key demand stays a NUMERIC union, whose batches this
	// test covers. TestSQLFlexTagKeyMirror covers mirrored indexes.
	defer func(v bool) { keyTagMirrors = v }(keyTagMirrors)
	keyTagMirrors = false
	hook := &unionTermsHook{}
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Statements run on the connection's execution pool: hook a fresh one and
	// leave it idle, so the execution below reuses it.
	impl := st.(*statementImpl).conn
	addTestHook(impl.store.client, hook)
	pool := impl.newExecutionPool(impl.timeouts)
	addTestHook(pool.client, hook)
	impl.store.idleExecution = pool
	if err := st.Close(h.ctx); err != nil {
		t.Fatal(err)
	}
	h.dropTables("it_fub_d", "it_fub_f")
	t.Cleanup(func() { h.dropTables("it_fub_d", "it_fub_f") })
	h.exec("CREATE TABLE it_fub_d (k BIGINT, name VARCHAR)")
	h.exec("CREATE TABLE it_fub_f (id BIGINT, k BIGINT, v BIGINT)")
	// Every third key is green: 1,000 keys, no two consecutive, so each is
	// its own union term. Each key has three fact rows.
	h.exec("INSERT INTO it_fub_d SELECT i, CASE WHEN i % 3 = 0 THEN 'dark green' ELSE 'blue' END FROM generate_series(1, 3000) AS g(i)")
	h.exec("INSERT INTO it_fub_f SELECT i, i % 3000 + 1, i FROM generate_series(1, 9000) AS g(i)")
	count, sum := 0, 0
	for i := 1; i <= 9000; i++ {
		if (i%3000+1)%3 == 0 {
			count, sum = count+1, sum+i
		}
	}
	// Stream small tables as TPC-H's are (see TestSQLFlexSnowflakeSharedCandidates).
	oldFact, oldDim := snowflakeMinFactRows, snowflakeParallelDimensionRows
	snowflakeMinFactRows, snowflakeParallelDimensionRows = 1, 1
	defer func() { snowflakeMinFactRows, snowflakeParallelDimensionRows = oldFact, oldDim }()
	path := filepath.Join(t.TempDir(), "plan.json")
	q, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close(h.ctx)
	if err := q.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, path); err != nil {
		t.Fatal(err)
	}
	if err := q.SetSqlQuery(h.ctx, "SELECT count(*), sum(f.v) FROM it_fub_d d, it_fub_f f WHERE d.k = f.k AND d.name LIKE '%green%'"); err != nil {
		t.Fatal(err)
	}
	hook.most.Store(0)
	hook.large.Store(0)
	r, _, err := q.ExecuteQuery(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(snowflakeReaderRows(r), "\n"), fmt.Sprintf("%d/int64|%d/decimal(38, 0)", count, sum); got != want {
		t.Fatalf("join returned %q, want %q", got, want)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var sample map[string]any
	if err := json.Unmarshal(b, &sample); err != nil {
		t.Fatal(err)
	}
	if plan, _ := sample["plan"].(map[string]any); plan["kind"] != "parallel_streaming_star_join" || plan["complete_flex_candidates"] != true {
		t.Fatalf("the fact demand did not read shared Flex candidates: %v", plan)
	}
	if m := hook.most.Load(); m > flexUnionMinBatchTerms {
		t.Errorf("one FT.SEARCH sent %d key terms, want at most %d", m, flexUnionMinBatchTerms)
	}
	if n, want := hook.large.Load(), int64(1000/flexUnionMinBatchTerms); n < want {
		t.Errorf("%d FT.SEARCH calls of over %d terms, want the demand's %d full batches", n, flexUnionMinBatchTerms/2, want)
	}
}
