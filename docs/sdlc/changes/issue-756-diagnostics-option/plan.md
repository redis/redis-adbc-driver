# Plan

2026-12-02 (base main `c0cddbae`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. **Tests first.** Confirm the integration test fails on main.
   - `TestExecutionDiagnosticsOptionPrecedence` (`go/execution_diagnostics_options_integration_test.go`) covers database, connection and statement precedence, `""` at each level, directory creation and modes, inheritance by a new connection, and refusal of a file as a directory.
   - Unit tests in `go/execution_diagnostics_dir_test.go` cover file names, uniqueness under concurrency, and the directory check.
2. **Fix.**
   - Add `go/execution_diagnostics_dir.go`.
   - Accept the option in `database.go` and `connection.go` and copy it into new connections.
   - Track explicit statement values in `statement.go` and choose each execution's path there.
3. **Docs.** Update `docs/execution-diagnostics.md`.
4. **Verify.**
   - Run on the dedicated Flex test database: the new tests and the Flex suites that use statement diagnostics.
   - Run the unit-only pass.
   - Run a DuckDB `ATTACH … (TYPE adbc …)` with the option, using a library built from this change.
