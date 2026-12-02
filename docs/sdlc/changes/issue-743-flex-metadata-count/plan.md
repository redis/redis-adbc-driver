# Plan

2026-12-02 (base main `7d6a4631`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. **Map the path.** Trace the unfiltered `COUNT(*)` path on Flex (`selectAggregate` → `driverAggregate` → `parallelAggregate` or the serial aggregate) and find which descriptor facts acquisition validates.
2. **Test first.** Write `TestSnapshotFlexMetadataCount` (`go/snapshot_metadata_count_integration_test.go`) and confirm it fails on main. It covers:
   - an Arrow `create` ingest in batches, a single SQL `INSERT` into an empty table, and an empty table, all counted without row reads;
   - shapes that must keep the scan;
   - a statement pinned before a `DELETE`;
   - `DELETE`, `UPDATE`, a second `INSERT` and compaction, which all fall back to the exact scan.
3. **Fix.** Add `snapshotMetadataCount` and call it from `driverAggregate`.
4. **Docs.** Update `docs/redis-flex-stopgap.md`.
5. **Verify.**
   - Run on a dedicated, disposable Software Flex database with verified 4x QPF: the new test and the Flex snapshot suites on the changed paths (directory aggregates, Flex lifecycle and statistics, candidates, Arrow ingest, appends, deltas and compaction).
   - Run the unit-only pass, `env -u REDIS_URI go test -count=1 -p 1 ./...`.
   - Measure `COUNT(*)` on the TPC-DS SF1 Flex fixture before and after.
