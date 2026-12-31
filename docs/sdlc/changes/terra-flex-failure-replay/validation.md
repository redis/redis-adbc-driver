# Terra Flex follow-up validation

Base revision `f8e1ab21` contains PR #1259. Replays use Go's race detector against the same disposable two-primary Terra Flex fixture. The original full-suite counts remain in the [baseline validation record](../terra-flex-reset-fixtures/validation.md).

The Arrow profile fixture used `adbc.redis.backend=native`. The driver accepted Arrow batches and stored their rows through ordinary Redis commands.

| Previously failed case | Result |
| --- | --- |
| `TestSnapshotManagedArrowProfile` | Passed both native profiles in 38.69s |
| `TestLivePointReadRechecksReRegisteredIndex` | Passed in 33.64s, including rejection after the replacement Search index was removed |
| `TestSnapshotUtilitySingleRowByteBoundary` | Passed in 36.87s. Two exact 24 MiB packets were accepted, the one-byte-over packet was refused, and the test verified the written row images and cleanup |
| `TestSnapshotWriteAdmissionWaitsForCompactionPublication` | Passed in 40.79s. The writer waited at the publication gate, resumed after release, and left no pin after the timeout case |
| `TestSnapshotCatalogDMLMetadataDependencies` | Passed in 46.06s |
| `TestSnapshotCatalogAdmissionWaitsBeforeArrowInput` | All four cases passed across two runs. The append cancellation case passed on replay in 27.43s |
| `TestSnapshotIngestAdmissionWaitsBeforeInput` | Passed in 65.71s. The independent target published while the first writer waited without consuming its input |
| `TestSnapshotIngestAdmissionCancellation` | All three cases passed across two runs. The deadline case passed with the corrected join timer in 32.26s |
| `TestSnapshotSQLAdmissionConcurrentDML` | Passed all five cases in 378.94s, covering INSERT, UPDATE, DELETE, MERGE, and mixed SQL and Arrow writers |
| `TestSnapshotSQLAdmissionCancellation` | Passed cancellation, deadline, and close cases in 109.41s. The deadline case also passed with the corrected join timer in 34.79s |
| `TestSnapshotSQLAdmissionWaitsBeforeExecution` | Passed in 49.58s |
| `TestSnapshotSQLAdmissionWaitsForFullLineageWithoutReplay` | Passed in 166.00s. All 20 updates completed at the full lineage boundary, with exactly 20 row writes and the expected table result |
| `TestSnapshotWriterHandoffIndependentDatabases` | Passed handoff and closing a queued writer in 92.52s |
| `TestSnapshotWriterHandoffUncoordinatedNativeGate` | Passed cancellation and lost-reply cases in 110.65s |
| `TestSQLRekeyCloseAfterSwitch` | Passed with both acknowledged and lost replies in 164.57s. Each case preserved the committed rename and finished cleanup |
| `TestSQLRekeyCloseGivesUp` | Passed in 129.92s. Close returned in 154 ms with the expected incomplete-cleanup error and verified safe reclamation. The replay with the five-second cluster compaction step also passed, with Close returning in 155 ms |
| `TestSnapshotNestedReadsShareRoot` | Passed all five join, CTE, subquery and row-ID cases in 208.06s |
| `TestSnapshotSelectiveCompactionRepairsIncompleteTombstoneBatch` | Passed in 53.03s. The resumed Flex compaction retained the winning tombstone and published the expected rows |
| `TestSnapshotStagingReferencesAndServerDataFence` | Passed in 67.87s. Both ownership checks refused the original mixed-owner DEL and both rows remained until their expected reclamation points |
| `TestSnapshotDirectoryAggregateExactAndPinned` | Passed in 550.90s with the driver transport budget and again in 260.00s after batching published proofs, a 53% reduction in this replay. Both runs used the same 4,096-row fixture and retained the exact and pinned-result assertions |
| `TestSnapshotDirectoryAggregateConcurrentPublication` | Passed in 72.69s with both batching changes and the same two-minute reader deadline. The first replay exhausted the package deadline and the published-only replay hit the reader deadline |
| `TestSnapshotLargeRewriteBatches/update` | Passed in 423.67s with both batching changes and the default statement deadline. The test rewrote all 100,001 rows, verified their final values, and confirmed the pinned source remained intact |
| `TestSnapshotStreamRetainsGeneration` | Passed in 278.07s. The original reader returned all 12,001 rows from its pinned generation through an update. This is also the `stream_generation` case used by `TestSnapshotFlexContracts` |
| `TestSnapshotSubstraitRetainsGeneration` | All four cases passed across targeted replays. `alter`, `truncate`, and `drop` finished in 72.91s, 70.92s, and 71.70s. `compact_drop` passed in 88.56s after moving preparation before reader open. Both the update and compaction published while the original snapshot was pinned. Every case returned all 1,200 expected rows under the existing 30-second reader deadline |
| `TestSnapshotHashImportConfiguredDeadline` | Passed in 33.38s. The configured short deadline stopped capture before publication. Retrying with the default published the expected row and preserved the application HASH |
| `TestSnapshotHashImportBeyondCandidateQuota` | Passed in 2,974.18s with the one-hour operation deadline. The test published 200,001 rows, verified the expected count and value range, and checked the original HASH. The 25-minute attempt previously timed out during apply after validating the entire source journal |
| `TestPendingCleanupUsesCompleteHashInput` | Passed in 65.82s. Pending cleanup retained the pinned HASH input through truncation and reclamation |
| `TestSnapshotCompactionDiscardsUnindexedOutput` | Passed both fault cases in 112.13s. The test recovered from unindexed compaction output |
| `TestSnapshotCompactionBatchesBoundBytes` | Passed in 96.76s. The test verified the compaction byte and row bounds and all 100 large row images |
| `TestSnapshotParallelAppendAllocationReplyLoss` | Passed in 58.67s. The test observed one allocation claim and one input call. A fresh writer then published the expected row |
| `TestSnapshotParallelAppendCoordinatesExclusiveWriters` | Passed in 102.26s across INSERT, TRUNCATE, and `ALTER TABLE ... ADD COLUMN`. Each waited for the earlier append and verified the published result |
| `TestSnapshotSweepConcurrentRetirement` | Passed in 28.96s with concurrent collectors |
| `TestSnapshotCompactionBurst/takeover` | Passed in 58.53s. The successor reconciled the durable checkpoint after an injected lost reply and verified the final rows |
| `TestSnapshotCompactionQueueSustainsTwoTablesWithoutCallerRetries` | Passed in 309.01s. All 64 alternating updates completed without a caller retry, and the pinned reader still saw both original values |
| `TestSnapshotParallelAppendCompactionPressure` | Passed in 134.02s. All 12 concurrent appenders published one row apiece, with distinct values and row IDs and a bounded segment count |
| `TestArrowLayoutInventoryStorage` | The selected `fixed_size_list` and `map` cases passed in 117.04s total, including the partition readback and cleanup |
| `TestOperationAPICallerStopAtEveryCommand/status` | Passed in 218.77s. Both caller cancellation and deadline exhaustion stopped the operation at each of its 16 Redis commands |
| `TestFlexCompactionIncompleteCopyLargeRow` | Passed in 148.21s using the driver transport. The injected failure left the marker after writing the 9 MiB HASH. Flex retired that output and published exact rows with no duplicate Search documents |
| `TestFlexManagedLargeHashes` | Passed in 350.88s with the driver transport for compaction and the 9 MiB control writes. The suite verified deferred INSERT, early Arrow append, mixed DML compaction, insert-only compaction, and row/index equality |
| `TestSQLRekeyConcurrentWriters` | Both cases passed in 335.75s with the five-second cluster step and the same five-cycle condition. The test verified active writer backpressure and retained every acknowledged insert. The earlier attempts had stalled with a durable compaction job waiting to install and no active writer pin |
| `TestSQLRekeyTakeoverWait` | Passed in 130.90s with separate arrival and join deadlines. The replacement connection recovered while the old collector was held, and the stale collector left the new catalog root intact |
| `TestSnapshotCompactorCloseHonorsCallerDeadline` | Passed with the race detector and a worker that remains busy after cancellation |
| Fixture-independent Go suite | Passed across all packages, including a separate `go test -race -count=1 -p 1 ./...` run with Terra fixture variables unset |
| Final two-primary reset | Passed in 8.12s at 22:22 UTC on December 30. Both primaries ended with zero keys and zero Search definitions |

