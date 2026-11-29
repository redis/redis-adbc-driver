# Spec

2026-11-29; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## `HAVING` in the partitioned aggregate (`tupleHavingExpr`)

The partitioned aggregate filters each merged group by `HAVING`. It now admits:
- the plan's aggregates and constants;
- comparisons, `AND`, `OR` and `NOT`;
- arithmetic: `+`, `-`, `*`, `/` and unary minus;
- uncorrelated scalar subqueries.

Columns, functions and every other expression keep the serial aggregate, as before.

**Evaluation:**
- **Subqueries:** the coordinator evaluates each uncorrelated scalar subquery once, after the partitions are read and before the merge (`havingSubqueryValues`). It does so only when some partition produced a tuple, or the aggregate has no `GROUP BY` and so always has one group. A grouped aggregate without groups never evaluates `HAVING`, as in the serial aggregate.
- **The merge shards** run concurrently and get a copy of `HAVING` with those values as literals; the aggregates keep their nodes. So no shard evaluates a subquery or writes the statement's cache.
- **Errors:** an error from a subquery, such as more than one row, is returned as the serial aggregate would return it. As before, an evaluation error re-runs the serial aggregate.
- **The worker grant** is now returned once the partitions are read, before the merge. A subquery that is itself a partitioned aggregate gets workers of its own, where it used to wait for the grant its caller held.

## Flex candidate partitions (`flexAggregateCandidates`)

With Flex, a partitioned aggregate whose filter has Search terms counts the filter's complete candidates first:
- **Within the shared candidate budget** (524,288 rows, `flexSharedCandidates`), they are fetched once. Their row IDs are cut into chunks of 4,096 (`flexAggregateCandidateRows`).
- **The workers** each read candidate chunks instead of exact directory ranges. Each row is still checked against the complete predicate, with the same newest-version visibility as an unpartitioned candidate scan.
- **After the reads**, the statement's pin is checked, as streamed joins check it.
- **Fallbacks:** no Search terms, no plain index, a count that Search refuses, or a set over the budget keep the exact directory partitions, as before. Without candidates, zero chunks produce no tuples.

Counting first costs one more evaluation of the filter when the candidates fit. When they do not, it saves fetching the budget's rows before the refusal.

## Not covered

- **The two identical derived tables** of Q44 are still evaluated separately.
- **Serial aggregates** (`parallelAggregate`) still read their filter's candidates serially, within the single-scan budget.
