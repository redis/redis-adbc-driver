# Plan

2026-12-04. See [intent](intent.md), [spec](spec.md) and [validation](validation.md).

## Files

| File | Change |
|---|---|
| `go/pgcatalog.go` | `statUserTableRows`: in Flex mode non-snapshot tables use `scanRowCount`; RAM keeps the index count. `scanRowCount` beside it |
| `go/pgcatalog_stat_rows_integration_test.go` | The unmanaged regression asserts 3 / 4 in Flex mode; new Flex temporary-table regression |
| `docs/redis-flex.md`, `docs/driver-reference.md`, `docs/unmanaged-tables.md` | The view's counts in Flex mode |

## Order

1. Regression tests, committed before the fix (`719aaf2b` unmanaged,
   `7768a3e2` temporary table), so they run on the base.
2. The fix (`0516c523`).
3. On dedicated local fixtures, each with its own Compose project and ports:
   a Redis Software RAM database from `software-setup.sh` (three shards) and a
   Flex database from `flex-setup.sh`. Verify 4x QPF, noeviction and the Flex
   settings through the management API, run both regressions before and after,
   and the neighboring catalog, relation-size and statistics tests after.
4. `gofmt -l`, `go vet ./...`, the unit-only pass; record the results in
   [validation](validation.md).

## Follow-ups

- On RAM a temporary table's `n_live_tup` is its index's document count, not its
  visible rows: 1 for 3 rows after two INSERTs and a DELETE. #856 fixed the same
  undercount for managed tables; `snapshotRelation` excludes temporary tables
  (`managedRowIDTable` excludes temporary schemas). Counting them like their
  `count(*)` on RAM too, or with their directories, would let
  `TestSQLStatUserTablesFlexTempTable` run in both modes.