The initial close replay reported incomplete execution cleanup but exceeded the test's one-second wall-clock bound. The successful replay used the existing 150 ms caller deadline and one-second assertion.

The initial catalog replay passed three of its four cases. The append cancellation case hit transport errors during fixture setup and cleanup. The initial ingest cancellation replay passed explicit cancellation and connection close. Its deadline case reached the blocked admission, but the test's join timer expired before the caller deadline. The join timer now starts from the caller's deadline for that case.

The mixed-owner replay found both rows present before the delete and the private row missing afterward. The inspection hook was splitting the multi-key command before the driver's snapshot hook saw it. The revised test sends the original command through the driver connection and checks the explicit ownership refusal and each row after both fence checks.

The historical 100,001-row update reached its statement deadline while verifying row-directory membership. The first concurrent aggregate replay also exhausted its 12-minute package deadline while an update was checking missing private images one at a time. A two-row missing-image fixture now issues one pipeline for both proofs in the newer segment. A page of 256 missing images queues up to 512 commands for a published directory or 256 membership checks for a private directory. The race tests cover uncertain replies, count mismatches, and a missing HASH registered in the second proof. The Terra workload replays use the original row counts.

## Skips in the original reset run

Some coverage requires RAM-only Search paths. Other cases need an owned Software fixture with the Arrow module or provider controls for restart, checkpoint recovery, and failover. The supplied Terra Flex fixture exercises the native Redis backend.

