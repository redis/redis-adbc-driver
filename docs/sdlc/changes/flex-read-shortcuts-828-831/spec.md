# Spec

2026-12-04. See [intent](intent.md), [plan](plan.md) and [validation](validation.md).

## #828: relation sizes from snapshot directories

- `pg_relation_size(t)` for a managed snapshot table (`managedRowIDTable`, not
  live or unmanaged, with a snapshot row prefix) walks the table's pinned exact
  directories (`snapshotDeltaScan.nextKeys`). For each winning row ID it
  pipelines `HMGET <physical key> __rowid __adbc_snapshot_deleted` and
  `MEMORY USAGE <physical key>`, and sums the sizes of rows that are not
  tombstones. This applies in both modes; it replaces the FT.AGGREGATE over the
  newest segment's index for these tables.
- A directory entry whose HASH is missing, or whose row ID differs, fails with
  `StatusIO` rather than being skipped. A missing reply is accepted as missing
  only as a direct `goredis.Nil` on its own command; a pipeline error other than
  `goredis.Nil` fails the call.
- `pg_total_relation_size(t)` adds FT.INFO memory once per distinct index of the
  pinned segments (the newest segment's index is the table's own).
- Other tables keep the existing FT.AGGREGATE path. Its request now carries the
  table's metadata, which Flex mode's bounded range reader requires; tables that
  reader refuses (adopted, key-row, application-index) still get its refusal.
- Index relations (`pg_relation_size(<index oid>)`) are unchanged.

Effect on RAM databases: an overlay's size now includes the rows of older
segments, and excludes deleted rows and superseded versions. Before, it counted
only the HASHes indexed by the newest segment, tombstones included.

## #829: an IN set that can't match

- `planWhere` checks every top-level conjunct right after `neverTrue` and the
  in-memory return, before the row-ID lookup and before the overlay return. A
  conjunct `x IN (SELECT …)` or `(x, …) IN (SELECT …)` that is not NOT IN, not
  correlated and not a semi-join runs its subquery (`subqueryRows`, cached for
  the per-row check). If no row of the result is free of NULLs in the compared
  items, the plan is `none` with the full WHERE as residual.
- `x` is not evaluated: `x IN (S)` is never true when every row of `S` has a NULL
  in a compared item, whatever `x` is (empty `S` is false; otherwise FALSE or
  NULL).
- This covers snapshot overlays in Flex mode, overlays that fail
  `snapshotSearchable` on RAM, tables with pending cleanup, NOINDEX columns,
  non-column operands and row-ID lookups. Indexed columns behaved this way
  before, through `unionTerm`'s `noMatchQuery`.
- A subquery that fails now fails when the WHERE is planned, as it already did
  for an indexed column's union term.

## #830: grouping-set prediction

`groupingPlan.indexable` returns false whenever `indexAggregate` does before its
column checks: Flex mode, live tables, pending cleanup and a WHERE that matches
nothing, in addition to the existing conditions. With two or more driver sets,
`runGroupingSets` reads the rows once (`groupingInput`).

## #831: single published baselines in Flex mode

`prepareScan` no longer copies a committed single generation as an overlay in
Flex mode. That baseline already reads through the exact-directory branch of
`openScan` (`flexSnapshotTable`), which passes the planned Search query to
`openFlexSnapshotCandidates`; the full WHERE is restored as the residual there,
since `snapshotIndexable` is false in Flex mode. Candidate reads keep their
budget, readiness and directory-membership proofs, and fall back to the
directories when they refuse. RAM databases keep the promotion.

Callers that need `query == "*"` (shared and keyed semi-join builds,
`plainSemiScan`) still get it for bodies without pushable predicates. Partition
readers force their own overlay copy after `prepareScan` and are unchanged.

## Acceptance

- `TestGroupingIndexableFollowsIndexAggregate` (unit) fails before the fix.
- On a Flex fixture before the fix: `TestSQLCatalogOIDLifecycle`,
  `TestSQLEmptyReadsNothing`, `TestSQLRowValuePushdown`,
  `TestSQLGroupingSetsPushdown` and the new `TestSQLRelationSizeVisibleRows`,
  `TestSQLEmptyInSetOverlayReadsNothing`, `TestSQLGroupingSetsReadOnce` and
  `TestSQLBaselineFilteredScanReadsCandidates` fail; after it they pass.
- On RAM before the fix, `TestSQLRelationSizeVisibleRows` and the NOINDEX cases
  of `TestSQLEmptyInSetOverlayReadsNothing` fail; after it all pass.
- The full Flex root-package suite fails no test that passes on `main`, and the
  RAM CI layout (4 snapshot + 3 ordinary shards) passes.
- `gofmt -l`, `go vet ./...` and the unit-only pass are clean.
