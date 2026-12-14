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
	"sync"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	goredis "github.com/redis/go-redis/v9"
)

// prefetchOrderHook numbers every command, and records the first FT.SEARCH
// of a large key union (the fact's demand, or a batch of it) and the last
// HMGET that reads field (a column of the last dimension prepared).
type prefetchOrderHook struct {
	field string
	mu    sync.Mutex
	seq   int
	// firstUnion and lastRead are 0 when not seen.
	firstUnion, lastRead int
}

func (h *prefetchOrderHook) see(c goredis.Cmder) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	args := c.Args()
	switch c.Name() {
	case "ft.search":
		if len(args) <= 2 || h.firstUnion != 0 {
			break
		}
		// The fact's demand is a NUMERIC union (`@k:[v v] | …`), which
		// flexUnionBatchSize reads here in batches of 31-32 ranges, or, on a
		// column with a TAG key mirror, one TAG union (`@__adbc_ktag_k:{v|…}`,
		// keyTagUnionQuery).
		q, sep, least := fmt.Sprint(args[2]), " | ", flexUnionMinBatchTerms/2
		if strings.Contains(q, "@"+keyTagPrefix) {
			sep, least = "|", 100
		}
		if strings.Count(q, sep) >= least {
			h.firstUnion = h.seq
		}
	case "hmget", "fcall_ro":
		_, fields := hashReadTestSelectors(c)
		for _, a := range fields {
			if a == h.field {
				h.lastRead = h.seq
			}
		}
	}
}

func (h *prefetchOrderHook) reset() {
	h.mu.Lock()
	h.seq, h.firstUnion, h.lastRead = 0, 0, 0
	h.mu.Unlock()
}

func (h *prefetchOrderHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *prefetchOrderHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, c goredis.Cmder) error { h.see(c); return next(ctx, c) }
}
func (h *prefetchOrderHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cs []goredis.Cmder) error {
		for _, c := range cs {
			h.see(c)
		}
		return next(ctx, cs)
	}
}

