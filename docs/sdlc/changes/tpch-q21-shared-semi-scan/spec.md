# Specification

2026-12-02; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Siblings (`linkSemiSiblings`, `go/semijoin_shared.go`)

After a SELECT's WHERE clause is bound, its top-level conjuncts are examined.
Each conjunct, with any `NOT`s removed, that is a decorrelated EXISTS / IN
subquery (`sq.semi` set) with a single-table body is a sibling. When there
are at least two, each records the list of all of them (`semiJoin.siblings`).
It is a static plan property; whether a sibling joins a build is decided when
the build runs.

## The shared build (`buildSharedSemiJoins`)

`buildSemiJoin(sq)` first tries a shared build. It builds `sq` together with
every sibling that:
- reads the same table under the same pinned snapshot: the same schema, name,
  row prefix, index, overlay flag and segments (`sameSemiTable`; row prefixes
  are never reused);
- is unbuilt, not failed and not probed, and would be built whole before the
  outer rows anyway (`semiJoinState`'s `eager`: on Flex, in memory, or a small
  inner side).

Each body, the trigger's included, must be a plain read that `visitSelectRows`
would stream (`sharedSemiBody`): one stored, managed, non-live table, no
joins, derived tables, ORDER BY, LIMIT, OFFSET, recursion, GPU request,
retained allocation, or subquery in its WHERE or select list. Its prepared
scan must push nothing down (`plainSemiScan`): query `*`, no direct keys, no
`none`, no HASH scan, late projection, row-ID ranges, tie sort, ordered
visibility, limit or partition, and no sort but the implicit insertion order
(by row ID) that a plain read gets without Flex. Such a scan reads every row
and evaluates its body's whole WHERE clause on each.

With no qualifying sibling, `buildSemiJoin` builds `sq` alone, as before.
Otherwise:
- **One scan.** The trigger's prepared request is opened with the union of the
  bodies' needed columns (select lists and WHERE clauses) and no predicate
  (`wherePlan{query: "*"}`, so no residual or original predicate is applied).
- **Each body on each row.** On every row, each live body evaluates its own
  WHERE clause (only TRUE keeps the row), then its select list, on its own
  evaluation environment, and adds the row to its own groups (`semiBuilder`,
  the per-row logic of the former `buildSemiJoin`).
- **Failures stay per body.** A body whose clause or select list fails on a
  row, or whose key or residual value can't be hashed, is marked `failed`
  alone, as its own build would be. Its outer rows then run per row, which
  reports any error the original query has. The scan stops once every body
  has failed.
- **A read error** (opening or paging the scan) fails the trigger alone, as
  before, and leaves the siblings unbuilt, for their own builds.
- On success each body's groups, distinct keys and row count are stored, as
  its own build would store them.

`subqueryStats.semiJoins` still counts each body built; the new
`subqueryStats.sharedSemiJoins` counts those built from a sibling's scan.

## Unchanged

- Which subqueries are decorrelated, and the eager, adaptive, by-cost and
  page-probe choices.
- Evaluation, NULL semantics, residual groups and fallbacks.
- A lone semi-join's build, which still streams through `visitSelectRows`.

## Acceptance

- **One scan.** For an EXISTS and a NOT EXISTS over one 12,288-row table (Flex)
  or 960-row table (default mode, small enough to be built first), in either
  order, with and without disjoint predicates of their own, and as a filter
  on one input of a join, the count matches a Go evaluation in SQL's
  three-valued logic. The inner table's rows are read once (N row reads, not
  2N) and one body is built from its sibling's scan.
- **Failing first.** On main the same test reads 2N rows.
- **Isolation.** A NOT EXISTS whose own condition divides by zero on rows that
  its per-row runs never reach fails alone: the EXISTS is still built from the
  shared scan, and the count is right.
- **Different tables** are not shared.
- **Mutation checks.** The test fails if one body's failure fails all bodies,
  or if the shared scan keeps the trigger's predicate.
- **Existing suites pass:** semi-join, residual, Flex whole-build, streaming
  and subquery suites under `-race`, and the full package.
- **SF1 Flex.** Q21 validates against DuckDB, reads lineitem once for its
  builds, and runs faster than with main's library.
