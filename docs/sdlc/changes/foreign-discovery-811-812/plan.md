# Plan

Date: 2026-12-04. Source base: `ad721b72`. Author: Claude. See [intent](intent.md),
[spec](spec.md) and [validation](validation.md).

1. Capture the failures first, using only existing options so the tests also run
   against the base: `go/foreign_discovery_regression_integration_test.go`
   (probe exclusion, vanished index at `FT.INFO`/sample/refresh, concurrent
   probes, other-mode registrations). Commit before the fix.
2. #812: `driverIndexName`, `indexMissing` and `inspectForeign` in
   `go/foreign.go`; `flexProbeName` uses the shared prefix (`go/flex.go`).
3. Per-index registration (`registerForeign`, `ensureForeign`) and the
   discovery option (`go/foreign_discovery.go`); `refreshSnapshotForeign` uses
   them (`go/snapshot_import.go`).
4. #811: option plumbing (`go/database.go`, `go/connection.go`, `go/store.go`);
   reference registration before the pin in `go/statement.go`,
   `go/partition_incremental.go`, `go/ingest.go` and `GetTableSchema`; the
   other-mode check in `executor.loadTable` (`go/exec.go`).
5. Tests for the new option (`go/foreign_discovery_integration_test.go`) and
   unit tests (`go/foreign_discovery_test.go`).
6. Docs: `docs/driver-reference.md` (section and option table),
   `docs/unmanaged-tables.md`, `docs/snapshots.md`.
7. Verify on dedicated EC2 hosts with Redis Software and verified 4x QPF: the
   regressions on the base (must fail) and the fix (must pass), the new tests,
   related suites, a Flex fixture run, the CI shard layout and the unit pass.
   Record results in [validation](validation.md).

The DuckDB extension may add its regression check and choose a discovery mode
once this is released; that work is outside this repository.
