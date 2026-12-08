# Validation

2026-12-07, on `main` `9fd8361d`; see [intent](intent.md) and [spec](spec.md).

## Environment

- **Host:** a dedicated EC2 m7gd.4xlarge (arm64, Ubuntu 24.04, kernel 7.0.0-1021-aws, Docker 29.1.3) in us-west-2, with `/var/lib/containerd` on its NVMe.
- **Server:** Redis Software 8.8.0, Flex v2 (`bigstore_version` 2, `search_on_bigstore`), 1 shard, `noeviction`, 4x QPF active and verified before timing, 6 Search workers, `sched_policy` `mnp`, 32 proxy connections.
- **Client:** the release harness's client container (`benchmarks/olap-release`), 4 CPUs and 8 GiB, in the server's Linux network namespace (TLS to localhost, no published port).
- **Builds:** `main` reports `v0.0.34-main.9fd8361d` and the change `v0.0.34-issue677.1`. The change build's `flex_key_tags.go`, `query.go`, `semijoin.go`, `semijoin_flex_keyed.go`, `rowvalue.go` and `native_join_lookup.go` are identical to this change's.
- **Data:** TPC-H SF 0.1, loaded once as managed tables (`adbc.redis.flex=true`) by the change build. Both builds read the same tables.

Index layout is unchanged: the lineitem index (600,572 documents) has the TAG mirrors `__adbc_ktag_l_orderkey`, `_l_partkey`, `_l_suppkey` and `_l_linenumber` next to the NUMERIC fields, as `main` already creates them. FT.INFO reported 608 MB `total_index_memory_sz_mb`. No load-time or index-memory cost is added here; the mirror's cost is in the [Q3/Q10 record](../flex-q3-q10-tag-key-mirror/validation.md).

The harness's Flex compaction gate passed for each output folder before any query. Every index had `gc_stats.total_cycles` ≥ 1, `supplier` (1,000 documents) by its point-term exemption.

## Literal IN lists

`SELECT COUNT(*), SUM(l_quantity), MIN(l_orderkey), MAX(l_orderkey) FROM lineitem WHERE l_orderkey IN (…)`. The keys are evenly spaced `o_orderkey` values, 3 of them absent (`max+7`, `max+11`, `-5`). Each run is one warm-up, then five timed, fully fetched runs, in the order main, change, change, main. Every run matched DuckDB on the source database.

| keys | rows | main median | change median | ratio |
|---:|---:|---:|---:|---:|
| 100 | 390 | 1.392 s, 1.390 s | 0.136 s, 0.133 s | 10.3× |
| 1,000 | 3,977 | 10.521 s, 10.519 s | 0.743 s, 0.739 s | 14.2× |

1,003 keys and 4,003 keys are over `maxUnionTerms` (1,000). Both builds then scan every row (600,572 processed, 603,015 commands), in about 3.4 s and 4.0 s. So at 1,000 keys, `main`'s NUMERIC union takes about three times as long as the full scan it falls back to just above the limit. The limit is unchanged here.

## TPC-H

Q4, Q7, Q19 and Q21 through the harness: DuckDB first, then Redis ADBC; one warm-up and three timed, fully fetched runs; each result validated against DuckDB (4 of 4 executions `ok` for each query and build). Round 1 ran main before change, round 2 change before main, each in its own output folder.

| query | plan | main median (r1, r2) | change median (r1, r2) | rows |
|---|---|---:|---:|---:|
| Q4 | `select_scan` | 3.699 s, 3.697 s | 3.689 s, 3.676 s | 5 |
| Q7 | `parallel_streaming_star_join` | 0.395 s, 0.394 s | 0.402 s, 0.400 s | 4 |
| Q19 | `lookup_join_order` | 0.257 s, 0.250 s | 0.157 s, 0.155 s | 1 |
| Q21 | `parallel_streaming_star_join` | 3.980 s, 3.977 s | 2.808 s, 2.822 s | 47 |

Warm-up execution diagnostics (round 1):

| query | build | Redis commands | processed rows | round-trip worker-seconds |
|---|---|---:|---:|---:|
| Q4 | main / change | 608,701 / 608,704 | 606,124 | 100.1 / 99.5 |
| Q7 | main / change | 14,918 / 14,917 | 14,386 | 4.9 / 3.6 |
| Q19 | main / change | 1,588 / 1,520 | 1,432 | 0.66 / 0.17 |
| Q21 | main / change | 128,948 / 128,943 | 126,909 | 41.6 / 27.5 |

- **Q19.** Its native join lookups become TAG unions: about the same commands, a quarter of the Search time.
- **Q21.** Its semi-join and anti-join key unions on `l_orderkey` are TAG unions: the same rows and commands, 34% less round-trip time.
- **Q4** reads `lineitem` with a full scan in both builds, so no key union is involved.
- **Q7's** fact key demand already used the mirror before this change.

