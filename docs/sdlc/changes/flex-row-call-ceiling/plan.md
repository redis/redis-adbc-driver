# Plan

2026-12-03; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Files

- `go/flex.go`: `flexRowCallBytes`, `rowCallBytes` and `functionArgBytes`.
- `go/snapshot_write_batch.go`: the Flex check before sending a row batch.
- `go/unmanaged_insert.go`, `go/snapshot_import_spool.go`: per-mode limits.
- `go/flex_row_call_test.go`: unit tests with a fake client; the oversized
  call sends no command.
- `go/snapshot_utility_bounds_integration_test.go`: the boundary test uses the
  mode's ceiling, and on Flex requires the driver's refusal.
- `docs/redis-flex.md`, `docs/snapshots.md`, `docs/unmanaged-tables.md`.

## Order

1. Measure the largest call the Flex test database accepts, with a throwaway
   no-writes function, and compare with the RAM database.
2. Add the ceiling and the three checks; show the unit tests fail without the
   call-site checks.
3. Unit-only pass, static checks, focused row-size and import tests on Flex
   and RAM, and the Flex full suite.
