# Intent

2026-12-04 (US Pacific). Base: `main` `1b995195` (#850 merged). Requestor:
Albert Wong. Author: Claude. Status: implemented and validated on local
Redis Software fixtures; human review pending. See [spec](spec.md),
[plan](plan.md) and [validation](validation.md).

## Problem

[#850](https://github.com/redis/redis-adbc-driver/pull/850) made relation sizes
measure a managed table's visible rows from its pinned snapshot directories
([#828](https://github.com/redis/redis-adbc-driver/issues/828)). Its
[plan](../flex-read-shortcuts-828-831/plan.md#follow-ups) left
`pg_stat_user_tables` out of scope. That view computes `n_live_tup` for every
table with `FT.AGGREGATE <table index> * GROUPBY 0 REDUCE COUNT 0`:

- Flex mode refuses the grouped aggregate, so the whole view fails with
  `Not Implemented: Flex mode does not support unbounded server pipelines or
  adopted indexes` whenever the catalog lists a managed table.
- On RAM the table's own index is its newest segment's. After a second
  committed segment the view counted only that segment's documents, and it
  counted tombstones as rows. On a 32-row table it reported 2; after deleting
  7 rows it reported 7.

## Desired outcome

- `n_live_tup` of a managed table equals `SELECT count(*)` of the same
  statement, in both modes, through baselines, appended segments, superseded
  versions and tombstones.
- Counting a single published baseline reads no rows.
- Unmanaged and live tables keep their existing index count.
- A focused regression fails before the fix and passes after it on Redis
  Software RAM and Flex, both with verified 4x QPF.

## Exclusions

- In Flex mode the view still returns the existing refusal while the catalog
  lists an unmanaged or live table: their count stays the FT.AGGREGATE on the
  application's index, which Flex mode refuses.
- The other `pg_stat_user_tables` columns stay NULL or zero; there are no
  cumulative statistics.
- No timing or performance claims.
