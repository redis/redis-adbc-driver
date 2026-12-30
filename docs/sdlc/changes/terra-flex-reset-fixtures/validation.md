# Terra Flex fixture validation

Validated against a disposable Terra Flex cluster with two primary endpoints. The operator authorized database resets. Endpoint details and credentials are excluded.

| Check | Result |
| --- | --- |
| Test package compilation | Passed |
| Fixture-independent Go suite across all packages | Passed |
| CI runner Python tests | 17 passed |
| Temporary ACL user on the seed, primaries and replicas | Authentication passed at each endpoint |
| Terra ACL client-name and restricted reader smoke cases | Passed |
| Terra managed cluster statements and partition production | Passed |
| Flex capability probe without persistent metadata | Passed |
| Group-cap fallback case | Skipped because Flex does not use Search reducers. The fixture reached the capability check without a slot redirect |
| Two-primary reset regression | Passed with keys and Search definitions seeded before reset |
| Full-run ACL driver, client name, read-only user, execution abort, Search permissions, and adoption cases | Passed |
| Full-run aggregate paging followed by the exact BIGINT snapshot test | Both passed. Previously the latter refused to start because the reset left Search indexes behind |
| Full-run cleanup denial recovery | Passed on replay with a 30-second fixture deadline, below the two-minute lease. The original 10-second deadline expired |

## Completed Terra Flex run

All selected tests reached a terminal result on December 30, 2026. This baseline used driver revision `7053bd76` plus the original Terra fixture changes. The snapshot inventory ran with Go's race detector. Results use the latest outcome for each top-level test. The inventories overlap.

| Inventory | Total | Passed | Failed | Skipped |
| --- | ---: | ---: | ---: | ---: |
| Snapshot CI | 1,118 | 812 | 64 | 242 |
| Cluster API | 41 | 36 | 1 | 4 |
| Flex-specific | 101 | 80 | 1 | 20 |

The recovery runner reused completed outcomes, ran the Cluster API and Flex inventories before resuming Snapshot CI, and gave the remaining command-by-command tests independent package deadlines. The final reset regression seeded keys and Search definitions on both primaries, ran the reset, and verified zero keys and zero Search definitions on each primary.

- The Cluster API foreign-refresh test found that `PrepareForeignIndexRefresh` accepted an operation on Flex even though `RefreshForeignIndexes` rejects managed foreign indexes there.
- The long UTF-8 TAG test reproduced the indexing failure tracked in MOD-22185.
- Several test wrappers received `MOVED` on metadata reads. The ACL probe encountered a read-only replica, and the Flex-specific fault injection test failed to reach the range read. Those cases leave routing and fault-injection coverage incomplete.
- Other failures included short statement or partition deadlines, retained-key cleanup, and timeouts during large fixture inserts. The final wide HASH test timed out while seeding rows. The mixed-owner delete test had an unexpected follow-up count and requires a controlled replay to establish the data outcome.
- Provider failover remains unverified. The Terra team identified topology signals for observing promotion, and a supported trigger for the disposable database is still pending.

## Follow-up for #1258

The follow-up uses `main` at `ab6e5140`, which includes `56e2af6d` (managed foreign-index imports on Flex). The API supports direct refresh on this revision. Retained preparation now uses the same Flex-aware foreign source. An early replay against `main` established that the historical direct-refresh refusal no longer applied.

Targeted replays used the same disposable Terra Flex cluster and Go's race detector. Initial refresh results were recorded before the deterministic membership-miss assertion was added.

