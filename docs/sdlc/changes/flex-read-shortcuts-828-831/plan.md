# Plan

2026-12-04. See [intent](intent.md), [spec](spec.md) and [validation](validation.md).

## Files

| File | Change |
|---|---|
| `go/catalog_functions.go` | #828: `snapshotRelation`, `snapshotRelationBytes`; per-segment index sizes |
| `go/empty.go` | #829: `inSetNeverMatches` and its package note |
| `go/query.go` | #829: the check in `planWhere`; #831: no baseline promotion in Flex mode |
| `go/grouping.go` | #830: `indexable` mirrors `indexAggregate` |
| `go/grouping_indexable_test.go` | #830 unit regression |
| `go/flex_read_shortcuts_integration_test.go` | #828–#831 integration regressions, both modes |
| `go/pgcatalog_integration_test.go` | `TestSQLCatalogOIDLifecycle` asserts Flex mode's ALTER TABLE refusal before its rename step, now that its relation sizes pass |
| `docs/driver-reference.md`, `docs/redis-flex.md` | Relation sizes, grouping sets, candidate and empty-set reads |

## Order

1. Regression tests, committed alone, so they can run on the base.
2. Fixes.
3. On three dedicated EC2 hosts:
   - Flex fixture, base + tests: focused tests, then the full root package;
   - Flex fixture, fixes: the same;
   - RAM Software: focused tests before and after on one fixture, then the CI
     layout (four snapshot shards, then three ordinary shards).
4. Rebase onto `main` with #843, rerun the focused tests on RAM, record results in
   [validation](validation.md), and terminate the hosts.

## Follow-ups

- `pg_stat_user_tables` (`go/pgcatalog.go`) counts each table's rows with an
  FT.AGGREGATE GROUPBY on the table's index, which Flex mode refuses too, and
  which counts only the newest segment of an overlay on RAM.
- `TestSQLAlterType` expects index attributes without the Flex TAG key
  mirrors (`id TAG`, `n TAG`), so it fails in Flex mode on `main`.
- `flex-setup.sh` doesn't install the fixture's certificate for the management
  API, as `software-setup.sh` does. When `REDIS_SOFTWARE_API` points at such a
  fixture, the ACL tests fail TLS verification.
- `TestSQLRekeyKilled/committed` gives its child 45 s. On the Flex fixture the
  child needs 35–45 s with or without this change.
- Two Flex server behaviors, for the internal tracker. Search disk refuses new
  indexes for about 70 s after a large index is dropped
  (`write-buffer budget exceeds Search disk maximum memory`). The shard stops
  answering during `TestSQLWideHashFetchBothAPIs`, and the node watchdog kills
  it.
