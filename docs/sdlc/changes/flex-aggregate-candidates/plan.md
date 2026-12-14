# Plan

2026-11-29 (base main `4ff23edc`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. On the TPC-DS SF1 Flex fixture, profile Q44 and its derived table with and without `HAVING`, and the subquery alone, with a local build that records every stage's diagnostics.
2. Add `partitioned_aggregate_having_test.go`: the `HAVING` forms admitted and refused.
3. Add `TestSQLFlexPartitionedAggregateCandidates`:
   - A Q44-shaped aggregate in Flex mode, with a `HAVING` subquery, compared with the same query on an identical RAM table.
   - With candidates, then with a shared budget too small for them.
   - A failing `HAVING` subquery, with and without groups.

   Run it before the change and record the failure.
4. Implement the `HAVING` admission and the candidate partitions.
5. Fix what the new test finds:
   - The caller's worker grant must be returned before the merge. Its `HAVING` subquery waited for it until the statement timeout.
   - Merge shards must not evaluate subqueries. They evaluated one each (16 times), sharing the statement's cache.
6. Run the aggregate, Flex, partition and `HAVING` integration tests on a Software RAM fixture with verified 4x QPF (`software-setup.sh --exec`). Run the unit-only suite.
7. Run all 99 TPC-DS queries at SF 0.1, and compare each query's rows read with the baseline library's run.
8. On SF1, profile Q44 with both libraries, then run focused harness A/Bs.
