# Plan

2026-12-04 (base main `17573a06`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. **Profile on the EC2 host.** On a dedicated EC2 host with #636's Flex profile (TPC-H SF1 loaded with main), profile Q18 and Q4. Run each in a fresh client with a long deadline and a full fetch, validate against DuckDB, and sample per-thread CPU of the shard, proxy and client.
2. **Check the regression window.** Compare `7c83c486` with `208a7c63` for code that could change Q18's or Q4's reads.
3. **Add the workers.** Add `workerBudget.tryAcquireBounded` and its unit test.
4. **Add the parallel read.** Add `visitFlexParallelRows` and call it from `visitSelectRows` before the serial cursor.
5. **Add the integration test.** Add `TestFlexParallelWholeRead`.
6. **Run the tests.** Run the unit-only suite, `gofmt` and `go vet`. Run the semi-join, worker-budget and new Flex integration tests on a disposable Flex test database, and the semi-join and subquery tests on a disposable RAM database. Both have verified 4x QPF, are on the same cluster and are never the benchmark database. Delete them afterwards.
7. **Profile the alternatives.** In fresh profiling clients, compare Q4 and Q18 with main, with this change, and with the separate batched-row-read change. Verify QPF before and after each set.
8. **Recover the fixture.** A shard hang in the driver's probe `FT.CREATE` interrupted the second profiling set, and the watchdog restarted the shard. After the reload, wait for the compaction gate without a rewrite.
9. **Run the harness.** With the harness's focused protocol, in fresh folders and alternating the order (ABBA), time Q4 and Q18 with main against this change.
10. **Record the results.** Record the results, the Q18 finding and the upstream hang in [validation](validation.md). Copy the host records to the worktree's ignored `go/build/`. The coordinating session tears down the EC2 resources.
