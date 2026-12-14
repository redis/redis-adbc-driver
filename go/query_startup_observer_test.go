// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func TestQueryStartupObserverFields(t *testing.T) {
	if !queryStartupClock(false).IsZero() {
		t.Fatal("disabled observer started a clock")
	}
	metrics := &arrowHashScanMetrics{}
	read := func() map[string]int64 {
		var out map[string]int64
		if err := json.Unmarshal([]byte(metrics.json()), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if _, found := read()["startup_parse_ns"]; found {
		t.Fatal("disabled observer emitted startup fields")
	}
	metrics.startup = &queryStartupMetrics{}
	metrics.startup.acquire.Store(9)
	metrics.startup.initialProof.Store(4)
	metrics.startup.parseCacheHit.Store(1)
	out := read()
	if out["startup_snapshot_acquire_ns"] != 9 || out["startup_initial_proof_ns"] != 4 ||
		out["startup_parse_cache_hit"] != 1 {
		t.Fatalf("unexpected startup fields: %v", out)
	}
	if wall, found := out["startup_snapshot_release_ns"]; !found || wall != 0 {
		t.Fatalf("untouched startup phase should be zero: %d (present=%v)", wall, found)
	}
}

func TestQueryStartupJoinMetricsScope(t *testing.T) {
	metrics := &arrowHashScanMetrics{}
	ctx := context.WithValue(t.Context(), arrowHashScanMetricsKey{}, metrics)
	items := []JoinClause{{Table: &TableName{Name: "a"}}, {Table: &TableName{Name: "b"}}}
	if queryStartupJoinMetrics(ctx, items) != nil {
		t.Fatal("disabled observer admitted a join")
	}
	metrics.startup = &queryStartupMetrics{}
	if queryStartupJoinMetrics(ctx, items) != metrics.startup {
		t.Fatal("plain FROM list did not share startup counters")
	}
	items[1] = JoinClause{Select: &SelectStmt{}}
	if queryStartupJoinMetrics(ctx, items) != nil {
		t.Fatal("nested derived planning would overlap join clocks")
	}
}

func TestQueryStartupObserverLive(t *testing.T) {
	if os.Getenv("REDIS_ARROW_QUERY_STARTUP_OBSERVER_EXTERNAL_TEST") != "1" {
		t.Skip("requires managed Redis Software with native Arrow")
	}
	h := openWith(t, os.Getenv("REDIS_URI"), retainedTestDatabaseOptions(map[string]string{OptionStringBackend: "arrow"}))
	names := []string{"it_startup_observer_a", "it_startup_observer_b"}
	h.dropTables(names...)
	t.Cleanup(func() { h.dropTables(names...) })
	h.exec("CREATE TABLE it_startup_observer_a AS SELECT * FROM (VALUES (1,2),(2,3)) AS x(k,n)")
	h.exec("CREATE TABLE it_startup_observer_b AS SELECT * FROM (VALUES (1,9),(2,10)) AS x(k,n)")
	stmt, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close(h.ctx)
	options := stmt.(adbc.GetSetOptionsWithContext)
	if err := options.SetOption(h.ctx, OptionStringStreamResults, "false"); err != nil {
		t.Fatal(err)
	}
	if err := stmt.SetSqlQuery(h.ctx, `SELECT a.k FROM it_startup_observer_a a,it_startup_observer_b b
		WHERE a.k=b.k AND a.n>100 GROUP BY a.k ORDER BY a.k`); err != nil {
		t.Fatal(err)
	}
	for i, mode := range []string{"1", "1", "0"} {
		t.Setenv(queryStartupObserverOption, mode)
		reader, count, err := stmt.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		var rows int64
		for reader.Next() {
			rows += reader.RecordBatch().NumRows()
		}
		err = reader.Err()
		reader.Release()
		if err != nil || rows != 0 || count != 0 {
			t.Fatalf("mode %s: empty result changed: rows %d count %d err %v", mode, rows, count, err)
		}
		raw, err := options.GetOption(h.ctx, OptionStringArrowScanMetrics)
		if err != nil {
			t.Fatal(err)
		}
		var metrics map[string]int64
		if err := json.Unmarshal([]byte(raw), &metrics); err != nil {
			t.Fatal(err)
		}
		if mode == "0" {
			if _, found := metrics["startup_parse_ns"]; found {
				t.Fatal("disabled observer leaked the previous execution's timings")
			}
			continue
		}
		for _, phase := range []string{
			"startup_parse_ns", "startup_snapshot_acquire_ns", "startup_initial_proof_ns",
			"startup_plan_ns", "startup_execute_ns", "startup_terminal_valid_ns",
			"startup_snapshot_release_ns", "startup_reader_ns",
		} {
			if metrics[phase] <= 0 {
				t.Fatalf("observer did not complete phase %s", phase)
			}
		}
		if metrics["startup_initial_proof_ns"] > metrics["startup_snapshot_acquire_ns"] ||
			metrics["startup_parse_cache_hit"] != int64(i) {
			t.Fatalf("invalid acquisition phase boundaries or parse state: %v", metrics)
		}
	}
}
