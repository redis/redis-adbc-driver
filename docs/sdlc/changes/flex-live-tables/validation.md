# Validation

2026-12-09 (US Pacific; 2026-12-10 06:40Z–07:01Z for the final runs), on `main` `5349bccc` plus this change, uncommitted at the time of the runs. See [intent](intent.md), [spec](spec.md) and [plan](plan.md).

## Local (macOS, no Redis)

| Check | Result |
|---|---|
| `env -u REDIS_URI -u REDIS_SNAPSHOT_URI -u REDIS_FLEX_URI go test -count=1 -p 1 ./...` in `go/` | exit 0, 5 packages `ok`; integration tests skip without Redis |
| `gofmt -l .` | no files |
| `go vet ./...` | clean |
| `go run ./internal/cmd/genfunctions -check` | clean (no Redis Function was added) |
| Relative links and heading anchors in the changed Markdown | all resolve (a local script). The docs site build and `scripts/check_docs.py` were not run. |

## Hosts and fixtures

- **Client.** macOS 26.7.3 with Docker Desktop. Tests reached each database through its Docker published port on 127.0.0.1, not from the server's Linux network namespace. No timing is claimed.
- **Flex.** `flex-setup.sh`, Compose project `adbc-liveflex`: image `redislabs/redis:latest`, Software 8.2.6-58, Redis 8.8.0, `bigstore_version` 2 with `search_on_bigstore`, one shard, 2048 MiB with 512 MiB in RAM. `flex-uri-suite.sh` checked active 4x QPF (6 Search workers, `mnp` routing, 32 connections) through the management API before each run.
- **RAM.** `software-setup.sh`, Compose project `adbc-liveram`: Software 8.2.6-58, Redis 8.8.0, three primary shards behind one proxy endpoint (not Cluster API), Search. Setup required effective 4x QPF and noeviction. The management API reported both again after the final runs.

## Results (final code)

| Run | Result |
|---|---|
| Flex: `GO_TEST_RUN='Live' ./flex-uri-suite.sh build/flex-uri-live` (`REDIS_URI` on Flex) | package pass, 21.7 s: 62 passed, 30 skipped, 0 failed (117 / 56 / 0 with subtests); no leaf failures, none known |
| Flex: `go test -count=1 -p 1 -run 'Live\|^TestFlexAutoDetectOnFlex$\|^TestPackageAPICallerStopAtEveryCommand$\|^TestStatementTimeoutApplicationOwnedModes$' -v .` with `REDIS_SNAPSHOT_URI` on Flex and `REDIS_SNAPSHOT_FLEX=true` | `ok`, 48.7 s: 53 passed, 42 skipped |
| Flex: `GO_TEST_RUN='Unmanaged\|Adopt\|Flex\|KeyRow' ./flex-uri-suite.sh build/flex-uri-unmanaged` | package pass, 160.6 s: 199 passed, 101 skipped, 0 failed (433 / 240 / 0); no leaf failures |
| RAM: `go test -count=1 -p 1 -run Live -v .` with `REDIS_URI` | `ok`, 10.4 s: 62 passed, 30 skipped |
| RAM: the Flex snapshot selection, with `REDIS_SNAPSHOT_URI` on RAM | `ok`, 30.5 s: 52 passed, 43 skipped |
| RAM: `go test -count=1 -p 1 -run 'Unmanaged\|Adopt\|KeyRow' -v .` with `REDIS_URI` | `ok`, 12.3 s: 94 passed, 74 skipped |

Coverage of the live selections:
- The URI runs skip the tests that need `REDIS_SNAPSHOT_URI`, and the snapshot runs skip the `REDIS_URI` tests. Of the 95 top-level tests in the two Flex live runs, 92 passed in one of them.
- The three that passed in neither:
  - `TestFlexLiveSearchCap`, which needs `REDIS_FLEX_EXPECT_SEARCH_CAP` and covers managed tables;
  - `TestLiveHashPartitionProcessHelper`, the child process of `TestLiveHashPartitionIndependentProcesses`, which passed;
  - the opt-in `TestLiveHashPartitionProfile`.
- RAM matches, with `TestFlexAutoDetectOnFlex` also skipped.

In the Flex runs:
- `TestLiveFlexMode` passed and logged `Search on Flex INKEYS misses the 9 MiB HASH (#796)`. On RAM it passed with no miss.
- These passed in Flex mode: the MERGE tests, TRUNCATE, evolution (`TestLiveEvolution*`, `TestLiveSchemaEvolution`), live schemas (`TestLiveSchema*`), creation claims, Arrow append, creation and replacement (`TestLiveArrow*`, `TestSnapshotLiveArrow*`), and `live_hash` partitions (`TestLiveHashPartition*`, `TestSnapshotLivePartition*`).
- `TestSharedSnapshotDiscoveryWithLiveTables` ran in full rather than skipping at a refusal: the bound view listed no live table and refused describing and reading them.
- `TestFlexSourceInsertHashLimit` passed: unmanaged INSERT still refuses a row that reaches 8 MiB.

## Findings

- **Search on Flex FT.CREATE.** A probe on an empty prefix returned `SEARCH_FLEX_UNSUPPORTED_FT_CREATE_ARGUMENT Unsupported argument for Flex index: PAYLOAD_FIELD` and created no index. SORTABLE returned `Disk index does not support SORTABLE fields`, and FT.ALTER `FT.ALTER is not supported in Redis Flex`. LANGUAGE_FIELD, SCORE_FIELD, plain NUMERIC and TAG, and multi-key INKEYS were accepted.
- **INKEYS misses.** I disabled the miss handling in `liveCandidates` temporarily. On Flex, `WHERE age >= 90` and `WHERE name = 'Big'` then returned no rows for the 9 MiB HASH. With the handling restored, both return it.
- **DUMP bytes.** On Flex, a key's DUMP bytes changed when a disk index over it was created or dropped, with no write to the HASH. The live tests that compared DUMP bytes failed on Flex; they now compare `sourceImage`.
- **Defects the Flex runs found, fixed before the final runs:**
  - Live INSERT failed with the default-mode plain-index refusal: `liveExecutionStore` dropped the Flex flag.
  - Live Arrow replacement built a default-mode index, which Search on Flex refused (PAYLOAD_FIELD, SORTABLE).
  - A 25 MiB live SQL INSERT was sent with no size check, and a 9 MiB live Arrow append was refused with the unmanaged 8 MiB error. Both cases are in `TestLiveFlexMode`. The SQL case failed before its fix; the Arrow case, which runs after it, failed with only its own fix reverted.
  - One test built a bare store without the Flex flag.
- **Test-only fixes from the runs:**
  - The detection test's prefix had no HASHes to register.
  - The matview step ran on Flex, which refuses matviews.
  - The Flex snapshot command guard refused live FT.CREATE without SKIPINITIALSCAN.

## Not covered

- Multi-shard Flex databases, Redis Cloud Flex and the OSS Cluster API fixture.
- `make validate`, the Python release-gate tests and downstream connectors.
- Cost: the per-key size check for INKEYS misses in Flex mode and its effect on filtered live reads were not measured.
- The shard's disk-index cap: each live table adds a disk index, and no run approached the cap.
