// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/apache/arrow-adbc/go/adbc"
)

func diagnosticsFiles(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.execution.json"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func checkDiagnosticsSidecar(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("%s has mode %v, want owner-only", path, info.Mode().Perm())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	if err := json.Unmarshal(b, &d); err != nil || d["status"] != "execute_returned" || d["version"] != float64(1) {
		t.Fatalf("%s: %v %v", path, d, err)
	}
}

// adbc.redis.execution_diagnostics_file is also a database and a connection
// option (#756), for clients that create their own statements, such as DuckDB's
// adbc_scanner. There it names a directory with one file per execution; a
// connection value replaces the database's, and a statement's own path, or ""
// to turn it off, replaces both.
func TestExecutionDiagnosticsOptionPrecedence(t *testing.T) {
	root := t.TempDir()
	dbDir, connDir := filepath.Join(root, "db"), filepath.Join(root, "conn")
	h, _, db := newSnapshotHarnessOptions(t, false, false, map[string]string{
		OptionStringFlex:                     strconv.FormatBool(os.Getenv("REDIS_SNAPSHOT_FLEX") == "true"),
		OptionStringExecutionDiagnosticsFile: dbDir,
	})
	if got, err := db.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringExecutionDiagnosticsFile); err != nil || got != dbDir {
		t.Fatal("database option", got, err)
	}
	conn := h.conn.(adbc.GetSetOptionsWithContext)
	if got, err := conn.GetOption(h.ctx, OptionStringExecutionDiagnosticsFile); err != nil || got != dbDir {
		t.Fatal("connection inherits the database option", got, err)
	}

	// Database level: the driver creates the directory, one file per execution.
	base := len(diagnosticsFiles(t, dbDir))
	h.exec("CREATE TABLE t(id BIGINT)")
	h.exec("INSERT INTO t VALUES (1),(2),(3)")
	h.expectRows("SELECT COUNT(*) FROM t", "3")
	files := diagnosticsFiles(t, dbDir)
	if len(files) != base+3 {
		t.Fatalf("want one file per execution in the database directory, got %v", files)
	}
	for _, f := range files {
		checkDiagnosticsSidecar(t, f)
	}
	if info, err := os.Stat(dbDir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatal("database directory", info, err)
	}

	// Connection level replaces the database's directory.
	if err := conn.SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, connDir); err != nil {
		t.Fatal(err)
	}
	if got, _ := conn.GetOption(h.ctx, OptionStringExecutionDiagnosticsFile); got != connDir {
		t.Fatal("connection option", got)
	}
	h.expectRows("SELECT id FROM t WHERE id=2", "2")
	if len(diagnosticsFiles(t, dbDir)) != base+3 || len(diagnosticsFiles(t, connDir)) != 1 {
		t.Fatal("connection directory did not replace the database's", diagnosticsFiles(t, dbDir), diagnosticsFiles(t, connDir))
	}

	statement := func(option *string) {
		t.Helper()
		st, err := h.conn.NewStatement(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close(h.ctx)
		if option != nil {
			if err := st.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, *option); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.SetSqlQuery(h.ctx, "SELECT COUNT(*) FROM t"); err != nil {
			t.Fatal(err)
		}
		r, _, err := st.ExecuteQuery(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		r.Release()
	}
	// A statement's own path replaces the directory, as before.
	exact := filepath.Join(root, "exact.json")
	statement(&exact)
	checkDiagnosticsSidecar(t, exact)
	if len(diagnosticsFiles(t, connDir)) != 1 {
		t.Fatal("a statement path also wrote to the connection directory")
	}
	// A statement value of "" turns diagnostics off for that statement only.
	off := ""
	statement(&off)
	statement(nil)
	if len(diagnosticsFiles(t, connDir)) != 2 {
		t.Fatal("an empty statement value must disable only that statement", diagnosticsFiles(t, connDir))
	}
	// A connection value of "" turns the database's directory off for it.
	if err := conn.SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, ""); err != nil {
		t.Fatal(err)
	}
	statement(nil)
	if len(diagnosticsFiles(t, dbDir)) != base+3 || len(diagnosticsFiles(t, connDir)) != 2 {
		t.Fatal("a cleared connection value still wrote diagnostics")
	}
	// A new connection starts from the database's value again.
	other, err := db.Open(h.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close(h.ctx)
	if got, _ := other.(adbc.GetSetOptionsWithContext).GetOption(h.ctx, OptionStringExecutionDiagnosticsFile); got != dbDir {
		t.Fatal("new connection", got)
	}
	// An existing file is not a directory.
	if err := conn.SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, exact); !isStatus(err, adbc.StatusInvalidArgument) {
		t.Fatal("connection accepted a file as its diagnostics directory", err)
	}
	if err := db.(adbc.GetSetOptionsWithContext).SetOption(h.ctx, OptionStringExecutionDiagnosticsFile, exact); !isStatus(err, adbc.StatusInvalidArgument) {
		t.Fatal("database accepted a file as its diagnostics directory", err)
	}
}
