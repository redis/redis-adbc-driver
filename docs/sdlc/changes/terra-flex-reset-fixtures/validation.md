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

All selected tests reached a terminal result on December 30, 2026. The snapshot inventory ran with Go's race detector. Results use the latest outcome for each top-level test. The inventories overlap.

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

[Intent](intent.md) · [Specification](spec.md) · [Plan](plan.md)
