// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

// newDiagnostics returns the sidecars in dir that are not in before, decoded.
func newDiagnostics(t *testing.T, dir string, before []string) map[string]map[string]any {
	t.Helper()
	out := map[string]map[string]any{}
	for _, path := range diagnosticsFiles(t, dir) {
		if slices.Contains(before, path) {
			continue
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var d map[string]any
		if err := json.Unmarshal(b, &d); err != nil {
			t.Fatal(path, err)
		}
		out[path] = d
	}
	return out
}

// planDiagnosticPartitions plans q's partitions on h's connection. The snapshot
// harness flushes its disposable database, so no cleanup is registered.
func planDiagnosticPartitions(t *testing.T, h *sqlHarness, q string, count int, options map[string]string) adbc.Partitions {
	t.Helper()
	st, err := h.conn.NewStatement(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close(h.ctx)
	options = maps.Clone(options)
	if options == nil {
		options = map[string]string{}
	}
	options[OptionIntPartitionCount] = strconv.Itoa(count)
	for k, v := range options {
		if err := st.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, k, v); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.SetSqlQuery(h.ctx, q); err != nil {
		t.Fatal(err)
	}
	_, parts, _, err := st.ExecutePartitions(h.ctx)
	if err != nil || len(parts.PartitionIDs) == 0 {
		t.Fatal(parts, err)
	}
	return parts
}

// Partitioned reads record execution diagnostics too (#767): DuckDB reads
// READ_ONLY attachments through ExecutePartitions and ReadPartition. Planning
// writes one file; each partition read writes its own, sampled until its
// stream closes, in the reading connection's directory.
func TestPartitionExecutionDiagnostics(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "diag")
	h, _, db := newSnapshotHarnessOptions(t, false, false, map[string]string{
		OptionStringFlex:                     strconv.FormatBool(os.Getenv("REDIS_SNAPSHOT_FLEX") == "true"),
		OptionStringExecutionDiagnosticsFile: dir,
	})
	h.exec("CREATE TABLE t(id BIGINT, v BIGINT)")
	h.exec("INSERT INTO t SELECT i, i % 7 FROM generate_series(1,5000) AS g(i)")
	before := diagnosticsFiles(t, dir)

	// Planning: one file, in the planning connection's directory.
	parts := planDiagnosticPartitions(t, h, "SELECT id FROM t", 4, nil)
	planning := newDiagnostics(t, dir, before)
	if len(planning) != 1 || len(parts.PartitionIDs) < 2 {
		t.Fatalf("planning wrote %d files for %d partitions", len(planning), len(parts.PartitionIDs))
	}
	for path, d := range planning {
		if d["status"] != "execute_returned" {
			t.Fatalf("%s: planning status %v", path, d["status"])
		}
	}
	before = diagnosticsFiles(t, dir)

	// Each partition read: its own file, sampled until the stream closes.
	worker, err := db.Open(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer worker.Close(h.ctx)
	var ids []int64
	for _, id := range parts.PartitionIDs {
		r, err := worker.ReadPartition(h.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		vals, _, err := readInts(r)
		r.Release()
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, vals...)
	}
	if len(ids) != 5000 {
		t.Fatalf("partitions returned %d rows", len(ids))
	}
	reads := newDiagnostics(t, dir, before)
	if len(reads) != len(parts.PartitionIDs) {
		t.Fatalf("%d partition reads wrote %d files", len(parts.PartitionIDs), len(reads))
	}
	processed := 0.0
	for path, d := range reads {
		if d["status"] != "stream_closed" || d["version"] != float64(1) {
			t.Fatalf("%s: %v", path, d)
		}
		processed += d["processed_rows"].(float64)
	}
	// The counters cover each whole stream, not only ReadPartition's return.
	if processed != 5000 {
		t.Fatalf("partition reads processed %v rows in all, want 5000", processed)
	}
	before = diagnosticsFiles(t, dir)

	// A reader closed before its end still finishes its file. Small batches
	// (a database setting new connections copy) leave rows unread.
	if err := db.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionIntStreamBatchRows, "16"); err != nil {
		t.Fatal(err)
	}
	small, err := db.Open(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer small.Close(h.ctx)
	r, err := small.ReadPartition(h.ctx, parts.PartitionIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !r.Next() {
		t.Fatal("no first batch", r.Err())
	}
	r.Release()
	early := newDiagnostics(t, dir, before)
	if len(early) != 1 {
		t.Fatal("early close wrote", early)
	}
	for _, d := range early {
		if d["status"] != "stream_closed" || d["processed_rows"].(float64) >= 5000 {
			t.Fatal("early close", d)
		}
	}
	before = diagnosticsFiles(t, dir)

	// A stream that ends with an error (here, its context is cancelled after the
	// first batch) records stream_failed.
	cancelCtx, cancel := context.WithCancel(h.ctx)
	r, err = small.ReadPartition(cancelCtx, parts.PartitionIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if !r.Next() {
		t.Fatal("no first batch", r.Err())
	}
	cancel()
	for r.Next() {
	}
	streamErr := r.Err()
	r.Release()
	if streamErr == nil {
		t.Fatal("a cancelled stream ended without an error")
	}
	cancelled := newDiagnostics(t, dir, before)
	if len(cancelled) != 1 {
		t.Fatal("cancelled read wrote", cancelled)
	}
	for _, d := range cancelled {
		if d["status"] != "stream_failed" {
			t.Fatal("cancelled read status", d)
		}
	}
	before = diagnosticsFiles(t, dir)

	// A read that fails before it streams records execute_failed.
	if _, err := worker.ReadPartition(h.ctx, []byte(`{"version":1}`)); err == nil {
		t.Fatal("an invalid descriptor was accepted")
	}
	failed := newDiagnostics(t, dir, before)
	if len(failed) != 1 {
		t.Fatal("failed read wrote", failed)
	}
	for _, d := range failed {
		if d["status"] != "execute_failed" {
			t.Fatal("failed read status", d)
		}
	}
	before = diagnosticsFiles(t, dir)

	// A statement path names planning's file exactly; reads keep the directory.
	exact := filepath.Join(root, "plan.json")
	planDiagnosticPartitions(t, h, "SELECT id FROM t", 2, map[string]string{OptionStringExecutionDiagnosticsFile: exact})
	checkDiagnosticsSidecar(t, exact)
	if extra := newDiagnostics(t, dir, before); len(extra) != 0 {
		t.Fatal("a statement path also wrote to the directory", extra)
	}

	// Without a directory, partition reads write nothing.
	if err := worker.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, ""); err != nil {
		t.Fatal(err)
	}
	r, err = worker.ReadPartition(h.ctx, parts.PartitionIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := readInts(r); err != nil {
		t.Fatal(err)
	}
	r.Release()
	if extra := newDiagnostics(t, dir, before); len(extra) != 0 {
		t.Fatal("a connection without a directory wrote", extra)
	}
}
