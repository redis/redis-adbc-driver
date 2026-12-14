// Copyright (c) 2026 ADBC Drivers Contributors
// Licensed under the Apache License, Version 2.0.

package redis

import (
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
)

// A database- or connection-level diagnostics value names a directory; every
// execution gets its own file there, so concurrent statements (as DuckDB's
// adbc_scanner runs them) never overwrite each other (#756).
func TestDiagnosticsExecutionFileNames(t *testing.T) {
	dir := t.TempDir()
	at := time.Date(2026, 12, 2, 1, 2, 3, 456_000_000, time.FixedZone("x", 3600))
	name := filepath.Base(diagnosticsExecutionFile(dir, at))
	if !regexp.MustCompile(`^20261202T000203\.456Z-[0-9]+-[0-9]{6,}\.execution\.json$`).MatchString(name) {
		t.Fatalf("unexpected file name %q", name)
	}
	var mu sync.Mutex
	seen := map[string]bool{}
	var wg sync.WaitGroup
	for range 64 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			path := diagnosticsExecutionFile(dir, at)
			mu.Lock()
			defer mu.Unlock()
			if seen[path] || filepath.Dir(path) != dir {
				t.Errorf("duplicate or misplaced path %q", path)
			}
			seen[path] = true
		}()
	}
	wg.Wait()
}

func TestDiagnosticsDirectoryOptionValues(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "plain.json")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, ok := range []string{"", dir, filepath.Join(dir, "not-yet-created")} {
		if err := checkDiagnosticsDirectory(OptionStringExecutionDiagnosticsFile, ok); err != nil {
			t.Fatalf("%q: %v", ok, err)
		}
	}
	if err := checkDiagnosticsDirectory(OptionStringExecutionDiagnosticsFile, file); !isStatus(err, adbc.StatusInvalidArgument) {
		t.Fatalf("an existing file must be refused as a directory, got %v", err)
	}
}
