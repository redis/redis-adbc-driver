# Intent

2026-12-08. A Claude Code session found this while it measured
[#900](https://github.com/redis/redis-adbc-driver/pull/900) (the RAM part of
[#677](https://github.com/redis/redis-adbc-driver/issues/677), TAG key mirrors
on RAM managed indexes), and asked: "Make a RAM join with a small,
key-filtered fact side push the fact's join keys down to the dimension,
instead of reading the whole dimension." This record covers that change on
`main` `3ecc438e` (#900 merged). See [spec](spec.md), [plan](plan.md) and
[validation](validation.md).

## Problem

On Redis Software RAM (3 shards, 4x QPF), with `orders` (1,000,000 rows) and
`customers` (250,000 rows), both managed and both with TAG key mirrors, this
query took about 0.9 s:

```sql
SELECT o.id, c.name FROM orders o JOIN customers c ON o.cust = c.cid
WHERE o.id IN (<100 ids>)
```

The 100-key lookup of `orders` alone took about 8 ms. The plan was a streamed
snowflake join, which read all 250,000 customers as its dimension. With 1,000
keys it took about 12 s
([#900's validation](../ram-key-tag-mirror-677/validation.md)).

## Desired outcome

When a streamed join's fact side is small and selected by a known key set,
the fact's join keys restrict the dimension read on RAM. Where the dimension's
join column has a TAG key mirror, that read uses the mirror union. Results,
NULL semantics, join types and cancellation stay the same. A key set too
large for a union keeps the current plan.

## Exclusions

- Flex keeps its plans. Its managed reads use exact directories, not counted
  Search candidates, and its analytical shapes were measured as they are.
- Term limits are unchanged: at most 1,000 distinct keys per join column, and
  an `IN` list over 1,000 values still scans its table.
- No storage, index-layout or option change.
- Analytical workloads were not measured on RAM: OLAP benchmarks run on Flex.
  The cases here are transactional point joins.
