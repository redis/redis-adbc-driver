# Validation

2026-12-04; see [intent](intent.md), [spec](spec.md), [plan](plan.md) and the [inventory](inventory.md).

## Environment

The client was a macOS arm64 host with Go 1.27.4 and Docker Desktop. It reached each fixture through a loopback-published Docker port. These are correctness checks only; nothing here was timed.

Each fixture had its own Compose project, container name and ports, apart from the shared `redis-adbc-flex` cluster and other sessions' fixtures. Nothing else ran on either one. Both were removed afterwards.

- **Software Flex**, built with `flex-setup.sh`:
  - Software 8.2.6-58, Redis 8.8.0, TLS;
  - one shard, 1 GiB with 256 MiB in RAM, noeviction;
  - the management API reported `bigstore` with `bigstore_version` 2 and `search_on_bigstore`;
  - verified 4x QPF: `query_performance_factor` active with scaling factor 4, 6 Search workers, `mnp`, 32 connections.

  The API certificate was installed as `software-setup.sh` does.
- **Software RAM**, built with `software-setup.sh`:
  - the same Software build, Redis 8.8.0, TLS;
  - three shards, 1 GiB, noeviction, no `bigstore`;
  - 4x QPF verified by the script, and the API reported `query_performance_factor` active with scaling factor 4.

## Commands

Each run built the root package's test binary from the working tree and ran it once through `test2json`:

```bash
go test -c -o "$SCRATCH/run.test" .
go tool test2json -t -p github.com/adbc-drivers/redis/go "$SCRATCH/run.test" -test.v=test2json -test.count=1 -test.timeout=180m > "$SCRATCH/run.json"
```

This is `go test -json -count=1 -timeout=180m .` for the one package, so `-p 1` holds.

For the Flex runs, the environment was:
- `REDIS_URI`, `SSL_CERT_FILE`, `REDIS_SOFTWARE_API`, `REDIS_SOFTWARE_CONTAINER` and `SOFTWARE_ADMIN_PASSWORD`, all for the Flex fixture;
- `REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed`, set only after the API showed noeviction and active 4x QPF, as `make test-software` does.

`REDIS_SNAPSHOT_URI`, `REDIS_SNAPSHOT_CLUSTER_URI` and `REDIS_FLEX_URI` were unset. The RAM run used `software-setup.sh --exec`, which makes the same checks and exports the same variables for its own fixture.

## Runs

