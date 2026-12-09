# driverbase-go refresh, December 2026

Date: 2026-12-09. Base: `c11c57aa` (main after #917; developed on `67ed66cf`). Requestor: repository user, through
the [dependency refresh](../dependency-refresh-2026-12/intent.md) session. Author: Claude.
Status: implemented and verified locally; hosted CI and maintainer review pending.
See [specification](spec.md) and [plan and evidence](plan.md).

## Problem and outcome

The December dependency refresh (PR #917) kept
`github.com/adbc-drivers/driverbase-go/driverbase` and `.../testutil` at
`809dff5b62b1` (2026-11-15). Upstream's 11 newer commits include two breaking
API changes and an FFI template change that touches the C boundary's
ownership rules, so the update needed its own review.

Move both modules to `7b9c174d19f1` (2026-12-08, upstream `main` on
2026-12-09) and adapt the driver:

- [driverbase-go#257](https://github.com/adbc-drivers/driverbase-go/pull/257)
  adds a `tableTypes []string` parameter to
  `DbObjectsEnumerator.GetTablesForDBSchema`. Accept it and push the filter
  down, so GetObjects stops listing and describing relation kinds that the
  caller did not ask for. Results must not change.
- [driverbase-go#258](https://github.com/adbc-drivers/driverbase-go/pull/258)
  moves the imported-reader release in `StatementBindStream` into the FFI
  template, in the exact form `go/pkg/driver.go` already carried locally. It
  also removes the placeholder releases from `StatementImplBase.Bind` and
  `BindStream`. Those are steps (a) and (b) of
  [driverbase-go#243](https://github.com/adbc-drivers/driverbase-go/issues/243);
  the ASAN/UBSAN C validation step is still open, so the `runtime.GC()` calls
  stay. Drop the now-upstream hunk from `go/pkg/driver_local.patch`
  without changing `driver.go` or the ownership rules (CLAUDE.md;
  `go/bind_stream_ownership_test.go`).
- [driverbase-go#253](https://github.com/adbc-drivers/driverbase-go/pull/253)
  adds `StatementCanceler` to `StatementImpl` and a default
  `StatementImplBase.Cancel`. Keep the driver's own `statementImpl.Cancel` as
  the method AdbcStatementCancel reaches.
- [#256](https://github.com/adbc-drivers/driverbase-go/pull/256) exports the
  GetObjects enumeration as `driverbase.EnumerateObjects`. Use it in place of a
  throwaway wrapper connection.

## Exclusions

- sqlwrapper changes (#253's query cancellation, #255, #262): the driver
  does not import `driverbase-go/sqlwrapper`.
- `DriverInfo.Clone` (#260): additive and unused.
- Removing the four `runtime.GC()` release calls or the C handle holders:
  #655 and driverbase-go#243/#247 track those, and upstream has not changed
  them at this pin.
- Other dependency moves, including Go 1.27.5: PR #917 owns them. This
  change was developed on `67ed66cf` while #917 was open and rebased onto
  `main` after #917 merged.