// A TPC-H Q9-shaped streamed snowflake with Flex: the filtered part
// dimension's keys are the fact's only demand, and the unfiltered supplier
// (⋈ nation), partsupp and orders dimensions each have more rows than an
// unfiltered demand accepts. The fact's complete candidates are then read
// while those dimensions are prepared (factPrefetch), and give the eager
// join's exact result. When a later unfiltered dimension does add a demand
// (orders with few distinct keys), the final query differs: the read started
// after part goes unused, and the fact is read again, still exactly. With
// that small demand the fact is not a large Flex demand, so it is read by the
// serial streamed join (the snowflake plan stays the statement's plan).
func TestSQLFlexSnowflakeFactPrefetch(t *testing.T) {
	h := newSQLHarnessWithOptions(t, map[string]string{OptionStringFlex: "true", OptionStringQueryWorkers: "4", OptionStringQueryWorkerBudget: "4"})
	hook := &prefetchOrderHook{field: "o_year"}
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Statements run on the connection's execution pool: hook a fresh one and
	// leave it idle, so the executions below reuse it.
	impl := st.(*statementImpl).conn
	pool := impl.newExecutionPool(impl.timeouts)
	addTestHook(pool.client, hook)
	impl.store.idleExecution = pool
	if err := st.Close(h.ctx); err != nil {
		t.Fatal(err)
	}
	tables := []string{"it_pf_part", "it_pf_supp", "it_pf_nation", "it_pf_ps", "it_pf_orders", "it_pf_orders9", "it_pf_li"}
	h.dropTables(tables...)
	t.Cleanup(func() { h.dropTables(tables...) })
	h.exec("CREATE TABLE it_pf_part (p_partkey BIGINT, p_name VARCHAR)")
	h.exec("CREATE TABLE it_pf_supp (s_suppkey BIGINT, s_nationkey BIGINT)")
	h.exec("CREATE TABLE it_pf_nation (n_nationkey BIGINT, n_name VARCHAR)")
	h.exec("CREATE TABLE it_pf_ps (ps_partkey BIGINT, ps_suppkey BIGINT, ps_cost BIGINT)")
	h.exec("CREATE TABLE it_pf_orders (o_orderkey BIGINT, o_year BIGINT)")
	h.exec("CREATE TABLE it_pf_li (l_orderkey BIGINT, l_partkey BIGINT, l_suppkey BIGINT, l_qty BIGINT)")
	// Every third part is green: 1,000 sparse keys, each its own union term.
	h.exec("INSERT INTO it_pf_part SELECT i, CASE WHEN i % 3 = 0 THEN 'dark green' ELSE 'blue' END FROM generate_series(1, 3000) AS g(i)")
	h.exec("INSERT INTO it_pf_supp SELECT i, i % 5 FROM generate_series(1, 1200) AS g(i)")
	h.exec("INSERT INTO it_pf_nation SELECT i, 'N' || i FROM generate_series(0, 4) AS g(i)")
	// One partsupp row per (part, supplier) pair the lineitems use, and more.
	h.exec("INSERT INTO it_pf_ps SELECT i % 3000 + 1, i % 1200 + 1, i % 7 FROM generate_series(1, 9000) AS g(i)")
	h.exec("INSERT INTO it_pf_orders SELECT i, 1990 + i % 9 FROM generate_series(1, 2400) AS g(i)")
	// The same number of orders rows, with only 9 distinct order keys.
	h.exec("CREATE TABLE it_pf_orders9 (o_orderkey BIGINT, o_year BIGINT)")
	h.exec("INSERT INTO it_pf_orders9 SELECT i % 9 + 1, 1990 + i % 9 FROM generate_series(1, 2400) AS g(i)")
	// i % 3000 + 1 and i % 1200 + 1 are the partsupp keys of row i.
	h.exec("INSERT INTO it_pf_li SELECT i % 2400 + 1, i % 3000 + 1, i % 1200 + 1, i % 11 FROM generate_series(1, 9000) AS g(i)")
	oldFact, oldDim := snowflakeMinFactRows, snowflakeParallelDimensionRows
	snowflakeMinFactRows, snowflakeParallelDimensionRows = 1, 1
	defer func() { snowflakeMinFactRows, snowflakeParallelDimensionRows = oldFact, oldDim }()

	const q9 = `SELECT n_name, o_year, sum(l_qty * 10 - ps_cost * l_qty), count(*)
		FROM it_pf_part, it_pf_supp, it_pf_li, it_pf_ps, it_pf_orders, it_pf_nation
		WHERE s_suppkey = l_suppkey AND ps_suppkey = l_suppkey AND ps_partkey = l_partkey AND p_partkey = l_partkey
		AND o_orderkey = l_orderkey AND s_nationkey = n_nationkey AND p_name LIKE '%green%'
		GROUP BY n_name, o_year ORDER BY n_name, o_year DESC`
	run := func(sql string) ([]string, map[string]any) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "plan.json")
		q, err := h.conn.NewStatement(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer q.Close(h.ctx)
		if err := q.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, path); err != nil {
			t.Fatal(err)
		}
		if err := q.SetSqlQuery(h.ctx, sql); err != nil {
			t.Fatal(err)
		}
		hook.reset()
		r, _, err := q.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		rows := snowflakeReaderRows(r)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var sample map[string]any
		if err := json.Unmarshal(b, &sample); err != nil {
			t.Fatal(err)
		}
		plan, _ := sample["plan"].(map[string]any)
		return rows, plan
	}
	eager := func(sql string) []string {
		t.Helper()
		snowflakeMinFactRows = 1 << 40
		defer func() { snowflakeMinFactRows = 1 }()
		rows, plan := run(sql)
		if fmt.Sprint(plan["kind"]) == "parallel_streaming_star_join" {
			t.Fatalf("the reference join streamed: %v", plan)
		}
		return rows
	}

	want := eager(q9)
	if len(want) < 10 {
		t.Fatalf("the reference join returned %d groups, want the fixture's nation-year groups", len(want))
	}
	got, plan := run(q9)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("streamed join returned\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if plan["kind"] != "parallel_streaming_star_join" || plan["complete_flex_candidates"] != true || plan["prefetched_candidates"] != true {
		t.Fatalf("the fact did not read prefetched complete Flex candidates: %v", plan)
	}
	hook.mu.Lock()
	firstUnion, lastRead := hook.firstUnion, hook.lastRead
	hook.mu.Unlock()
	if firstUnion == 0 || lastRead == 0 || firstUnion > lastRead {
		t.Fatalf("the fact's key union (command %d) did not start before the orders dimension's last read (command %d)", firstUnion, lastRead)
	}

	// Orders with only 9 distinct join keys: an unfiltered dimension whose
	// demand the final query adds. The prediction made after part still
	// starts the read, and the fact must not use it.
	q9Few := strings.Replace(q9, "it_pf_orders,", "it_pf_orders9,", 1)
	want = eager(q9Few)
	got, plan = run(q9Few)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("streamed join with an orders demand returned\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if plan["prefetched_candidates"] == true {
		t.Fatalf("the fact used a prefetch for another demand: %v", plan)
	}
	if plan["kind"] != "streaming_snowflake_join" || plan["fact_prefetch_after_dimensions"] != float64(1) {
		t.Fatalf("want the snowflake plan of a read started after the first dimension and not used: %v", plan)
	}
}
