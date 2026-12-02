// Copyright (c) 2026 ADBC Drivers Contributors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//         http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package redis

import (
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/apache/arrow-adbc/go/adbc"
)

// As a database or connection option, adbc.redis.execution_diagnostics_file
// names a directory, for clients that create their own statements and expose
// no statement options, such as DuckDB's adbc_scanner (#756). Each execution
// that sets no statement path writes its own file there, so statements running
// at the same time never overwrite one another's snapshots.

// diagnosticsSequence numbers those executions across the process.
var diagnosticsSequence atomic.Uint64

// diagnosticsExecutionFile is a new path in dir for one execution: its start
// time (UTC, milliseconds), the process ID and a process-wide sequence. Names
// sort by start time and never collide across connections or processes.
func diagnosticsExecutionFile(dir string, start time.Time) string {
	return filepath.Join(dir, fmt.Sprintf("%s-%d-%06d.execution.json",
		start.UTC().Format("20060102T150405.000Z"), os.Getpid(), diagnosticsSequence.Add(1)))
}

// checkDiagnosticsDirectory accepts "" (off) or a path that is not an existing
// non-directory. A missing directory is created (mode 0700) on first use.
func checkDiagnosticsDirectory(key, value string) error {
	if value == "" {
		return nil
	}
	if info, err := os.Stat(value); err == nil && !info.IsDir() {
		return errorf(adbc.StatusInvalidArgument, "%s: %s is not a directory; as a database or connection option it names a directory for one file per execution", key, value)
	}
	return nil
}

// statementDiagnosticsPath is the file this execution writes: the statement's
// own value when it set one ("" turns diagnostics off), else a new file in the
// connection's directory, which comes from the database unless set on the
// connection. A failure to create the directory, like any file failure, never
// changes the query outcome.
func statementDiagnosticsPath(s *statementImpl, start time.Time) string {
	if s.diagnosticsSet || s.conn.diagnosticsDir == "" {
		return s.diagnosticsFile
	}
	_ = os.MkdirAll(s.conn.diagnosticsDir, 0o700)
	return diagnosticsExecutionFile(s.conn.diagnosticsDir, start)
}
