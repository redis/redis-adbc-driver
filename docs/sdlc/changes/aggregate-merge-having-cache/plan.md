# Plan

2026-11-30 (base main `19f08665`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Read the merge path:
   - `partitionedAggregate`'s merge loop and `havingSubqueryValues`;
   - `reduceTupleRuns` and `reduceCountGroups`;
   - what `tupleAggregateShape` admits: `tupleHavingExpr`, `tupleInputExpr` and the simple output expressions;
   - the `execCache` writers that those expressions reach (`evalInList`, `buildInList`, `literalOperandType`, `resultType`).
2. Move the shard goroutines into `mergeAggregateShards`, unchanged, so a test can drive them without Redis.
3. Add `TestAggregateMergeShardsHavingCachePerShard` (no Redis). It builds a partial-groups tuple plan by hand, spills 256 groups from two simulated partition workers, and runs the 16 merge shards with:
   - `COUNT(*) IN (1, 3, 5) OR SUM(v) IN (0, 4, …, 124)` (a short list and a hash set);
   - `SUM(v) + '1' > 101` (an untyped literal).

   Run it on main's code, with and without `-race`, and record the failures.
4. Give each shard a copy of the executor with its own `execCache`, made before the shards start. Rerun the test with `-race`.
5. Run the unit-only suite, the aggregate and IN-list tests with `-race`, `go vet` and `gofmt`.
6. Follow-up after #748 merged (2026-12-01, base main `a3ed3db0`):
   - Add `TestSQLFlexPartitionedAggregateHavingInLists`, a SQL query with Q48-style IN lists and an untyped literal in `HAVING`, over a Flex managed table large enough for the partitioned aggregate.
   - Start a dedicated Software Flex fixture and verify 4x QPF.
   - Run the test on pre-fix and fixed builds, with and without `-race`, then remove the fixture.
