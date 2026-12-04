# Validation

2026-12-04; branch from main `17573a06`. See [intent](intent.md),
[spec](spec.md), [plan](plan.md).

**Result.**
- **TPC-H SF1 Q1 on Flex now finishes under the 60 s deadline.** With the
  windowed count it validated against DuckDB in all four warm-up + 3 timed
  runs, with medians of 41.2–44.2 s. Main timed out in all seven runs, after
  reading 2.5–5.9M of lineitem's 6,001,215 rows.
- **The row-batch read made Q1 slower.** With the windows, it took a 49.2 s
  median at steady state against 41.2 s without it, although it sent 117,469
  commands instead of 6,024,906. It is not included.
- **The count's cost is gone.** Under a 120 s deadline, main took 61.2 s
  (twice) and the windows 41.0 s (twice), reading the same 6,001,215 rows with
  the same number of commands. The windows proved the refusal after 16 of
  lineitem's 92 windows.
- **The bound that remains** is the single shard's main thread reading each
  row, at about 150,000 rows/s when lineitem is warm.

## Environment

- **Host:** one EC2 query host of the TPC-H SF1 Flex fleet (`tpch-q1`).
  Redis Software 8.8.0 Flex (bigstore v2, Search on disk), 1 shard, 64 GiB
  with an 8 GiB RAM tier, `noeviction`, TLS, AOF every second. Active 4x QPF
  (6 Search workers, `mnp`, 32 connections), checked with the management API
  before and after every set.
- **Route:** a Linux client container (4 CPU / 8 GiB) in the server's network
  namespace, no published port.
- **Data:** TPC-H SF1 (8,661,245 rows) loaded with the harness at main
  `42ef6b47` as managed tables, `adbc.redis.flex=auto` (Flex mode). The
  harness compaction gate passed before timing.
