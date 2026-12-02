# Spec

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md). User-facing description: [execution diagnostics](../../../execution-diagnostics.md#database-and-connection-option).

**Option key:** `adbc.redis.execution_diagnostics_file` (`OptionStringExecutionDiagnosticsFile`).

**Database** (`databaseImpl`):
- `SetOption` accepts `""` (off) or a directory path. `checkDiagnosticsDirectory` refuses a path that exists and is not a directory, with `InvalidArgument`. A missing directory is accepted.
- `GetOption` returns the value.
- A new connection copies it when it opens; a later database change applies to new connections only.

**Connection** (`connectionImpl`): `SetOption` takes the same values, replacing the database's value for that connection. `""` turns it off. `GetOption` returns the connection's value.

**Statement** (`statementImpl`):
- `SetOption` now also records that the value was set explicitly (`diagnosticsSet`). An explicit value, including `""`, replaces the connection's directory.
- A path is an exact file, as before. `GetOption` returns the statement's own value.

**Execution** (`statementDiagnosticsPath`, called where SQL execution starts diagnostics):
- **Which file.** With an explicit statement value, or no connection directory, the statement's value is used (`""` means none). Otherwise the driver runs `MkdirAll(dir, 0700)` and writes to `diagnosticsExecutionFile(dir, now)`.
- **File names.** `<UTC start, YYYYMMDDTHHMMSS.mmmZ>-<process ID>-<process-wide sequence, at least 6 digits>.execution.json`. Names sort by start time and never collide across connections or processes.
- **Failures.** A directory or file failure never changes the query outcome, as before.
- **File contents** and owner-only modes are unchanged. The driver never cleans up the directory.

**Limitation, documented.** `connection_read_bytes`, `connection_written_bytes` and `redis_commands` go to the execution that started most recently on the connection, so overlapping executions undercount them.
