# Specification

2026-12-04; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Where it applies (`flexKeyedSemiJoins`, `go/semijoin_flex_keyed.go`)

`scanMem` (`go/query.go`) filters a join's materialized rows by the
decorrelated subqueries of its residual (`probes`). Before its existing
by-cost whole builds (#662), it now offers those probes to
`flexKeyedSemiJoins`, which does nothing unless Flex is enabled.

A probe qualifies (`flexKeyedColumn`) when:
- it is a decorrelated EXISTS or IN (`sq.semi`) whose body is not a join and
  whose left side is not a row (a row IN's probed groups aren't answered);
- its state is eager (on Flex, built whole before its outer rows), and not
  yet built, failed or probed;
- its body is a plain read of one stored managed table (`sharedSemiBody`),
  with row-ID snapshots on Flex, a plain index and snapshot segments;
- its first select item, the first inner key, is an indexed integer column
  with a simple field name.

Qualifying probes over the same table (`sameSemiTable`), first key column and
first outer reference form a group, built together.

## The keyed build (`flexKeyedBuild`)

- **Keys.** The distinct non-NULL values of the first outer reference over
  all rows, converted to the inner column's type. Any value that can't be
  hashed, converted exactly, or is outside ±2^53 (Search's numeric precision)
  cancels the keyed build.
- **Cost.** It runs only when the inner side has at least 8,192 rows and
  `keys × 2.1 ms / min(workers, 6)` is less than `inner rows × 16 µs`.
  Workers are the connection's worker budget, at most 8, when parallel probes
  are allowed for the table; otherwise 1. The constants come from this
  fleet's measurements ([validation](validation.md)).
- **Scans.** Each member's scan is prepared as its whole build would prepare
  it, and must be a plain scan (`plainSemiScan`). The shared request reads
  the union of the members' needed columns, their WHERE clauses' columns and
  the key column.
- **Batches.** Keys are sorted and split into batches of 256
  (`flexUnionBatchTerms`); each becomes one union of point terms
  (`integerRunUnionQuery`).
- **Reads.** Workers take batches in turn. For each, one Search evaluation
  returns the batch's complete Flex candidates (`fetchCompleteFlexCandidates`
  with the scan budget, 131,072 rows / 16 MiB); a refusal or an over-budget
  batch cancels the keyed build. The scan opened over those candidates keeps
  snapshot visibility (newest versions and tombstones, as any complete Flex
  candidate scan). Only rows whose newest first key is in the batch are
  kept.
- **Bodies.** On each kept row, every member not yet failed evaluates its own
  whole WHERE clause and select list and adds the row to its own builder
  (`sharedSemiMember.visit`, as in the shared whole build). A body that fails
  on a row is marked failed alone; if every body fails, the keyed build is
  cancelled.
- **Merge.** Each worker has its own builders; they are merged per member
  (`semiBuilder.merge`): row counts, distinct keys up to the union limit,
  EXISTS groups, residual groups (each merged row kept or dropped as
  `keepResidualRow` would decide it) and IN value sets.
- **Result.** After the snapshot pin is validated, a member that failed is
  marked failed, so its per-row runs report the original query's errors (its
  whole build reads the same rows). Any other gets the merged groups and,
  as `probed`, the full key tuples of every outer row with no NULL key. Its
  `evalSemiJoin` then answers those keys from the groups, as for page probes;
  any other key runs per row.

Any read, merge or pin error, a refused batch or cancellation leaves every
member's state as it was: the whole build, page probes or per-row runs follow
as before. A failure other than cancellation sets the execution phase to
`flex_keyed_semi_join_fallback`; the build itself runs under
`flex_keyed_semi_join_build`.

`subqueryStats.semiJoins` counts each member built or failed here, and the
new `subqueryStats.keyedSemiJoins` counts those built.

## Unchanged

- RAM and non-Flex behavior, and semi-joins over a scan's pages (not a join's
  materialized rows).
- Which subqueries are decorrelated, the eager and adaptive choices, page
  probes, by-cost and shared whole builds.
- Evaluation, NULL semantics, residual groups and fallbacks.

## Acceptance

- **Merge.** Rows split among three builders and merged give the same row
  counts, groups, distinct keys, residual decisions for every outer value and
  three-valued IN / NOT IN results as one builder of all rows, for EXISTS
  with `<>`, `<`, `>=`, two residuals, and IN. Removing either the residual
  or the IN merge fails the test.
- **Keyed build.** In Flex mode, for EXISTS + NOT EXISTS (both orders), IN
  and NOT IN filtering a join's rows, with NULL keys, NULL residual values and
  outer keys without inner rows, counts match a Go evaluation in three-valued
  logic. The inner rows read are exactly those of the outer keys, once for
  both siblings, and fewer than a quarter of the table. Without the hook, the
  same test reads the whole table.
- **Whole build kept** for a scan's pages and when every inner key is an
  outer key.
- **Existing suites pass:** semi-join and subquery suites, Flex whole-build
  and shared-scan tests, the full package, the unit-only pass, `gofmt` and
  `go vet`.
- **SF1 Flex.** Q21 validates against DuckDB and finishes under the harness's
  60 s statement deadline, in ABBA order against main on the same host.
