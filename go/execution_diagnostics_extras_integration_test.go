// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

// The #760 aids are database, connection and statement options: each level
// starts from the one above it, and a statement turns them on for one query,
// as the OLAP harness does for a warm-up.
func TestExecutionDiagnosticsAidsOptions(t *testing.T) {
	root := t.TempDir()
	heapDB, heapStmt := filepath.Join(root, "heap-db"), filepath.Join(root, "heap-stmt")
	h, _, db := newSnapshotHarnessOptions(t, false, false, map[string]string{
		OptionStringFlex:                    strconv.FormatBool(os.Getenv("REDIS_SNAPSHOT_FLEX") == "true"),
		OptionIntExecutionDiagnosticsStages: "3",
		OptionStringExecutionHeapProfileDir: heapDB,
	})
	conn := h.conn.(adbc.GetSetOptionsWithContext)
	for key, want := range map[string]string{OptionIntExecutionDiagnosticsStages: "3", OptionStringExecutionHeapProfileDir: heapDB} {
		if got, err := conn.GetOption(h.ctx, key); err != nil || got != want {
			t.Fatal("connection inherits the database option", key, got, err)
		}
	}
	h.exec("CREATE TABLE a(id BIGINT, v VARCHAR)")
	h.exec("CREATE TABLE b(id BIGINT, v VARCHAR)")
	h.exec("INSERT INTO a VALUES (1,'x'),(2,'y')")
	h.exec("INSERT INTO b VALUES (3,'z')")
	// Heap profiles need no diagnostics file: each execution leaves its final one.
	finals, _ := filepath.Glob(filepath.Join(heapDB, "*.heap-final.pb.gz"))
	if len(finals) < 4 {
		t.Fatalf("want a final heap profile per execution, got %v", finals)
	}
	for _, f := range finals {
		isHeapProfile(t, f)
	}

	// The connection turns them off; a statement turns them on for one query.
	if err := conn.SetOption(h.ctx, OptionIntExecutionDiagnosticsStages, "0"); err != nil {
		t.Fatal(err)
	}
	if err := conn.SetOption(h.ctx, OptionStringExecutionHeapProfileDir, ""); err != nil {
		t.Fatal(err)
	}
	run := func(file string, set func(adbc.GetSetOptionsWithContext)) {
		t.Helper()
		st, err := h.conn.NewStatement(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close(h.ctx)
		o := st.(adbc.GetSetOptionsWithContext)
		if err := o.SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, file); err != nil {
			t.Fatal(err)
		}
		set(o)
		if err := st.SetSqlQuery(h.ctx, "SELECT id FROM a WHERE id=1 UNION ALL SELECT id FROM b WHERE id=3"); err != nil {
			t.Fatal(err)
		}
		r, _, err := st.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		rows := 0
		for r.Next() {
			rows += int(r.RecordBatch().NumRows())
		}
		err = r.Err()
		r.Release()
		if err != nil || rows != 2 {
			t.Fatal("query", rows, err)
		}
	}
	plain := filepath.Join(root, "plain.json")
	run(plain, func(o adbc.GetSetOptionsWithContext) {
		if got, _ := o.GetOption(h.ctx, OptionIntExecutionDiagnosticsStages); got != "0" {
			t.Fatal("statement inherits the connection", got)
		}
	})
	if d := readDiagnostics(t, plain); d["stages"] != nil || d["heap_profiles"] != nil {
		t.Fatalf("aids written while off: %v", d)
	}
	staged := filepath.Join(root, "staged.json")
	run(staged, func(o adbc.GetSetOptionsWithContext) {
		ints := o
		if err := ints.SetOptionInt(h.ctx, OptionIntExecutionDiagnosticsStages, 10); err != nil {
			t.Fatal(err)
		}
		if err := o.SetOption(h.ctx, OptionStringExecutionHeapProfileDir, heapStmt); err != nil {
			t.Fatal(err)
		}
		if err := ints.SetOptionInt(h.ctx, OptionIntExecutionDiagnosticsStages, 1001); !isStatus(err, adbc.StatusInvalidArgument) {
			t.Fatal("statement accepted 1001 stages", err)
		}
	})
	d := readDiagnostics(t, staged)
	stages, _ := d["stages"].([]any)
	if len(stages) < 2 || d["stages_dropped"] != float64(0) {
		t.Fatalf("want each branch's scan as a stage: %v", d)
	}
	for i, s := range stages {
		stage := s.(map[string]any)
		plan, _ := stage["plan"].(map[string]any)
		if stage["stage"] != float64(i+1) || plan["kind"] == nil || stage["current"] != (i == len(stages)-1) {
			t.Fatalf("stage %d: %v", i, stage)
		}
	}
	prefix, _ := d["heap_profiles"].(string)
	if filepath.Dir(prefix) != heapStmt {
		t.Fatalf("heap_profiles: %v", d["heap_profiles"])
	}
	finals, _ = filepath.Glob(filepath.Join(heapStmt, "*.heap-final.pb.gz"))
	if len(finals) != 1 {
		t.Fatalf("the statement's heap profile: %v", finals)
	}
	if after, _ := filepath.Glob(filepath.Join(heapDB, "*.heap-final.pb.gz")); len(after) != 4 {
		t.Fatal("the database directory got profiles after the connection turned it off", after)
	}

	// A new connection starts from the database's values again.
	other, err := db.Open(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close(h.ctx)
	if got, _ := other.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringExecutionHeapProfileDir); got != heapDB {
		t.Fatal("new connection", got)
	}
	if err := conn.SetOption(h.ctx, OptionStringExecutionHeapProfileDir, staged); !isStatus(err, adbc.StatusInvalidArgument) {
		t.Fatal("connection accepted a file as its heap directory", err)
	}
}