| Case | Result |
| --- | --- |
| `TestFlexManagedForeignRefreshLargeHash` | Passed in 109.10s. Both refresh forms copied the 9 MiB source HASH's indexed field. The original payload length was preserved |
| `TestSnapshotClusterOperationForeignRefresh` | Passed in 57.10s. Direct refresh published the original values, preparation left them visible, and resume published the captured values after source removal |
| `TestACLFlexDetection` | Passed in 38.06s with a probe-index check on both primaries |
| `TestACLFlexCapabilityProbe` | Passed in 25.57s. The cluster-aware probe reached the owning primary and left no probe definitions on either primary |
| `TestACLHashTools` | Passed in 63.59s |
| `TestACLLiveTablesReader` | Passed in 125.85s, including the denied-write assertions |
| `TestRetainedPartitionAPIIndependentProcessAndMinimalACL` | Passed in 33.29s with two independent readers |
| `TestSnapshotClusterOperationForeignRefresh` with an injected INKEYS miss | Passed in 57.23s. The real Search inventory recovered the missing membership and resume published both rows |
| `TestLiveCollectionIncrementalStream` | Passed all five cases in 45.62s |
| `TestLiveCollectionStreamLifecycle` | Passed all ten cases in 47.46s, including uncertain SCAN and HASH replies, cancellation and buffered-result checks |
| `TestSnapshotIngestAdmissionLostReplyDoesNotReplay` | Passed in 29.96s |
| `TestSnapshotSQLAdmissionLostReplyDoesNotExecuteOrReplay` | Passed in 34.93s |
| `TestSnapshotCompactionAtomicIncompleteCopyResumes` | Passed in 101.53s. The injected write reached the catalog primary, left a durable incomplete marker, and resumed to the expected 257 rows. The first replay had reached the marker but exhausted the 15-second drain budget. The Cluster API test allows one minute for the whole drain |
| `TestUnmanagedArrowDoesNotClaimManagedAdmission` | Passed in 23.02s |
| `TestUnmanagedArrowCreateRefusesMissedInitialRow` | Passed in 12.40s |
| `TestSQLSnapshotCleanupDeniedRecovery` | Passed in 37.12s |
| `TestManagedStatementTimeoutSQL` | Passed in 48.14s |
| `TestStatementTimeoutApplicationOwnedModes` | Passed both application-index and driver-index cases in 120.76s |
| `TestStatementTimeoutSessionDefaults` | Passed in 16.40s |
| `TestStatementTimeoutStreamLifetime` | Passed in 25.03s |
| `TestUnmanagedPartitionsExpiryAndActiveReader` | Passed in 35.43s. The worker joined within the fixture TTL and the test expired admission explicitly |
| `TestUnmanagedArrowReplaceCancelAndClose` | Passed both interruption cases in 57.05s |
| `TestSnapshotUtilityCopyBoundaries/beyond_total_bytes` | Passed in 124.88s with the original 33 × 2 MiB source. COPY wrote all 33 rows in 33 bounded batches. The source equality check passed |
| Arrow acceptance storage cleanup sample | `uint8` and `uint64` passed, including partition readback and cleanup, in 106.02s total |
| `TestSQLWideHashFetchBothAPIs` | Passed in 215.01s with the original 5,000 rows. The seed used five publications and the test reached both the SQL and partition read assertions |
| `TestFlexReadRobustness` | Passed disconnect, timeout, and cancellation in 55.27s total. Each path delivered 4,096 rows before the faulted `ZRANGE` and verified all 4,097 rows in a fresh statement |
| Final reset | Passed at 18:40 UTC. Both primaries reported zero keys and zero Search definitions |
| Fixture-independent Go suite | Passed across all packages |
| CI runner Python tests | 17 passed |

The minimal ACL cases allow the specific denial of best-effort `CLIENT SETINFO`. They still fail on unexpected ACL denials. No extra access was added to the fixture principals.

The first read-fault replays reached only buffered results. After the fixture crossed the directory page boundary, Terra's client recovered from single disconnect and timeout faults by retrying the read. The final terminal-failure checks sustained disconnect and timeout across attempts and kept the synthetic timeout on the affected socket until retirement. The measured terminal lags were 1.97s for disconnect, 1.81s for timeout, and 83ms for cancellation. The test recorded four disconnect faults, eight timed-out reads, and one cancellation fault.

These results cover the selected regressions. The historical full-suite totals above still describe the original run. Remaining large-workload timeouts and provider failover require separate verification.

[Intent](intent.md) · [Specification](spec.md) · [Plan](plan.md)
