# Intent

2026-12-04 (US Pacific). Base: `main` `5984f285` (#838 merged). Requestor:
Albert Wong. Author: Claude. Status: implemented and validated on dedicated EC2
hosts; human review pending. See [spec](spec.md), [plan](plan.md) and
[validation](validation.md).

## Problem

Running the ordinary `REDIS_URI` suite against a Software Flex database (Flex v2
with Search on disk, so `adbc.redis.flex=auto` selects Flex mode) found four
defects, recorded in the [suite inventory](../flex-uri-suite-inventory/validation.md):

- [#828](https://github.com/redis/redis-adbc-driver/issues/828):
  `pg_relation_size` and `pg_total_relation_size` on a managed table fail in Flex
  mode (`Flex mode does not support unbounded server pipelines or adopted
  indexes`). They list keys with an unbounded FT.AGGREGATE over the table's own
  index, which Flex mode refuses, and which also ignores the pinned snapshot
  directories every other managed read uses.
- [#829](https://github.com/redis/redis-adbc-driver/issues/829): an uncorrelated
  `IN (SELECT …)` that returns no rows still reads every row of a snapshot
  overlay in Flex mode. `planWhere` returns before the union term that would
  have found the empty set.
- [#830](https://github.com/redis/redis-adbc-driver/issues/830): `GROUPING SETS`,
  `ROLLUP` and `CUBE` read the table once per set in Flex mode, because
  `groupingPlan.indexable` predicts index aggregation that `indexAggregate`
  never does there.
- [#831](https://github.com/redis/redis-adbc-driver/issues/831): a filtered
  `SELECT` of a single published baseline without ORDER BY or LIMIT reads every
  row in Flex mode, because `prepareScan` turns the baseline into an overlay,
  which drops its Search terms.

Results were correct in #829–#831; only the reads were wasted. #828 was an error.

## Desired outcome

- Relation sizes work on managed tables in both modes and measure the
  statement's visible rows.
- An uncorrelated IN whose set can't match reads no rows, whatever the table's
  read path.
- In Flex mode, the grouping sets of one query share one read.
- In Flex mode, a filtered scan of a single published baseline reads its
  complete Search candidates, with or without ORDER BY or LIMIT.
- Each fix has a focused regression that fails before it, and the RAM and Flex
  suites keep passing as they did.

## Exclusions

- `pg_stat_user_tables` counts rows with an FT.AGGREGATE GROUPBY too; it is not
  part of these issues (see the [plan](plan.md#follow-ups)).
- Relation sizes of unmanaged, foreign, live or adopted tables keep their
  existing path; in Flex mode those still return the existing refusal.
- No Search candidates for multi-segment overlays in Flex mode (documented as
  directory reads).
- No timing or performance claims; the evidence is command counts.
