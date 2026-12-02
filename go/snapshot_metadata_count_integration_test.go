// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
	"github.com/apache/arrow-go/v18/arrow"
	"github.com/apache/arrow-go/v18/arrow/array"
	"github.com/apache/arrow-go/v18/arrow/memory"
)

// snapshotIngestCreate loads rows 1..n into a new table with one Arrow ingest
// in mode create, in several batches, as the OLAP harness loads each table.
func snapshotIngestCreate(t *testing.T, h *sqlHarness, table string, n, batch int) {
	t.Helper()
	schema := arrow.NewSchema([]arrow.Field{{Name: "id", Type: arrow.PrimitiveTypes.Int64}, {Name: "v", Type: arrow.PrimitiveTypes.Int64}}, nil)
	var recs []arrow.RecordBatch
	for lo := 1; lo <= n; lo += batch {
		b := array.NewRecordBuilder(memory.DefaultAllocator, schema)
		for i := lo; i < lo+batch && i <= n; i++ {
			b.Field(0).(*array.Int64Builder).Append(int64(i))
			b.Field(1).(*array.Int64Builder).Append(int64(i % 7))
		}
		recs = append(recs, b.NewRecordBatch())
		b.Release()
	}
	reader, err := array.NewRecordReader(schema, recs)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		r.Release()
	}
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	for k, v := range map[string]string{adbc.OptionKeyIngestTargetTable: table, adbc.OptionKeyIngestMode: adbc.OptionValueIngestModeCreate} {
		if err := st.SetOption(h.ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	err = st.BindStream(h.ctx, reader)
	reader.Release()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := st.ExecuteUpdate(h.ctx); err != nil || got != int64(n) {
		t.Fatal(got, err)
	}
}

// An unfiltered COUNT(*) on a Flex managed table whose pinned descriptor proves
// the count, a single published segment without an overlay, is answered from
// that descriptor without reading rows (#743). Before, it fetched every row's
// HASH. Every other shape keeps the exact scan and its newest-version resolution.
func TestSnapshotFlexMetadataCount(t *testing.T) {
	if os.Getenv("REDIS_SNAPSHOT_FLEX") != "true" {
		t.Skip("set REDIS_SNAPSHOT_FLEX=true with REDIS_SNAPSHOT_URI on a disposable Software Flex database")
	}
	h, raw, _ := newSnapshotHarnessOptions(t, false, false, map[string]string{OptionStringFlex: "true", OptionStringQueryWorkers: "4", OptionStringQueryWorkerBudget: "4"})
	// The harness's load: one Arrow ingest in mode create, streamed in batches.
	snapshotIngestCreate(t, h, "loaded", 5000, 1024)
	// One SQL INSERT into an empty table publishes the same single segment.
	h.exec("CREATE TABLE small(id BIGINT)")
	h.exec("INSERT INTO small SELECT i FROM generate_series(1,37) AS g(i)")
	h.exec("CREATE TABLE empty_t(id BIGINT)")

	run := func(sql, want string, metadata bool) {
		t.Helper()
		rows, diag := flexPlan(t, h, sql)
		if len(rows) != 1 || rows[0] != want {
			t.Fatalf("%s: got %v, want %s", sql, rows, want)
		}
		if got := diag["phase"] == "snapshot_metadata_count"; got != metadata {
			t.Fatalf("%s: phase %v plan %s, metadata count expected %v", sql, diag["phase"], diag["plan"], metadata)
		}
		if processed := diag["processed_rows"].(float64); metadata && processed != 0 {
			t.Fatalf("%s: metadata count read %v rows", sql, processed)
		}
	}
	run("SELECT COUNT(*) FROM loaded", "5000", true)
	run("SELECT COUNT(*) FROM small", "37", true)
	run("SELECT COUNT(*) FROM empty_t", "0", true)
	run("SELECT COUNT(*),COUNT(*)+1 FROM loaded", "5000|5001", true)
	run("SELECT COUNT(*) FROM loaded HAVING COUNT(*)>1", "5000", true)

	// Shapes the descriptor does not answer keep the exact scan.
	run("SELECT COUNT(*) FROM loaded WHERE v=3", "714", false)
	run("SELECT COUNT(*),MAX(id) FROM loaded", "5000|5000", false)
	run("SELECT COUNT(id) FROM loaded", "5000", false)
	run("SELECT COUNT(*) FILTER (WHERE v=0) FROM loaded", "714", false)

	// A statement pinned before a DELETE keeps its generation's count.
	s := snapshotTestStore(t, raw)
	ctx, pin, err := s.acquireSnapshot(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer pin.release()
	h.exec("DELETE FROM loaded WHERE id<=10")
	e, plan, wp := directoryAggregatePlan(t, h, s, ctx, "SELECT COUNT(*) FROM loaded", 4, &workerBudget{configured: 4})
	groups, err := e.driverAggregate(ctx, plan, wp, plan.aggregateCalls(), nil)
	if err != nil || len(groups) != 1 || groups[0].results[plan.aggregateCalls()[0]].I != 5000 {
		t.Fatal("pinned count", groups, err)
	}

	// A tombstone, a superseded version or a second segment needs newest-version
	// resolution, so later generations scan rows exactly.
	run("SELECT COUNT(*) FROM loaded", "4990", false)
	h.exec("UPDATE small SET id=id+100 WHERE id<=5")
	run("SELECT COUNT(*) FROM small", "37", false)
	h.exec("INSERT INTO empty_t VALUES (1)")
	run("SELECT COUNT(*) FROM empty_t", "1", true) // the first rows over an empty table
	h.exec("INSERT INTO empty_t VALUES (2)")
	run("SELECT COUNT(*) FROM empty_t", "2", false)
	snapshotDrainCompactionTest(t, s)
	run("SELECT COUNT(*) FROM loaded", "4990", false)
}