| Run | Code | UTC | Top-level pass / skip / fail | Leaf failures |
|---|---|---|---|---|
| 1, Flex | `8b5946dc` (#827 merged with `main` `ad721b72`), before this change | 19:50:25–20:25:17 | 1,464 / 446 / 236 | 310 |
| 2, Flex | part of this change | 20:44:52–21:12:34 | 1,535 / 595 / 16 | 28 |
| 3, Flex | this change | 21:20:45–21:48:41 | 1,542 / 599 / 5 | 5 |
| RAM, default mode | run 3's test binary | 21:55:11–22:16:10 | 1,699 / 446 / 1 | 1, fixed afterwards (see [below](#default-mode-on-ram)) |

Each run exited 1, because of the failures listed. After run 3, the code changed in two places. A comment in `acl_integration_test.go` was reworded, and the cleanup in `TestSQLAlterCleanupResumes` was fixed after the RAM run.

The [inventory](inventory.md) lists every leaf failure of run 1 with its run-3 outcome. Besides the five (b) failures, run 2 found 23 failures that the edits so far hadn't covered. They were fixed and the changed tests rerun on the fixture before run 3:
- ALTER TABLE in setup steps of `TestSQLRBACSelect` and `TestSQLRekeyAbandonedMessages`;
- `TestSQLErrorStates`'s invalid target types, rejected before the refusal;
- the NULL-order tests (11 subtests) and partition readiness (5);
- `TestPrefetchUpdateDeleteAfterDiscovery`;
- the DD refusal in `TestACLSearchCommandsAndKeys`;
- cleanup after an early skip: the owned sequence in `TestSQLNewFeatureSQLStatesAndDependencies`, and the leftover `it_resume` table that broke `TestACLHashTools`.

### Skips in run 3

Run 3 skipped 1,092 tests and subtests:

- **884 skips that need an environment the run didn't provide.** They are exactly the tests that run 1 skipped:
  - 737 need `REDIS_SNAPSHOT_URI`, and 48 need `REDIS_SNAPSHOT_CLUSTER_URI`;
  - 13 need `REDIS_FLEX_URI` or another Flex fixture variable;
  - 48 are opt-in profiles, and 8 are subprocess helpers;
  - 30 need an owned fixture with particular permissions, a Cluster API endpoint, `REDIS_PAUSE_TESTS`, the Unicode normalization file or hosted telemetry.
- **185 refusal skips.** Each test asserted Flex mode's exact refusal before skipping:
  - ALTER TABLE: 110;
  - live HASH tables: 52;
  - materialized views: 14;
  - foreign indexes: 6 (one of them is the database option, whose message says `foreign_indexes`);
  - CREATE INDEX: 2;
  - unbounded server pipelines or adopted indexes: 1.
- **23 `skipFlexPlan` skips**, listed in the [spec](spec.md#plans-flex-mode-doesnt-use).

## (b) failures

Run 3's five failures are all (b). Each is filed or drafted, and each test is left as it was.

| Test | Run-3 failure | Filed |
|---|---|---|
| `TestSQLCatalogOIDLifecycle` | `pg_relation_size(…)`: `Not Implemented: [redis] Flex mode does not support unbounded server pipelines or adopted indexes` | [#828](https://github.com/redis/redis-adbc-driver/issues/828) |
| `TestSQLEmptyReadsNothing` | `… WHERE id IN (SELECT t_id FROM it_empty_u WHERE false)` read rows: `map[hmget:4]` | [#829](https://github.com/redis/redis-adbc-driver/issues/829) |
| `TestSQLRowValuePushdown` | `… WHERE (k1, k2) IN (SELECT k1, k2 FROM it_rv_s WHERE false)` read rows: `map[hmget:6]` | [#829](https://github.com/redis/redis-adbc-driver/issues/829) |
| `TestSQLGroupingSetsPushdown` | `GROUP BY GROUPING SETS ((region), ())`: `set [0] predicted in the index true, is false` | [#830](https://github.com/redis/redis-adbc-driver/issues/830) |
| `TestSQLTagLongValues` | `INSERT INTO it_tag_long8 …`: `snapshot index contains indexing failures` | upstream; a ticket for the internal tracker is drafted |

### A single published baseline without ORDER BY or LIMIT (#831)

No test fails on this one. A reviewing agent found it in `prepareScan`, which turns a single baseline into an overlay for a streamable scan, so the scan loses Flex mode's complete Search candidates. A throwaway probe test, not committed, confirmed it on the Flex fixture. It used a fresh table of 5,000 rows, `x = id % 100`, one segment, no overlay:

| Query | Rows | Row reads |
|---|---|---|
| `SELECT id FROM it_zz_base` | 5,000 | `hmget:5000` |
| `SELECT id FROM it_zz_base WHERE x = 7` | 50 | `hmget:5000` |
| `… WHERE x = 7 LIMIT 100000` | 50 | `ft.search:2 hmget:50` |
| `… WHERE x = 7 ORDER BY id` | 50 | `ft.search:2 hmget:50` |

### Long TAG values on Search on Flex

`TestSQLTagLongValues` passes on RAM. On Flex, the INSERT fails because the server records an indexing failure. The probe ran `redis-cli` inside the Flex node over TLS, with a fresh index for each value: `FT.CREATE probe ON HASH PREFIX 1 probe: SCHEMA s TAG`, and again with the driver's `SEPARATOR "\x1f" CASESENSITIVE`. It wrote one HASH with `HSET probe:1 s <value>`, and read `hash_indexing_failures` from `FT.INFO` half a second later. Both index forms gave the same results:

| Value | Bytes | Does the 4,096-byte cut split a character? | Failures |
|---|---|---|---|
| `w`×4095 + `x` | 4,096 | no cut | 0 |
| `a`×5000 | 5,000 | no (ASCII) | 0 |
| `é`×2048 | 4,096 | no cut | 0 |
| `é`×2047 | 4,094 | no cut | 0 |
| `é`×2100 | 4,200 | no | 0 |
| `w`×4095 + `é` | 4,097 | yes | 1 |
| `w`×4095 + `ü` | 4,097 | yes | 1 |
| `w`×4094 + `€x` | 4,098 | yes | 1 |
| `€`×1400 | 4,200 | yes | 1 |

The driver correctly refuses to publish an index with failures, so no wrong result is returned. Search defects on Flex go to the internal tracker, not to this repository. The drafted ticket is in the requesting session's notes and has not been filed.

### Search on Flex refusals behind (a) expectations

On the Flex fixture, the server returned:
- `FT.PROFILE … AGGREGATE LIMITED QUERY "@s:{ab01*}"`: `SEARCH_FLEX_UNSUPPORTED_QUERY TAG prefix/suffix/infix queries are not supported on Flex indexes`. `TestSQLTagPrefixExpansion` depends on this.
- `FT.DROPINDEX <index> DD`, sent by `TestACLSearchCommandsAndKeys`'s read-only user: `DD is not supported in Redis Flex`. That is a capability refusal, not an ACL denial, and [Flex scope](../../../redis-flex.md) records DD as rejected on the same Software build. The test's Flex branch depends on it.

## Circularity

- `TestACLFlexDetection` passed in runs 2 and 3 and on RAM. It compares the deciding user's detected mode with the management API's `bigstore` and `search_on_bigstore`. `TestACLFlexCapabilityProbe` and `TestACLFlexReadOnlyUser` passed in the same runs.
- `TestFlexAutoDetectOnFlex` and `TestFlexAutoDetectOnRAM` were skipped, because they need `REDIS_FLEX_URI` and `REDIS_SNAPSHOT_URI`. They are not evidence for this run.
- Every refusal skip printed the operation it asserted. None skipped on any other error.

## Default mode on RAM

The RAM run used run 3's binary on the RAM fixture. `adbc.redis.flex=auto` found no Flex database, so every Flex branch was off:
- 1,699 top-level tests passed, 446 were skipped and 1 failed;
- the 884 skips, counting subtests, are exactly run 1's environment-gated skips;
- no test printed a Flex refusal or a `skipFlexPlan` skip.

The failure was a regression in this change. `TestSQLAlterCleanupResumes` closes its first connection on purpose, and the up-front `dropTables` cleanup then ran on that closed connection: `DROP TABLE IF EXISTS it_resume: Invalid State: [redis] the connection is closed`. The extra cleanup is now registered only in Flex mode, where the test ends at the refused ALTER while that connection is still open. Default mode is back to the original code.

After the fix, `go test -count=1 -p 1 -v -run '^(TestSQLAlterCleanupResumes|TestACLHashTools)$' .` passed both tests on the RAM fixture. The fixed test was not rerun on Flex, because that fixture had already been removed. On Flex it runs the same two DROPs on the same open connection as in run 3, where `TestACLHashTools` passed after it.

## Static checks

These ran after the `TestSQLAlterCleanupResumes` fix, and again after the merge with `main` `cab5b315` (#827 merged). Both times:

- `gofmt -l .` printed nothing.
- `go vet ./...` exited 0.
- The unit-only pass, `env -u REDIS_URI go test -count=1 -p 1 ./...`, passed all five packages with tests.
- `git diff --check` printed nothing.

## CI after the merge

#838 merged at `85bfd0a9`, and its checks ran on the merge with `main`. Three jobs failed: `linux-arm64-software-cluster-go-0`, `linux-arm64-software-cluster-snapshots-0` and the summary `linux-arm64-software-cluster`. `main`'s own run at `5984f285` failed `go-0` and `snapshots-0` on both architectures. The cause is not this change:
- `TestSQLFlexTagKeyMirror` (#834) expects `SUM` of a `BIGINT` column as `decimal256(76, 0)`.
- #823 had already made it `NUMERIC(38,0)`, which is Arrow `decimal(38, 0)`.
- Neither commit is in `85bfd0a9`.
- [#843](https://github.com/redis/redis-adbc-driver/pull/843) updated that expectation to `decimal(38, 0)`.

The sandbox couldn't reach the Actions log storage, so the CI logs weren't read here. The local checks below used the same shard plans as CI (`scripts/ci_go_suites.py`), on a fresh dedicated RAM fixture with 3 shards and verified 4x QPF:
- `85bfd0a9`'s tree, snapshot shard 0 of 4, with `REDIS_SNAPSHOT_URI` and `-race`: 242 tests, 220 pass and 22 skip.
- `85bfd0a9`'s tree, ordinary shard 0 of 3: 707 tests, 561 pass and 146 skip.
- `main` `5984f285`, with `-count=3`:
  - `TestSQLFlexTagKeyMirror` failed every time with that type mismatch: `got "Y/utf8|2521/int64|124714/decimal(38, 0)", want "…/decimal256(76, 0)"`.
  - `TestHashDiscover` passed every time, including right after the failing test. It is reported to have failed once in a CI `go-0` job. That wasn't reproduced, and the test isn't changed.

## Follow-ups

- Fix #828, #829, #830 and #831. File the upstream TAG ticket.
- [#839](https://github.com/redis/redis-adbc-driver/issues/839): Flex refusals have no SQLSTATE. `flexUnsupported` uses `errorf`, while the driver's other unsupported-feature errors carry `0A000`.
- [#840](https://github.com/redis/redis-adbc-driver/issues/840): Flex mode sends an expansion `FT.PROFILE` for every `LIKE 'prefix%'`, which Search on Flex always refuses. Also, [Flex scope](../../../redis-flex.md) doesn't document the TAG prefix refusal.
- [#841](https://github.com/redis/redis-adbc-driver/issues/841): a CI job, or a documented procedure, that runs the `REDIS_URI` suite on a Flex database, so that new default-mode plan assertions are caught.
- [#842](https://github.com/redis/redis-adbc-driver/issues/842): Flex paths for tests that reach a refused statement during setup and so lose their later checks. 75 top-level refusal skips fall outside the ALTER, live, materialized-view, rekey and foreign-index files; with their subtests, there are 91. Some of these tests test the refused operation itself, such as constraints, defaults and comments. Others use it only for setup, and each needs a look. For example:
  - `TestSQLNarrowExactScan`, `TestSQLNumericNotEqualIndex`, `TestSQLScalarAggregateScanEquivalent` and `TestSQLScanProjectionBothAPIs`;
  - `TestSharedScanExactResults`, `TestSQLWideHashFetchBothAPIs` and `TestSQLRowValueKeysetBound`;
  - `TestSQLTagLevels` and `TestSQLTagOlderTables`;
  - `TestRetainedSourceCaptureExactLargeIDsAndMissingValues`, `TestSQLRBACSelect` and `TestSnapshotStatisticsPresenceOnlyAndDenial`;
  - `TestSQLNewFeatureSQLStatesAndDependencies`, `TestSQLTempTables`, `TestTimeTZColumns`, `TestRESP3Queries` and `TestSubstraitIntegrationExact`.
- Observations not checked further and not filed:
  - Flex mode's range reader doesn't appear to check index readiness the way the default ranges do (`query.go`). Managed Flex reads use exact directories and don't normally reach it.
  - The test-only `rangeReadinessHook` doesn't see a pipelined FT.INFO.
  - On Flex, `InspectHashes` by a limited check user fails when another managed table's index is unreadable to that user, because the snapshot validation reads FT.INFO for every table. It hasn't been checked whether this is specific to Flex.
  - A comment in `scan_prefetch_integration_test.go` names `TestSnapshotPrefetchUpdateDeleteAfterDiscovery`, which doesn't exist.
