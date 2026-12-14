# Plan

2026-12-04. See [intent](intent.md), [spec](spec.md) and [validation](validation.md).

## Files

| File | Change |
|---|---|
| `go/pgcatalog.go` | `statUserTableRows`: managed snapshot tables use `snapshotVisibleRows`; others keep the index count |
| `go/catalog_functions.go` | `snapshotVisibleRows`, beside `snapshotRelation` and `snapshotRelationBytes` |
| `go/pgcatalog_stat_rows_integration_test.go` | Both regressions |
| `docs/driver-reference.md`, `docs/redis-flex.md` | The view's counts, in both modes |

## Order

1. Regression tests, committed alone, so they run on the base.
2. The fix.
3. On dedicated local fixtures, each with its own Compose project and ports:
   a Redis Software RAM database from `software-setup.sh` (three shards) and a
   Flex database from `flex-setup.sh`. Verify 4x QPF, noeviction and the Flex
   settings through the management API, then run both regressions before and
   after, and the neighboring catalog, relation-size and statistics tests after.
4. `gofmt -l`, `go vet ./...`, the unit-only pass; record the results in
   [validation](validation.md).

## Follow-ups

- In Flex mode `pg_stat_user_tables` fails while the catalog lists an unmanaged
  table, because that table's count is a grouped FT.AGGREGATE. Flex mode's
  unmanaged reader (SCAN with FT.SEARCH INKEYS membership) could count those
  rows instead.
