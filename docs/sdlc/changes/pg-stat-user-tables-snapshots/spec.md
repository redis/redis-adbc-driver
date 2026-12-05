# Spec

2026-12-04. See [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## Managed snapshot tables

`pgCatalogTable` asks `statUserTableRows` for each table's `n_live_tup`. A table
for which `snapshotRelation` holds (`managedRowIDTable`, not live or unmanaged,
with a snapshot row prefix: the predicate relation sizes have used since #850) is
counted by `store.snapshotVisibleRows`:

- **Single published baseline.** With a statement snapshot scope, no overlay,
  no older segments, a non-negative `SnapshotRows` and a segment this statement
  doesn't own, `validateSnapshotTable` checks the segment (per scope, cached):
  the directory's ZCARD and the index's `num_docs` equal `SnapshotRows`, the
  index has finished indexing without failures, and its one prefix is the
  segment's. The statement's pin must then still be valid. The count is
  `SnapshotRows`. Such a segment has one directory member per row ID and no
  tombstones, the same proof `snapshotMetadataCount` (#743) uses for an
  unfiltered `COUNT(*)`. No row is read.
- **Every other layout** (overlays, appended or compacted histories, owned
  segments, no scope): a `snapshotDeltaScan` over the pinned directories with
  fields `[__rowid]`. Its `next` merges the directories so the newest version of
  each row ID wins, reads the winners' `__rowid` and deletion mark with HMGET,
  fails with `StatusIO` on a missing HASH or a row ID that differs from its
  directory, and drops tombstones. The count is the number of rows it returns.
  A published directory whose size differs from its descriptor fails, as in
  every directory scan.

Both paths run in either mode. Neither sends FT.AGGREGATE.

## Other tables

Unmanaged, live and other tables keep the existing
`FT.AGGREGATE <index> * GROUPBY 0 REDUCE COUNT 0 AS n` with the table's row
filter. In Flex mode that aggregate is still refused.

## Effect on RAM databases

An overlay's `n_live_tup` now includes the rows of older segments and excludes
deleted rows and superseded versions. Before, it was the number of documents in
the newest segment's index, tombstones included.

## Acceptance

- `TestSQLStatUserTablesVisibleRows` fails before the fix and passes after it,
  on RAM and on Flex. It compares `n_live_tup` with `count(*)` after each step,
  asserts the fixture is an overlay of three segments before the tombstone
  check, and asserts no FT.AGGREGATE for any step, no HMGET for the baseline,
  and HMGET for the overlay.
- `TestSnapshotStatUserTablesUnmanagedIndexCount`: on RAM an unmanaged
  registration's count is 3 through one FT.AGGREGATE, beside a two-segment
  managed table counted as 4. In Flex mode it asserts the refusal and skips.
- `gofmt -l`, `go vet ./...` and the unit-only pass are clean.