The snapshot continuation reported missing cluster URI settings across 37 top-level groups. The separate Cluster API inventory passed 36 of those groups. Its one failure was the foreign-refresh operation, which passed the targeted replay in #1259. Historical feature guards reflect the revision that ran them. `ADD COLUMN` passed the Substrait retention and parallel append admission replays on the current branch.

MOD-22185 tracks native Redis behavior at the UTF-8 TAG boundary. The managed SQL replay now passes with the driver's [managed TAG workaround](../ram-flex-sql-parity/validation.md). Provider failover still requires a supported Terra trigger.

## Replay of outstanding failures

This replay uses driver revision `f039bbeb` and selects the original failed subcases that still lacked a passing Terra Flex result across #1259 and #1261. It runs serially against the same disposable two-primary fixture with Go's race detector. The final reset is a cleanup check. Provider failover was unverified in the baseline and is outside this failure replay.

| Selected case | Count | Result |
| --- | ---: | --- |
| `TestArrowAcceptanceStorage` | 48 | All 48 passed in 2,126.41s across two runs, including the four `America/New_York` cases. `uint8` and `uint64` had already passed in #1259 |
| `TestArrowLayoutInventoryStorage` | 14 | All 14 passed in 713.04s. The `fixed_size_list` and `map` cases had already passed in #1261 |
| `TestSnapshotCompactionExceedsStatementRowBudgetInBatches` | 1 | Passed on the exact rerun in 1,594.86s. Compaction copied all 100,001 rows in 13m 28.525s with a maximum copy batch of 64 rows. The prior replay completed both updates and then exhausted the two-minute deadline during copy |
| `TestOperationAPICallerStopAtEveryCommand/prepare_foreign` | 1 | Passed in 2,342.74s. The replay stopped at all 107 cancellation points and all 106 deadline points |
| `TestSQLTagLongValues` | 1 | Passed in 117.89s, including UTF-8 boundary values, equality and LIKE checks, a later update, and index rebuild |

The initial targeted replay completed on December 31, 2026, with 64 passes, one failure, and zero skips. The two-primary reset passed in 25.79s and verified zero keys and zero Search definitions on each primary.

The sole remaining case was rerun on Terra Flex with Go's race detector. The test uses the driver transport and a 35-minute whole-job deadline on cluster fixtures. The SQL row count and value range matched, a subsequent update succeeded, and the test's built-in cleanup verified both primaries were empty. All 65 cases selected for this follow-up now have passing replays.

[Intent](intent.md) · [Specification](spec.md) · [Plan](plan.md)
