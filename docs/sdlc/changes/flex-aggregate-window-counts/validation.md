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
- **Q3 now finishes under the deadline too, and Q10 is faster.** With the
  windows in the join readers as well, Q3 validated with medians of 49.09 and
  49.60 s, where main's warm-ups timed out twice. Q10's medians went from
  47.50 and 47.21 s to 41.68 and 41.47 s. lineitem's discarded complete fetch
  (12.9–13.0 s in Q3, 6.2–6.3 s in Q10) is gone; the same rows are read with
  about the same number of commands. Q1 kept its time (42.18 s median).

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
| join readers | `89302456…` | v0.0.32-138-gc06d37a7 | windows in the aggregate and the join readers |
| merged | `5755479b…` | v0.0.32-174-g7a6df8d3 | join readers merged with main `ad721b72` |

The windows build ran the aggregate change alone, with the first draft's 3/4
small-set margin. The join-reader build runs this branch's final driver code:
only tests and docs changed after it (`91df8cc0`).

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

## Join readers (Q3 and Q10)

**Diagnosis.** The shard's slowlog during main's diagnostics runs (Set 5)
shows each parallel reader's complete fetch (`FT.SEARCH … NOCONTENT LIMIT 0
<budget>`):

| Query | Table | Budget (rows) | Time | Outcome |
|---|---|---:|---:|---|
| Q3 | lineitem | 1,000,000 | 12.89 / 12.98 s | over the budget, discarded |
| Q3 | orders | 750,000 | 3.00 / 2.96 s | fits, read |
| Q3 | customer | 524,288 | 0.10 s | fits, read |
| Q10 | lineitem | 1,000,000 | 6.26 / 6.22 s | over the budget, discarded |
| Q10 | orders | 750,000 | 0.26 s | fits, read |
| Q10 | customer | 524,288 | 0.52 s | fits, read |

With `redis-cli`, one 65,536-row-ID window of lineitem's filter took 0.27 s
(Q3) and 0.20 s (Q10).

**Set 5: diagnostics** (QPF 19:24:55Z before; the check after Set 6, at
19:55:09Z, passed too). One statement per fresh client with a 300 s deadline
and the execution diagnostics file, fully fetched. Every run planned
`parallel_streaming_star_join` and returned Q3's 10 or Q10's 20 rows:

| Run | Query | Build | Time | Rows read | Commands | Windows counted | Refusals proven |
|---|---|---|---:|---:|---:|---:|---:|
| 1 | Q3 | main | 61.43 s | 6,758,662 | 6,816,195 | — | — |
| 2 | Q3 | join readers | 48.96 s | 6,758,662 | 6,816,253 | 35 | 1 |
| 3 | Q3 | join readers | 49.69 s | 6,758,662 | 6,816,253 | 35 | 1 |
| 4 | Q3 | main | 61.62 s | 6,758,662 | 6,816,198 | — | — |
| 1 | Q10 | main | 47.51 s | 6,208,309 | 6,258,298 | — | — |
| 2 | Q10 | join readers | 42.90 s | 6,208,309 | 6,258,383 | 68 | 1 |
| 3 | Q10 | join readers | 41.55 s | 6,208,309 | 6,258,386 | 68 | 1 |
| 4 | Q10 | main | 47.51 s | 6,208,309 | 6,258,298 | — | — |

- **The discarded fetch is gone.** In the join-reader runs, the slowlog has
  no complete fetch for lineitem: its refusal was proven in windows of about
  0.1–0.2 s, 6 at a time.
- **A set that fits pays a little.** orders fits its budget in both queries,
  so its windows are spent before the same exact fetch. They stop once the
  first wave's estimate fits, and the windows already running finish
  uncounted, so 11–12 windows ran: 0.15–0.61 s each in Q3 (orders is 97% of
  its budget there), 0.05–0.10 s each in Q10.

**Set 6: harness** (the same QPF checks). The harness's single-query
protocol, as for Q1, in the order listed:

| Run | Query | Build | Warm-up | Timed runs | Median |
|---|---|---|---:|---|---:|
| 1 | Q10 | main | 47.93 s | 47.60 / 47.50 / 47.50 | 47.50 |
| 2 | Q10 | join readers | 41.95 s | 41.56 / 41.69 / 41.68 | **41.68** |
| 3 | Q10 | join readers | 41.45 s | 41.47 / 41.42 / 41.48 | **41.47** |
| 4 | Q10 | main | 47.13 s | 47.23 / 47.21 / 46.98 | 47.21 |
| 5 | Q3 | main | timeout, 6,635,207 rows | | |
| 6 | Q3 | join readers | 49.03 s | 49.24 / 49.09 / 48.97 | **49.09** |
| 7 | Q3 | join readers | 49.26 s | 49.85 / 49.25 / 49.60 | **49.60** |
| 8 | Q3 | main | timeout, 6,544,071 rows | | |
| 9 | Q1 | join readers | 41.89 s | 42.18 / 42.16 / 42.27 | 42.18 |

The host's harness is main's, without this change's diagnostics allowlist, so
these records omit the window fields; Set 5 reports them.

**Set 7: the merge with main** (QPF 20:02:46Z / 20:11:48Z). #819 merged with
the aggregate change alone, and main had moved the join reader into
`flexReaderPlanOn` for the snowflake fact prefetch. One harness run each of
the merged build, which validated: Q3 49.43 s warm-up and a 50.15 s median
(50.00 / 50.95 / 50.15), Q10 42.12 s and 41.95 s, Q1 42.07 s and 41.96 s.
It was not alternated with a build of the new main.

## Checks

- **Unit-only pass:** `cd go && env -u REDIS_URI -u REDIS_SNAPSHOT_URI go
  test -count=1 -p 1 ./...` passed.
- **Race:** `go test -count=1 -race -run 'TestFlexWindow|TestFlexScanBudget'
  .` passed.
- **Harness:** `python3 -m unittest discover -s benchmarks/olap-release -p
  'test_*.py'` passed (124 tests, 1 skipped).
- **`gofmt -l`** clean, **`go vet ./...`** clean, **`go run
  ./internal/cmd/genfunctions -check`** passed (no function changed).
- **Focused integration test** on a disposable local Redis Software 8.8.0
  fixture (3 shards, `make redis-up` with a dedicated Compose project and
  ports, macOS Docker published port): `TestSQLFlexPartitionedAggregateCandidates`,
  `TestSQLFlexSnowflakeSharedCandidates`,
  `TestSQLFlexStarSplitsCandidatesOverResultLimit` and the diagnostics tests
  passed. The tables force Flex mode on a RAM database and compare results
  with RAM's or the eager join's.
- **Ordinary suite** on the same fixture: `software-setup.sh --exec env -u
  REDIS_SNAPSHOT_URI go test -count=1 -p 1 -v -timeout 75m ./...` passed:
  3,789 passes, 0 failures and 877 skips (tests and subtests) for the
  aggregate change, 3,791 passes, 0 failures and 877 skips at `91df8cc0`,
  and 3,809 passes, 0 failures and 884 skips after the merge with main
  (`7a6df8d3`). The 7 new skips are snapshot suites main added.
- **After the merge,** the unit-only pass, `go vet`, `gofmt`,
  `genfunctions -check`, the harness tests (125, 1 skipped) and the focused
  Flex tests, with `TestSQLFlexSnowflakeFactPrefetch` and
  `TestFactPrefetch*`, passed again. The skips are
  the suites this run does not own: snapshot suites without
  `REDIS_SNAPSHOT_URI` (297 messages), the cluster snapshot suites, Flex
  database tests without `REDIS_FLEX_URI`, and the acceptance profile.
- **Mutation:** windows that overlap by 200 row IDs fail
  `TestFlexWindowQueriesHoldEveryRowIDOnce`,
  `TestFlexWindowsNeverRefuseASetWithinBudget` and
  `TestFlexWindowsSumEachSourceSeparately`. Skipping the windows in
  `flexReaderPlan` fails `TestSQLFlexSnowflakeSharedCandidates` (0 window
  refusals). The first draft's 3/4 margin fails
  `TestFlexWindowsStopJustUnderTheBudget` (all 100 windows counted).
- **The test's first form was wrong.** Its Q1-shaped query used MIN/MAX of a
  DECIMAL column, which the partitioned aggregate does not take, so it ran
  the serial aggregate and failed. It now uses Q1's own aggregates (decimal
  SUM/AVG, COUNT(*)).
- **So was the join test's.** Its broad query kept the orders filter, whose
  keys became a key-demand union for lineitem; windows skip unions, so the
  fetch ran. The broad case now has no orders filter.

## Limits

- **Warm only.** Every run here read lineitem mostly from the RAM tier after
  repeated reads. A cold read from flash is far slower
  ([2026-11-25](../flex-q1-partials/validation.md): about 15–28k rows/s).
- **One host, one route.** Times are this host's, on the Linux namespace
  route. Queries other than Q1, Q3 and Q10 were not timed.
- **The join order's counts are unchanged.** `countMatches` and serial
  candidate scans still count filters whole; the Q3/Q10 slowlog showed no
  slow command of theirs. Key unions (Q5, Q9's shapes) never use windows.
- **No Flex-database suite.** The tests that need `REDIS_FLEX_URI` or a Flex
  `REDIS_SNAPSHOT_URI` were not run: they would need a test database on the
  fleet's Flex cluster, and another query host's shard had just hung creating
  an index (an upstream problem, reported separately). The window counts ran
  on real Flex Search in every windows run above, with results validated
  against DuckDB; the integration test forces Flex mode on Redis Software.