## Unit and integration checks

- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...` passed (integration tests skip without `REDIS_URI`), as did `gofmt -l` (no output) and `go vet ./...`.
- New unit tests: `TestKeyUnionQueryUsesTagMirror`, `TestKeyTagUnionQueryWideKeysStayTags`, `TestNativeLookupWideKeysUseTagMirror` (`go/flex_key_tags_test.go`).
- The full Go suite on a RAM Software fixture with the OSS Cluster API ([#675's run](../cluster-api-ci-675/validation.md)) includes this change. RAM indexes have no mirror, so it covers only the unchanged NUMERIC paths.
- **Flex key-union integration tests:** these ran on the same host and Flex database after the timings above, from this change's tree (`main` `9fd8361d` plus the uncommitted change). The root package's test binary ran in the server's network namespace, pinned to 4 CPUs (`GOMAXPROCS=4`), with `REDIS_URI` set to the Flex endpoint and `REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed`. Selection: `-run '^(TestSQLFlexTagKeyMirror|TestSQLFlexKeyUnionBatches|TestSQLFlexKeyedSemiJoins|TestSQLFlexStarKeyDemandRangesAndUnfilteredDimensions|TestSQLFlexCorrelatedJoinKeepsDemandLimit|TestSQLSemiJoinParallelProbes|TestSQLFlexSnowflakeSharedCandidates|TestSQLFlexStarSplitsCandidatesOverResultLimit)$' -count=1 -v`. All 8 passed with no skips and exit 0. `TestSQLSemiJoinParallelProbes` took 48.6 s; each of the others took 0.9–3.6 s.

## Flex REDIS_URI suite (2026-12-08, #886)

PR #886's `linux-amd64-software-flex-go` check failed at `fc9a2092` and `2fff0f42`. Its log and results artifact could not be downloaded from the development workstation, so `go/flex-uri-suite.sh` (the script the check runs) was rerun on a dedicated EC2 m6id.4xlarge:
- **Host:** amd64, Ubuntu 24.04.5, kernel 7.0.0-1021-aws, Docker 29.1.3, with the container stores on its NVMe.
- **Fixtures:** two, side by side, each with its own Compose project and ports. Both used `redislabs/redis:latest` `sha256:679d117a…` (built 2026-11-18): Software 8.2.6-58, Redis 8.8.0, Flex v2 with Search on disk, 1 shard, 2048 MiB with 512 MiB in RAM, `noeviction`, 4x QPF active, 6 Search workers.
- **Client:** the test binary ran on the host, reaching each fixture over TLS through its localhost Docker published port.

- **PR head `2fff0f42`:** 1,664 top-level tests passed, 593 were skipped and 3 failed: the known `TestSQLTagLongValues`, `TestHashBatchSoftwareSQLVisibilityAndCorruption` and `TestSQLRowValuePushdown`.
- **`main` `e064b113`** (the `main` that `2fff0f42` merged): 1,662 passed, 592 were skipped and 2 failed: the known failure and `TestHashBatchSoftwareSQLVisibilityAndCorruption`. `TestSQLRowValuePushdown` passed.

The two unexpected failures and their fixes:
- **`TestSQLRowValuePushdown`** pins the pushed Search queries. With this change, Flex matches an IN union of integer keys on the TAG mirror, for example `@__adbc_ktag_k1:{1|3}` instead of `(@k1:[1 1] | @k1:[3 3])`. Its row results and hash-set count already passed. In Flex mode it now expects the mirror form for its three IN unions and the long IN list. Its other expectations, and every non-Flex one, are unchanged.
- **`TestHashBatchSoftwareSQLVisibilityAndCorruption`** came from #879, which merged after the last Flex nightly. It required `FCALL_RO` batch reads, which `hashBatchEligible` never allows in Flex mode. It now skips only that assertion in Flex mode and still runs its visibility and corruption checks there.

**Rerun after the fixes.** The branch, after merging `main` `66c6d7b1` and with both fixes, ran on the PR run's fixture with `-run '^(TestHashBatch.*|TestSQLRowValue.*|TestSQLFlexTagKeyMirror|TestSQLFlexKeyUnionBatches|TestSQLFlexKeyedSemiJoins|TestSQLSemiJoinParallelProbes)$'`. All 21 tests passed, none skipped, exit 0.

The host ran for about 35 minutes (about $0.56 on demand) and was terminated, and its security group deleted, after the results were copied.

## Not run

- The full Flex `REDIS_URI` suite on the final tree (`main` `66c6d7b1` merged, both fixes). #886's Flex check runs it.
- SF1, more than one shard, and RAM.
- Keys beyond ±2^53 against a live server. Only unit tests cover them.
