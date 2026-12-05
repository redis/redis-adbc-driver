# Validation

2026-12-04 (UTC). Base: main `17573a06`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **Q4 on Software Flex** now meets the 60 s deadline on #636's EC2 profile. In ABBA order with the harness:
  - **This change:** both runs validated, with medians of 38.75 s and 38.19 s (warm-ups 39.32 s and 38.50 s).
  - **Main:** both runs timed out in the warm-up, at 5.4–5.5M of 6.06M rows.
- **Q18** validated in all four harness runs, with main and with this change alike, at medians of 44.90–45.89 s, because lineitem was warm in the RAM tier. Cold, main took 150.7–175.3 s. This change does not alter Q18's read. See [the Q18 finding](#q18-finding).
- **Regression window:** no commit between `7c83c486` and `208a7c63` changes the reads Q4 and Q18 use (see [below](#the-7c83c486208a7c63-window)).

## Unit and integration tests

- **No Redis:** `TestWorkerBudgetTryAcquire` passes. The first version of the test released a worker before the second request queued, so it never exercised the queued case; it now frees a worker while a request is queued.
- **Unit-only suite:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` passes. `gofmt -l` and `go vet ./...` report nothing.
- **Flex integration:** a disposable database, `adbc-q4q18-test`, was created on the benchmark host's cluster for these runs and deleted afterwards:
  - Redis Software 8.8.0, Flex v2 with Search on disk, 1 shard, 1 GiB with 256 MiB in RAM, `noeviction`, TLS.
  - Active 4x QPF, 6 Search workers, `mnp` and 32 connections, verified through the management API before the runs.
  - Run from a Linux test binary in the server's network namespace.

  The selection was `-run 'TestFlexParallelWholeRead|TestVisitSelectRows|TestSemiJoin|TestSQLSemiJoin|TestWorkerBudget'`, with test binaries built from main and from this change:
  - `TestFlexParallelWholeRead` passes, along with every `TestWorkerBudget` test.
  - Seven semi-join tests fail identically with main and with this change: `TestVisitSelectRowsStreamsPlainScans`, `TestSemiJoinSiblingsShareOneScan`, `TestSQLSemiJoins`, `TestSQLSemiJoinWholeBuildByCost`, `TestSQLSemiJoinResiduals`, `TestSQLSemiJoinParallelProbes` and `TestSQLSemiJoinJoinedBodies`.

    They are RAM-mode tests. On a Flex database, `adbc.redis.flex=auto` selects Flex mode, which builds semi-joins whole and reads exact directories, so their RAM expectations do not hold there. This change does not touch RAM mode (`flexSnapshotTable` is false there).
- **RAM integration:** a second disposable database, `adbc-q4q18-ram`, was created on the same cluster and deleted afterwards:
  - Redis Software 8.8.0 RAM with Search, 1 shard, 1 GiB, `noeviction`, TLS.
  - Active 4x QPF, 6 Search workers, `mnp` and 32 connections, verified through the management API.

  The selection was `-run 'SemiJoin|TestSQLSubquer|TestSQLScalarSubquery|TestSQLInSubquery|TestSQLGroupedSubquery|Exists|Correlat|TestVisitSelectRows|TestWorkerBudget|TestFlexParallelWholeRead|TestSemiKey'`, run with this change:
  - 31 tests pass, with none failing and none skipped.
  - The seven tests above pass here, including `TestVisitSelectRowsStreamsPlainScans`'s `flex` subtest.
  - `TestFlexParallelWholeRead` and `TestSQLFlexSemiJoinBuildsInnerOnce` pass in forced Flex mode (`adbc.redis.flex=true`).

## Deployment

- **Server:** Redis Software 8.8.0 Flex (bigstore v2, Search on disk) on #636's profile:
  - 1 shard, 8 GiB RAM tier of 64 GiB, `noeviction`, TLS, AOF every second.
  - Search on Flex with disk settings 8% / 2% / 3 MiB.
  - Active 4x QPF (6 Search workers, `mnp`, 32 connections), verified through the management API before and after every set below.
  - This database held only TPC-H SF1. No unchanged-row rewrite was applied on this host.
- **Host:** an EC2 `m7gd.4xlarge` like the [EC2 SF1 hosts](../ec2-flex-suites/validation.md#sf1): 16 vCPUs (Graviton3, Neoverse-V1), 61 GiB reported memory, Ubuntu 24.04.5 LTS (kernel `7.0.0-1018-aws`), Docker 29.1.3. Docker and the Flex flash path were on the NVMe instance store (ext4, `noatime`); the server container had a 20 GiB limit. Nothing else ran on the host during timing.
- **Client:** `adbc-olap-release-client:20261123`, a 4-CPU / 8 GiB Linux container in the server's network namespace (TLS to localhost, no published port, no macOS host), with DuckDB 2.0.1.
  - Each run used a fresh client.
  - Driver options: `adbc.redis.flex` at its default, `auto`, which chose Flex mode, with Flex's default worker budget of 32.
- **Libraries,** built natively on the host (Linux ARM64, cgo) with `make build`, keeping the version linker flag. SHA-256 prefixes:
  - main: `d320e095…`, built at `42ef6b47`, whose `go/` tree is identical to `17573a06`'s;
  - this change `e281868e`: `a2d489cd…`;
  - main `17573a06` with the separate batched row reads (a rebase of parked commit `0dd658a8`, `4d1fa966`): `1932526c…`.
  - TPC-H SF1 was loaded with main's library.

## Q4

### Harness runs (ABBA)

Each run used the harness's focused protocol in a fresh folder (position 1, nothing before it).
- **Setup.** Each run began with its own setup (`--reuse-loaded --load-only`). The setup exports the unmodified SQL, re-counts all eight tables against DuckDB, and records the passed compaction gate.
- **Query.** The gate is rechecked, then one warm-up and three timed runs follow, under the 60 s statement deadline. Each result is fully fetched and validated against DuckDB in a separate process.
- **Checks.** Active 4x QPF was verified at 18:14:58Z and 18:34:34Z. There were no client OOM kills.
- **Warming run.** One profiling run of Q18 with main (p3, [below](#q18-finding)) preceded the set, after the shard restart described [below](#upstream-a-shard-hang-in-ftcreate).

| Order | Library | Result | Warm-up | Timed runs | Median | Warm-up diagnostics |
|---|---|---|---:|---|---:|---|
| 1 | main | timeout in the warm-up | 60.00 s | – | – | grant 0; 5,470,720 rows, 5,492,380 commands |
| 2 | this change | validated | 39.32 s | 38.77 / 38.75 / 38.51 s | 38.75 s | grant 32; 6,058,433 rows, 6,082,752 commands |
| 3 | this change | validated | 38.50 s | 38.40 / 38.19 / 38.15 s | 38.19 s | grant 32; 6,058,433 rows, 6,082,746 commands |
| 4 | main | timeout in the warm-up | 60.00 s | – | – | grant 0; 5,427,968 rows, 5,449,206 commands |

- **Main's second timeout** was reported at the pin validation ("failed to validate statement snapshot: context deadline exceeded"), which is only where the deadline expired, as in #639.
- **DuckDB:** its median was 0.020 s in every run.
- **Both builds:** the parallel build reads the same rows with the same number of commands as the serial build, which never finishes them in time.

### Profiling runs

Not harness records: single runs with a 300 s deadline, fully fetched and compared with DuckDB as row multisets. Per-thread CPU was sampled every 2 s.

| Run | Library | Time | Worker grant | Redis commands | Round-trip worker-seconds | Shard main thread | Result |
|---|---|---:|---:|---:|---:|---:|---|
| p1-2 | main | 79.67 s | 0 | 6,082,263 | 64.3 | 0.65 cores | equal to DuckDB |
| p1-3 | this change | 37.95 s | 32 | 6,082,749 | 1,128.2 | 0.98 cores | equal to DuckDB |
| p1-5 | batched row reads | 71.55 s | 0 | 118,494 | 55.5 | 0.59 cores | equal to DuckDB |

These ran in this order, after a first, cold Q18 run (p1-1) and with p1-4 (batched Q18) between p1-3 and p1-5, so lineitem was warm for all three.

- **Both libraries do the same read:** 6,058,433 lineitem rows processed and 3,845,819 matched. The command counts match to within 0.01%.
- **Main** waits for one reply at a time: 64.3 s of round trips in 79.7 s, with the shard's main thread busy 65% of the time.
- **This change** reads 32 ranges at a time. The shard's main thread, at 0.98 of a core, then becomes the limit, as for Q18.
- **Batched row reads** cut commands 51× on the serial build, but saved only 10%. The serial build still waits for the shard's per-row work one request at a time: 55.5 s of round trips in 71.6 s.

## Q18 finding

Q18's inner `GROUP BY l_orderkey HAVING sum(l_quantity) > 300` reads all of lineitem through the partitioned exact aggregate: 6,151,671 rows over 32 workers, with one row read per row. This change does not alter that path.

Profiling runs, as for Q4:

| Run | Library | lineitem in the RAM tier | Time | Redis commands | Shard main thread | Client |
|---|---|---|---:|---:|---:|---:|
| p1-1 | main | cold (first query after load) | 175.32 s | 6,154,606 | 0.94 cores (max 1.00); 3.10 cores for the whole shard process | 0.52 cores |
| p2-1 | main | warm | 39.85 s | 6,154,609 | 0.89 cores (max 1.00) | 1.80 cores |
| p2-2 | batched row reads | warm | 41.76 s | 101,983 | 0.90 cores (max 1.01) | 1.61 cores |
| p3-1 | main | cold (first query after the shard restart) | 150.74 s | 6,154,609 | 0.94 cores (max 0.98); 3.01 cores for the whole shard process | 0.65 cores |

All four produced the result equal to DuckDB's.

Harness runs, in ABBA order after the Q4 set above (the same protocol and checks):

| Order | Library | Result | Warm-up | Timed runs | Median |
|---|---|---|---:|---|---:|
| 5 | main | validated | 45.34 s | 45.49 / 45.52 / 45.31 s | 45.49 s |
| 6 | this change | validated | 45.45 s | 46.12 / 45.85 / 45.89 s | 45.89 s |
| 7 | this change | validated | 46.18 s | 45.45 / 45.49 / 45.22 s | 45.45 s |
| 8 | main | validated | 44.94 s | 44.76 / 44.90 / 44.99 s | 44.90 s |

Each warm-up had grant 32 and read 6,151,671 rows with 6,154,606–6,154,609 commands. The DuckDB medians were 0.055–0.058 s.

- **What dominates:** the shard's single main thread, at 0.89–0.90 of a core throughout the read. The 32 client workers, the proxy (0.24–0.28 cores) and the client process are not the limit.
- **Cache state:** per-row cost depends on whether lineitem is in the RAM tier: about 6.5 µs per row warm and 28 µs cold. Cold, the shard process used 3.10 cores, its other threads reading from flash, while the main thread stayed near one core.
- **Batched row reads:** they remove 98% of the commands but none of the main-thread time, so the per-row data access is the cost, not command dispatch. They are not the lever for Q18 on this profile.
- **Under the deadline:** with lineitem warm, main's Q18 is already under 60 s: about 45 s in the harness, where its warm-up passes too.
  - The 681dcd68 EC2 pass ran Q18 eighteenth, after Q1–Q17, and its warm-up timed out at 5,540,336 of the 6,151,671 rows. That pass did not record lineitem's RAM-tier residency.
  - Locally on `7c83c486`, Q18 validated with a 54.1 s warm-up and a 27.1 s median.
- **Safe driver change:** none found. Every lineitem row must be read to resolve snapshot visibility and to sum `l_quantity` exactly, and the shard's per-row work is the same however the reads are grouped. Batched reads were the candidate, and they did not help when warm.

## The 7c83c486..208a7c63 window

- **Code:** of the 40 first-parent merges, the read-path commits add Flex candidate budgets, key demand for streamed joins, partitioned Search-candidate aggregates, per-shard merge caches and COUNT(*) metadata. None changes the exact-directory reads of Q4's semi-join build or Q18's partitioned aggregate.
- **Measurements:** the `7c83c486` local record has no execution diagnostics. On this host, main reads Q18's 6,151,671 rows with 6.15M commands, the same plan (partitioned fetch, grant 32) and per-row command rate as the 681dcd68 EC2 warm-up (5,540,336 rows and 5,615,387 commands at its deadline). Q4's serial build has worker grant 0 in both.
- **Conclusion:** the difference is cache state and a host about 1.6× slower than the local one (see the [EC2 SF1 record](../ec2-flex-suites/validation.md#sf1)).

## Upstream: a shard hang in FT.CREATE

- **The hang.** At 17:53:32Z, between two profiling runs, the shard's main thread stopped answering inside an `FT.CREATE`: the driver's connection-time Flex capability probe, a temporary index under its own prefix. Nothing else was running.
  - It was the ninth probe index created since the shard started at 17:04Z.
  - Stack: `CreateIndexCommand` → `Indexes_CreateNewSpec` → `RS_dictAdd` → `RS_dictAddRaw` (Search 8.8.8, Redis Software 8.8.0).
- **Recovery.** The node watchdog's pings failed for 80 s. At 17:55:13Z its auto-recovery restarted the shard from AOF.
  - The logged signal 11 (`si_code` 0) was the watchdog's, sent for the stack trace, not a fault.
  - The probe and the later runs failed with `Flex capability probe failed: EOF`.
- **Reload.** The AOF reload took 357 s (ready at 18:01:13Z). Search rebuilt its disk indexes from the keyspace, so every index restarted uncompacted, and the harness's compaction gate refused until the disk GC's first cycle had run on its own: still refused at 18:02Z, ready by 18:09Z. No unchanged-row rewrite was used.
- **Reported** to the user for an upstream ticket. The runs after the restart are below; the interrupted profiling set is not used.

## Merge with main `46d50b0f` (2026-12-04)

- **Conflicts:** two additions at the same place. In `go/semijoin.go`, this change's `flexParallelReads` counter and main's `keyedSemiJoins` counter now sit side by side. In [the Flex guide](../../../redis-flex.md), this change's paragraph follows main's grouped-aggregate paragraph.
- **Keyed semi-join builds** (TPC-H Q21, `semijoin_flex_keyed.go`):
  - That build's chunk workers run on executors with no worker budget. `parallelTableEligible` refuses those, so a whole read nested there keeps the serial read.
  - A lone body's whole build that the keyed build leaves in place, or falls back to, can use the parallel read. Sibling bodies over one table, as in Q21, are built from one shared serial scan instead.
- **Cost model:** the keyed build is chosen when its modelled cost is below a whole build's, taken as 16 µs per inner row (`flexWholeBuildRowCost`) from Q21's serial reads. That favours it when its keys are fewer than about 4.6% of the inner rows.
  - Q21's `EXISTS` and `NOT EXISTS` bodies are siblings over lineitem. Their whole build is one shared serial scan (`buildSharedSemiJoins` → `openScan`), which this change does not alter, so the model still prices Q21's alternative correctly.
  - Only a lone body's whole build reaches `visitSelectRows` and can read in parallel. Q4's whole profiled run took 37.95 s for 6,058,433 rows, at most about 6.3 µs per row. For such a body the model is pessimistic, and the break-even would be about 1.8%.
- **Measurements:** the Q4 and Q18 results above were measured before the merge, with the library built at `e281868e`; Q21 was measured on the merged tree (below). The keyed build runs only in `scanMem`, which filters in-memory relations such as a join's rows. Q4's `EXISTS` filters the scanned rows of `orders`.
- **Checks on the merged tree:** `gofmt -l` and `go vet ./...` are clean. The unit-only suite (`env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...`) passes. The Redis integration tests were not rerun.

## TPC-H Q21 on the merged tree (2026-12-04)

**Method.** The same host and protocol as Q4 and Q18 above:
- **Libraries:** main `46d50b0f` (`v0.0.32-157-g46d50b0f`, SHA-256 `ca5bb19f…`) and the merged tree `76476e21` (`v0.0.32-160-g76476e21`, `270992e9…`), each built natively on the host with `make build`.
- **Runs:** the harness's focused protocol in fresh folders, in ABBA order, each with one warm-up and three timed runs under the 60 s deadline, validated against DuckDB.
- **Conditions:** active 4x QPF verified at 19:57:48Z and 20:02:01Z, and nothing else ran on the host.

| Run (UTC) | Library | Result | Phase at the deadline | Rows processed | Redis commands |
|---|---|---|---|---:|---:|
| 19:57:48 | main | timed out in the warm-up at 60.0 s | `flex_keyed_semi_join_build` | 1,052,075 | 1,066,762 |
| 19:58:50 | merged | timed out in the warm-up at 60.0 s | `flex_keyed_semi_join_build` | 1,091,312 | 1,106,500 |
| 19:59:54 | merged | timed out in the warm-up at 60.0 s | `flex_keyed_semi_join_build` | 1,093,826 | 1,109,049 |
| 20:00:57 | main | timed out in the warm-up at 60.0 s | `flex_keyed_semi_join_build` | 1,096,423 | 1,111,679 |

**The merge does not change Q21.**
- Every run, main's and the merged tree's alike, was still in the keyed build at the deadline (worker grant 32), at about the same progress.
- A complete run processes 1,333,759 rows: 976,965 from the join, then the 356,794 inner rows of 72,110 order keys ([Q21 record](../tpch-q21-flex-keyed-semijoin/validation.md)). Each run had therefore finished the join and read about 75,000–120,000 keyed rows.
- Q21's keyed build and its shared sibling scan are the same code in both libraries.

**Why Q21 misses the deadline here.** Search's numeric point terms on this host's lineitem index cost 10–15 times what the Q21 record measured.
- **Probe:** after the set, read-only `FT.SEARCH … NOCONTENT LIMIT 0 0` unions of random valid `@l_orderkey:[k k]` terms, three repeats each, with all six Search workers idle. The client overhead (about 108 ms) is subtracted.

  | Terms | This host | Q21 record |
  |---:|---|---|
  | 1 | 11–19 ms | — |
  | 16 | 381–390 ms (about 24 ms per term) | 31–45 ms (2.0–2.8 ms per term) |
  | 64 | 1.90–1.95 s (about 30 ms per term) | — |
  | 256 | `SEARCH_TIMEOUT` at Search's 5 s limit | 0.60 s (2.3–2.4 ms per term) |

- **Steady cost:** repeats were no faster, so this is not cold reads. At about 30 ms per term over six Search workers, Q21's 72,110 keys need several minutes.
- **Host state:** this host's shard was restarted by the node watchdog at 17:55Z ([above](#upstream-a-shard-hang-in-ftcreate)), and Search rebuilt its disk indexes from the keyspace.
  - lineitem's index has had one GC cycle, which collected 1.64 GB, and it passes the compaction gate.
  - The Q21 record's host was not restarted.
  - This host has no point-term timing from before the restart, so whether the rebuild raised the term cost is not established.
- **Timed-out unions kept running:** after the probe's 1,024- and 4,096-term unions returned `SEARCH_TIMEOUT`, two Search worker threads stayed at about 100% CPU for 1–2 minutes with nothing else running, then went idle. They were most likely those unions. The timings above were taken once all workers were idle.

**Conclusion.** This change leaves Q21 unchanged, and on this host Q21 cannot meet the deadline on main either. Q21's absolute time needs a host whose Search term cost matches the keyed build's model (2.1 ms per term).
