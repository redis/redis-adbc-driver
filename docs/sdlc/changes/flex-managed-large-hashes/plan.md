# Plan

2026-12-03; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

## Files

- `go/snapshot_compaction.go`: retire a Flex job with an incomplete copy
  batch instead of resuming it (`snapshotCompactionRetiresIncomplete`).
- `go/flex_managed_large_hash_integration_test.go`:
  `TestFlexManagedLargeHashes` (every managed write path that indexes a 9 MiB
  row, the reads, and raw controls), `TestFlexCompactionIncompleteCopyLargeRow`
  (the defect) and `TestSnapshotCompactionRetiresIncomplete` (unit).
- `go/snapshot_selective_compaction_integration_test.go`:
  `TestSnapshotSelectiveCompactionRepairsIncompleteTombstoneBatch` expected the
  same output after takeover; on Flex it now expects a fresh one, and checks
  the tombstone in whichever output was installed.
- `docs/redis-flex.md`, `docs/snapshots.md`.

## Order

1. Read the proofs and read paths: which count documents, which use INKEYS.
2. Probe each managed write path with 9 MiB rows on Flex and RAM, auditing
   every row index (directory count, `num_docs`, row-ID count, `FT.SEARCH *`
   keys, singleton INKEYS per row), plus raw rewrite, DEL and notification
   controls.
3. Capture the failing case: an incomplete compaction copy of a 9 MiB row on
   Flex never finishes.
4. Retire instead of resuming; rerun both tests on Flex and RAM, the existing
   compaction tests on both, the unit-only pass and static checks.
