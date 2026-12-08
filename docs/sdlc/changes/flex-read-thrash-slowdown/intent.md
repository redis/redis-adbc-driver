# Intent

Requested 2026-12-07 (UTC) by the session validating [#862](https://github.com/redis/redis-adbc-driver/issues/862) ([PR #884](https://github.com/redis/redis-adbc-driver/pull/884)), on the user's behalf. Base: main `c5871a8a`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

Background:
- **The report.** `TestSQLFlexPartitionedAggregateHavingInLists` (root package, Flex `REDIS_URI` suite) sometimes appeared to hang on a 256 MiB Search-on-Flex fixture. It normally takes about 24 s. On an EC2 m7i.4xlarge host it once took 611 s in a full-suite run of `main`. Later, in a slice of the suite on fresh databases, it was still running when the 11-minute binary timeout fired, on both `main` and #884's branch.
- **What the timeout showed.** The goroutine dump had the partition workers in a go-redis `Pipeline.Exec` of 1,000 HMGETs, waiting for replies: `partitionedAggregate` → `aggregateTupleSource` → `scanFlexPartialGroups` → `scanPages` → `snapshotDeltaScan.next` → `fetchSnapshotPhysical` → `fetchRowsChunk` → `fetchHashCommands`.
- **Independent of #862.** #884 doesn't touch partitioned aggregation, and the stall reproduced on `main`.

Outcome wanted:
- **A focused reproduction** with timings and the server's state during the stall: SLOWLOG, INFO, Search worker and disk-GC state, `node_wd` logs.
- **A determination** of whether the driver or the server causes it.
- **If driver-side**, a fix and a retained regression test. **If server-side**, a write-up for an internal Redis ticket, with no ticket keys in this repository.

Scope:
- Investigation and documentation. No driver, test or harness change is made unless the cause is in the driver.
- Flex means Flex v2 with Search on disk, with verified 4x QPF ([Flex scope](../../../redis-flex.md)).
- Not covered: provisioning EC2 again. The reproduction used a dedicated local fixture, with the block-device limits of an EBS gp3 volume applied to its container.