- **Disclosure: the lineitem rewrite.** On this host, after `lineitem`'s index
  stayed uncompacted past its first disk GC cycle, the fleet's coordinator
  rewrote one field (`l_orderkey`) of its 20,000 lowest-row-ID rows with their
  own bytes, approved by the user
  ([#809](https://github.com/redis/redis-adbc-driver/issues/809)). Every row
  read back unchanged. That rewrite is outside the harness protocol.
- **Protocol:** the harness's single-query run (`run.py --query 1
  --reuse-loaded`): one warm-up and three timed runs under the 60 s
  statement deadline, each fully fetched and validated against DuckDB. A
  timed-out warm-up ends the run with a record.

| Build | Library SHA-256 | Version | Code |
|---|---|---|---|
| main | `d320e095…` | v0.0.32-132-g42ef6b47 | main (docs-only behind `17573a06`) |
| windows | `a893e5ac…` | v0.0.32-136-g0b4f7e02 | `17573a06` + this change |
| both | `a87c5285…` | v0.0.32-137-g5fc688b3 | windows + the row-batch read |
| rowbatch | `d49b0bf9…` | v0.0.32-136-gfad64cff | `17573a06` + the row-batch read |

The windows build's driver code is this branch's; only the integration test's
query changed after it was built.

## Diagnosis

- **`redis-cli` counts** (`FT.SEARCH … LIMIT 0 0` on lineitem's index):

  | Query | Matches | Time |
  |---|---:|---:|
  | Q1's `@l_shipdate:[-inf 10471]` | 5,916,591 | 21.46 s |
  | its complement `@l_shipdate:[(10471 +inf]` | 84,624 | 0.59 s |
  | Q1's filter in one 65,536-row-ID window | (window) | 0.33 s |
  | Q1's filter in one 4,096-row-ID window | (window) | 0.14 s |

- **Instrumented runs** (main and rowbatch, QPF checked at 17:24:07Z and
  17:26:30Z; `pidstat -t`, `iostat`, `mpstat`, the client cgroup and the
  management API's statistics): one Search worker thread at 100% for about
  20 s before any row was read, then the shard's main thread at 100% while
  rows were read. NVMe reads waited at most 0.2 ms; the client used about 3.3
  of its 4 CPUs and was not throttled. Main read 4,098,304 rows and rowbatch
  4,537,856 before the deadline.

## Timings

Runs in each set are listed in the order they ran. "Timeout" is a warm-up
that hit the 60 s deadline, with the rows the aggregate had read by then.

**Set 1** (QPF 17:19:05Z / 17:23:11Z): main, rowbatch, rowbatch, main. All
timed out, at 2,546,688 / 3,299,840 / 3,916,032 / 3,726,336 rows, with
2,563,773 / 64,768 / 76,856 / 3,748,044 commands. RAM-tier objects rose from
6.95M to 8.07M during the set: repeated reads move rows into the RAM tier, so
later runs read more.

**Set 2** (QPF 17:44:19Z / 17:56:32Z):

| Run | Build | Warm-up | Timed runs | Median | Commands (warm-up) |
|---|---|---:|---|---:|---:|
| 1 | main | timeout, 4,761,856 rows | | | 4,786,094 |
| 2 | both | timeout, 5,798,463 rows | | | 113,613 |
| 3 | windows | 57.76 s | 41.83 / 41.51 / 41.57 | **41.57** | 6,024,918 |
| 4 | windows | 41.23 s | 41.21 / 41.54 / 40.92 | **41.21** | 6,024,906 |
| 5 | both | 49.31 s | 49.14 / 49.19 / 49.35 | 49.19 | 117,469 |
| 6 | main | timeout, 5,870,655 rows | | | 5,895,889 |

Runs 4–6 had the same RAM/flash object counts (7,791,652 / 6,849,357): the
tier was steady.

**Set 3** (QPF 17:59:20Z / 18:07:05Z):

| Run | Build | Warm-up | Timed runs | Median |
|---|---|---:|---|---:|
| 1 | main | timeout, 5,860,159 rows | | |
| 2 | windows | 41.37 s | 41.17 / 41.20 / 41.00 | **41.17** |
| 3 | windows | 41.02 s | 44.13 / 44.35 / 44.18 | **44.18** |
| 4 | main | timeout, 5,386,047 rows | | |

**Set 4: diagnostics** (QPF 18:08:01Z / 18:11:27Z). One statement per fresh
client in the same container, with a 120 s deadline and the driver's
execution diagnostics file, fully fetched (4 groups):

| Run | Build | Time | Rows read | Commands | Windows counted | Proven over budget |
|---|---|---:|---:|---:|---:|---|
| 1 | main | 61.17 s | 6,001,215 | 6,024,893 | — | — |
| 2 | windows | 40.99 s | 6,001,215 | 6,024,909 | 16 | yes |
| 3 | windows | 41.03 s | 6,001,215 | 6,024,906 | 16 | yes |
| 4 | main | 61.16 s | 6,001,215 | 6,024,893 | — | — |

Both builds report `partitioned_exact` with `complete_flex_candidates` false:
the same exact-directory read, with or without the complete count.

## Checks

- **Unit-only pass:** `cd go && env -u REDIS_URI -u REDIS_SNAPSHOT_URI go
  test -count=1 -p 1 ./...` passed.
- **Race:** `go test -count=1 -race -run TestFlexWindow .` passed.
- **`gofmt -l`** clean, **`go vet ./...`** clean, **`go run
  ./internal/cmd/genfunctions -check`** passed (no function changed).
- **Focused integration test** on a disposable local Redis Software 8.8.0
  fixture (3 shards, `make redis-up` with a dedicated Compose project and
  ports, macOS Docker published port): `TestSQLFlexPartitionedAggregateCandidates`
  passed. The table forces Flex mode on a RAM database and compares results
  with RAM's.
- **Ordinary suite** on the same fixture: `software-setup.sh --exec env -u
  REDIS_SNAPSHOT_URI go test -count=1 -p 1 -v -timeout 75m ./...` passed:
  3,789 passes, 0 failures and 877 skips (tests and subtests). The skips are
  the suites this run does not own: snapshot suites without
  `REDIS_SNAPSHOT_URI` (297 messages), the cluster snapshot suites, Flex
  database tests without `REDIS_FLEX_URI`, and the acceptance profile.
- **Mutation:** windows that overlap by 200 row IDs fail
  `TestFlexWindowQueriesHoldEveryRowIDOnce`,
  `TestFlexWindowsNeverRefuseASetWithinBudget` and
  `TestFlexWindowsSumEachSourceSeparately`.
- **The test's first form was wrong.** Its Q1-shaped query used MIN/MAX of a
  DECIMAL column, which the partitioned aggregate does not take, so it ran
  the serial aggregate and failed. It now uses Q1's own aggregates (decimal
  SUM/AVG, COUNT(*)).

## Limits

- **Warm only.** Every run here read lineitem mostly from the RAM tier after
  repeated reads. A cold read from flash is far slower
  ([2026-11-25](../flex-q1-partials/validation.md): about 15–28k rows/s).
- **One host, one route.** Times are this host's, on the Linux namespace
  route. Other queries were not timed.
- **Joins are unchanged.** Join readers still count broad filters whole.
- **No Flex-database suite.** The tests that need `REDIS_FLEX_URI` or a Flex
  `REDIS_SNAPSHOT_URI` were not run: they would need a test database on the
  fleet's Flex cluster, and another query host's shard had just hung creating
  an index (an upstream problem, reported separately). The window counts ran
  on real Flex Search in every windows run above, with results validated
  against DuckDB; the integration test forces Flex mode on Redis Software.
