# Validation

2026-12-04 (UTC). Change: `9bed3111` on base main `17573a06`, then merged with main `ad721b72` as `f9ae9b4c` and timed again ([after merging main](#after-merging-main)). See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.** On Redis Software Flex v2 with Search on disk and verified 4x QPF, TPC-H SF1 Q3 and Q10 now finish well inside the 60 s statement deadline, each fully fetched and validated against DuckDB. Main timed out in warm-up on the same tables.

| Harness protocol (60 s deadline) | main `42ef6b47` | this change `9bed3111` |
|---|---|---|
| Q3, 1st and 2nd ABBA runs | warm-up timeout, both | **7.35 s**, **7.40 s** median |
| Q10, 1st and 2nd ABBA runs | warm-up timeout, both | **6.44 s**, **6.37 s** median |

- **After merging main.** The merged change `f9ae9b4c` gave the same times: Q3 7.40 s and 7.42 s, Q10 6.58 s and 6.38 s. Current main `ad721b72` now finishes Q10 at 51.9 s and 50.5 s medians, still reading `lineitem` whole, and still times out on Q3.
- **Fewer rows read.** Q3 now reads 207,787 `lineitem` rows instead of 6,758,662, and Q10 reads 321,799 instead of 6,208,309. Redis commands fell from 6.8M to 211k (Q3) and from 6.3M to 326k (Q10).
- **Load cost.** Loading SF1 with the mirrors took 12.8% longer: 1,280 s of table loads against 1,135 s for main's load on the same host. After compaction, the mirrors were 7.6% of the tables' Search disk bytes.
- **Issues.** This meets #636's and #658's goal for these two queries, but not the rest of either issue, so the PR only refs #636, #658 and #677. #677's RAM-mode lookup sites (native join lookups, semi-join terms and probes) are unchanged.
- **Flex integration tests.** At `9bed3111`, 26 passed and none skipped, including the new `TestSQLFlexTagKeyMirror`. After the merge, a wider selection passed at `69f37688`, once a test hook from main learned the TAG demand's form. Two `default` subtests that need a RAM database failed, and failed the same way on main. The tests ran on a separate test database in the same cluster with verified 4x QPF, never the benchmark database; see [Flex integration tests](#flex-integration-tests).

## Deployment

- **Host.** The coordinator's EC2 host for this work: one m7gd.4xlarge (16 vCPU Graviton, 64 GiB, local NVMe).
- **Server.** Redis Software 8.8.0 in Docker, with a 20 GiB container cap. One Flex v2 database with Search on disk (`bigstore_version` 2, `search_on_bigstore`): 1 shard, 64 GiB with 8 GiB in RAM, noeviction, TLS, AOF every second. Search disk settings are 8% / 2% / 3 MiB per index.
- **Client.** The harness client container (4 CPU, 8 GiB) runs in the server container's Linux network namespace, not through a published port.
- **Builds.** Both libraries were built on the host with `make build`, which keeps the version linker flag:
  - main `42ef6b47` (`v0.0.32-132-g42ef6b47`, SHA-256 `d320e095…`). Its `go/` tree is identical to `17573a06`'s.
  - this change `9bed3111` (`v0.0.32-138-g9bed3111`, SHA-256 `4a00fee4…`).
- **Harness.** `benchmarks/olap-release` from this change for both builds. Its only harness change is the compaction gate keyed by attribute name ([spec](spec.md#contract)).

### QPF

A verification script read the management API before the timed sequence (19:21:58Z) and after it (19:34:22Z). Both times it found active 4x QPF, 6 Search workers, `mnp` routing, 32 connections, 1 shard, noeviction, TLS, Flex v2 with Search on disk, and the 8 / 2 / 3 Search disk settings, with no failed check. Setup verified the same settings before its load (18:52:44Z). The sequence after merging main was verified the same way ([below](#after-merging-main)). So was the benchmark database after the test database was deleted (20:20:20Z).

## Load and compaction

The database was recreated, then SF1 was loaded through the harness with this change's driver (`--output`, then `--reuse-loaded --load-only` for both builds). Main's load times are from main's load of the same data on the same host earlier the same day. There was one load per build, so a few percent of the difference may be noise.

| Table | Rows | main load | this change | Change |
|---|---:|---:|---:|---:|
| lineitem | 6,001,215 | 900.7 s | 1,014.3 s | +12.6% |
| orders | 1,500,000 | 137.7 s | 159.2 s | +15.6% |
| partsupp | 800,000 | 62.8 s | 68.5 s | +9.1% |
| part | 200,000 | 17.8 s | 19.8 s | +11.4% |
| customer | 150,000 | 15.2 s | 17.5 s | +14.9% |
| supplier, nation, region | 10,030 | 0.9 s | 1.0 s | |
| **All tables** | 8,661,245 | **1,135.0 s** | **1,280.3 s** | **+12.8%** |

Setup took 19.0 min with main (17:04:14Z to 17:23:14Z) and 21.4 min with this change (18:52:44Z to 19:14:10Z).

**Compaction gate.** The gate passed at 19:21Z, 7.5 minutes after setup, without any rewrite of unchanged rows: the host's manual rewrite step was not run on these tables. Lineitem had 2 disk GC cycles; orders, part, partsupp and customer had 1 each. Supplier was exempt (below the harness's document limit), and nation and region were below the GC threshold.

**Index size.** `FT.INFO` after the gate (sizes are disk bytes per attribute summed over the index; index names stay private):

| Table | Mirrored columns | Search disk bytes | Of which mirrors | Share |
|---|---:|---:|---:|---:|
| lineitem | 4 | 3,197 MB | 238 MB | 7.4% |
| orders | 3 | 911 MB | 77 MB | 8.4% |
| partsupp | 3 | 431 MB | 25 MB | 5.8% |
| part | 2 | 76 MB | 8 MB | 10.8% |
| customer | 2 | 66 MB | 6 MB | 9.3% |
| supplier | 2 | 3 MB | 0.4 MB | 12.7% |
| **All** (with nation and region) | 19 | **4,685 MB** | **354 MB** | **7.6%** |

Main's load did not record `FT.INFO` sizes, so the mirrors' share is measured within this load only. Low-cardinality integer columns are mirrored too, such as `l_linenumber` and `o_shippriority`; see [Not established](#not-established).

## Timed runs

Order: Q3 main, change, change, main; then Q10 in the same order. Next came the long-deadline profiles in the same order, then the QPF check. Nothing else ran on the host meanwhile. Both builds read the same mirrored tables: main's index proofs do not check attribute lists, so main reads them as it would its own ([spec](spec.md#unchanged)).

### Harness protocol

One warm-up and three timed runs per pass, under the 60 s statement deadline. Every result was fully fetched and validated against native DuckDB. Main stops at its warm-up timeout.

| Pass | Status | Warm-up | Timed runs | Median | Rows |
|---|---|---:|---|---:|---:|
| Q3 main 1 | warm-up timeout | | | | |
| Q3 change 1 | validated | 7.65 s | 7.40 / 7.31 / 7.35 s | **7.35 s** | 10 |
| Q3 change 2 | validated | 7.37 s | 7.32 / 7.40 / 7.45 s | **7.40 s** | 10 |
| Q3 main 2 | warm-up timeout | | | | |
| Q10 main 1 | warm-up timeout | | | | |
| Q10 change 1 | validated | 7.45 s | 6.61 / 6.44 / 6.40 s | **6.44 s** | 20 |
| Q10 change 2 | validated | 6.54 s | 6.49 / 6.25 / 6.37 s | **6.37 s** | 20 |
| Q10 main 2 | warm-up timeout | | | | |

Main's warm-ups at the deadline, `parallel_streaming_star_join` with 32 workers:

| Pass | Rows processed | Redis commands |
|---|---:|---:|
| Q3 main 1 | 1,355,719 | 1,376,752 |
| Q3 main 2 | 2,072,263 | 2,098,865 |
| Q10 main 1 | 2,646,774 | 2,674,100 |
| Q10 main 2 | 3,724,022 | 3,762,076 |

DuckDB's medians were 0.026 s (Q3) and 0.042 s (Q10).

### Long-deadline profiles

Single profiled runs with a 300 s deadline, fully fetched and validated in order against DuckDB, with the driver's execution diagnostics:

| Run | Elapsed | Rows processed | Redis commands | Round-trip worker-seconds | Bytes read | Client allocation |
|---|---:|---:|---:|---:|---:|---:|
| Q3 main 1 | 144.3 s | 6,758,662 | 6,816,198 | 3,214 | 842 MB | 18.8 GB |
| Q3 change 1 | **7.92 s** | 207,787 | 210,950 | 82 | 41 MB | 4.0 GB |
| Q3 change 2 | **7.61 s** | 207,787 | 210,953 | 69 | 41 MB | 4.0 GB |
| Q3 main 2 | 78.5 s | 6,758,662 | 6,816,198 | 1,619 | 842 MB | 18.8 GB |
| Q10 main 1 | 55.9 s | 6,208,309 | 6,258,301 | 1,479 | 738 MB | 17.9 GB |
| Q10 change 1 | **6.68 s** | 321,799 | 326,496 | 84 | 85 MB | 3.1 GB |
| Q10 change 2 | **6.52 s** | 321,799 | 326,493 | 81 | 85 MB | 3.1 GB |
| Q10 main 2 | 52.8 s | 6,208,309 | 6,258,298 | 1,390 | 738 MB | 17.9 GB |

- **Main varies with the cache.** It reads `lineitem` whole, so its time depends on how much of the table the RAM cache holds. Its first Q3 profile, the first complete `lineitem` read of the sequence, took 144.3 s; the second took 78.5 s. Its Q10 profiles came after two complete reads and took 53–56 s, close to the deadline. In the harness passes, which came first, both Q10 warm-ups timed out.
- **The change does not vary much.** It reads only the demand's candidates, and its four runs per query agree within 0.4 s. All of them use `parallel_streaming_star_join`. Q3's snowflaked `orders ⋈ customer` branch takes about 2 s before the fact read.
- **Client allocation** is cumulative bytes allocated during execution, not peak memory.

## After merging main

Main had moved on by the time of the PR (#818, #819, #821, #822, #825 and #826), and the branch conflicted in `go/join_snowflake.go` and `go/join_stream.go`.
- **Predicate check.** Main had made `snowflakeParallelPredicate` linear independently (#825). The merge keeps main's version.
- **Demand limits.** Main had moved the large-fact demand limits ahead of the dimension reads, for its fact prefetch. The merge sets the mirror limits in that block too.

Both builds were then measured on the same mirrored tables: current main `ad721b72` (`v0.0.32-170-gad721b72`, SHA-256 `2098b1be…`) and the merge `f9ae9b4c` (`v0.0.32-175-gf9ae9b4c`, SHA-256 `8600eb5d…`). The sequence was the harness protocol in ABBA order, then one 300 s profile per build and query, with QPF verified before (19:47:16Z) and after (20:00:48Z) and no failed check.

| Pass | Status | Warm-up | Timed runs | Median | Rows processed |
|---|---|---:|---|---:|---:|
| Q3 main 1 | warm-up timeout | | | | 4,409,287 at the deadline |
| Q3 merged 1 | validated | 7.56 s | 7.49 / 7.40 / 7.23 s | **7.40 s** | 207,787 |
| Q3 merged 2 | validated | 7.56 s | 7.48 / 7.42 / 7.38 s | **7.42 s** | 207,787 |
| Q3 main 2 | warm-up timeout | | | | 4,551,111 at the deadline |
| Q10 main 1 | validated | 54.95 s | 52.26 / 51.75 / 51.88 s | **51.88 s** | 6,208,309 |
| Q10 merged 1 | validated | 6.51 s | 6.58 / 6.62 / 6.46 s | **6.58 s** | 321,799 |
| Q10 merged 2 | validated | 6.54 s | 6.46 / 6.38 / 6.34 s | **6.38 s** | 321,799 |
| Q10 main 2 | validated | 50.80 s | 51.54 / 50.45 / 50.47 s | **50.47 s** | 6,208,309 |

| 300 s profile | main `ad721b72` | merged `f9ae9b4c` |
|---|---:|---:|
| Q3 | 75.5 s, 6,816,198 commands | **7.34 s**, 210,953 commands |
| Q10 | 53.5 s, 6,258,295 commands | **6.58 s**, 326,493 commands |

- **Q10 on main.** Current main finishes Q10 within 60 s in this sequence, at about 8 times the merged change's time. It still reads every `lineitem` row, so its margin depends on the cache. The rows main read before its Q3 deadline also rose, from 1.4–2.1M to 4.4–4.6M. This record does not separate main's changes from the cache warmed by the earlier sequence.
- **Plans unchanged.** The merged change's rows and commands are the same as `9bed3111`'s.
- **Integration tests.** The Flex integration tests were run again with the merged build; see [Flex integration tests](#flex-integration-tests).

## Diagnosis on main

Measured earlier the same day on main-loaded tables of the same fixture, before the database was recreated. Probe records stay in the coordinator's private host results.

- **Main at long deadlines.** Q10 took 199.5 s (cold, 300 s deadline) and Q3 92.8 s, both validated. They processed 6,208,309 and 6,758,662 rows with 6,258,298 and 6,816,198 commands.
- **Batched row reads don't help.** 32 workers read 600,000 `lineitem` HASHes at the same rate either way:

  | Read | Commands | Rows/s |
  |---|---:|---:|
  | Pipelined `HMGET`, 256 per pipeline | 600,000 | 159,142–160,065 |
  | One read-only `FCALL` per 256 rows | 2,344 | 160,115–162,175 |
  | One read-only `FCALL` per 64 rows | 9,375 | 161,153 |
  | `HMGET` with 64 workers | 600,000 | 158,659 |

  The row-read path was not changed.
- **Search cost per key term** on `l_orderkey` (`FT.SEARCH … LIMIT 0 0`, one worker):

  | Index | Terms | NUMERIC union | TAG union |
  |---|---:|---:|---:|
  | Published index, compacted | 100 | 232–265 ms (2.3–2.7 ms/term) | |
  | | 1,000 | 2.40–2.45 s (2.4 ms/term) | |
  | Copy index, 1 GC cycle | 100 | 2.23–2.25 s (22 ms/term) | 4.5–12 ms (45–122 µs/term; the first run was the slowest) |
  | | 1,000 | 29.7–30.5 s (30 ms/term) | 36–62 ms (36–62 µs/term) |
  | | 4,096 | | 138–209 ms (34–51 µs/term) |
  | | 16,384 | | 0.56–0.74 s (34–45 µs/term) |
  | | 57,069 (Q10's demand) with `@l_returnflag:{R}` | | 1.92–2.28 s |
  | | 147,126 (Q3's demand) | | 6.85–7.23 s |

  The copy index held `__rowid`, `l_orderkey` with its mirror, `l_returnflag` and `l_shipdate` for all 6,001,215 rows under a scratch prefix. It was removed with the recreated database.
- **Prototypes** were measured on an unmerged branch before the fix:
  - With a scratch mirror, Q10 took 61.8 s. About 50 s of that was the quadratic `snowflakeParallelPredicate`; with the linear check it took 7.65 s.
  - Q3 still read `lineitem` whole and took 187.7 s: its 1.2 MB union exceeded the 1 MiB complete-read cap. This change's batches and size gate removed that limit.

## Flex integration tests

The tests ran on the host (Go 1.27.4, linux/arm64), as one compiled test binary in the server container's network namespace. They ran first from `9bed3111`, then again after merging main. The target was a separate database created for them in the same cluster, `adbc-flex-test`: Flex v2 with Search on disk, 1 GiB with 256 MiB in RAM, 1 shard, noeviction, TLS. The management API verified active 4x QPF, 6 Search workers, `mnp` routing and 32 connections before each pass. The database was deleted afterwards, and the benchmark database's settings were then verified unchanged. A 512 MiB-RAM test database was refused for lack of node memory (`insufficient_resources`), so the test database used `flex-setup.sh`'s default size.

At `9bed3111`:

| Pass | Selection (`-test.run`) | Result |
|---|---|---|
| Ordinary (`REDIS_URI`, `REDIS_FLEX_URI`) | `^(TestSQLFlex.*\|TestFlexAutoDetectOnFlex)$` | 12 passed, 0 skipped |
| Snapshot (`REDIS_SNAPSHOT_URI`, `REDIS_SNAPSHOT_FLEX=true`) | `^(TestSnapshotFlex.*\|TestFlexManagedLargeHashes\|TestFlexUnmanagedLargeHashes\|TestFlexCompactionIncompleteCopyLargeRow\|TestSnapshotParallelAppendFlex)$` | 14 passed (with subtests), 0 skipped |

- **The new test.** `TestSQLFlexTagKeyMirror` (3.3 s) checks the following on Flex:
  - A new index has the mirror and an index created with `keyTagMirrors` off has none.
  - A mirrored fact's star join pushes only TAG batches, at least two of them, which hold each selected key exactly once.
  - The results are exact for negative keys, int64's extremes, keys beyond 2^53 and NULLs.
  - An unmirrored fact keeps the NUMERIC demand and gets the same result.
- **NUMERIC coverage is kept.** `TestSQLFlexKeyUnionBatches`, `TestSQLFlexStarSplitsCandidatesOverResultLimit` and `TestSQLFlexStarKeyDemandRangesAndUnfilteredDimensions` passed with their NUMERIC assertions. The first two create their tables without mirrors. The third keeps SSB-style monthly date ranges.
- **Index layouts.** The snapshot tests create, compact, rebuild and prove indexes with the mirror attributes: `TestSnapshotFlexContracts`, `TestSnapshotFlexCompactionMissingIndexRecovery`, `TestFlexCompactionIncompleteCopyLargeRow` and `TestSnapshotParallelAppendFlex`. `TestFlexAutoDetectOnFlex` shows that Flex accepts the probe index's definition with the mirror.
- **Not run.** Restart and failover tests (`TestFlexServerRestart`, `TestFlexServerFailover`) would have restarted the shared cluster. ACL tests need an administrative user. Neither depends on the index layout change.

After merging main, at `69f37688` (the merge `f9ae9b4c` plus a test fix, below), with a wider selection that adds main's new Flex join tests, the semi-join tests, the unmanaged tests and the exact-directory aggregates:

| Pass | Selection (`-test.run`) | Result |
|---|---|---|
| Ordinary | `^(TestSQLFlex.*\|TestFlexAutoDetectOnFlex\|TestFlexParallelWholeRead\|TestSQLScalarProbeMatchesPerRowRuns\|TestSemiJoinSiblingsShareOneScan\|TestVisitSelectRowsStreamsPlainScans\|TestFlexUnmanaged.*\|TestFlexHashSizeCheck\|TestFlexKeyRowUpdateSizeCheck)$` | 18 passed, 2 failed (the environment, below), 6 skipped |
| Snapshot | `^(TestSnapshotFlex.*\|TestFlexManagedLargeHashes\|TestFlexUnmanagedLargeHashes\|TestFlexCompactionIncompleteCopyLargeRow\|TestSnapshotParallelAppendFlex\|TestSnapshotDirectoryAggregate.*\|TestDirectoryAggregateBarrierEarlyCancellation)$` | 22 passed, 2 skipped |
| Snapshot, unmanaged | `^(TestFlexUnmanaged.*\|TestFlexHashSizeCheck\|TestFlexKeyRowUpdateSizeCheck)$` | 8 passed, 0 skipped |

- **Prefetch test fixed.** At `f9ae9b4c`, main's `TestSQLFlexSnowflakeFactPrefetch` failed: "the fact's key union (command 0) did not start before the orders dimension's last read". Its command hook found the fact's demand by counting the ` | ` separators of a NUMERIC union. With the mirror, that demand is one TAG union (`{k1|k2|…}`), so the hook found none. `69f37688` makes the hook recognize both forms. The test's order, plan and result assertions are unchanged, and it then passed.
- **Two `default` subtests need a RAM database.** `TestVisitSelectRowsStreamsPlainScans/default` and `TestSemiJoinSiblingsShareOneScan/default` failed with "plain-index tables require adbc.redis.flex=true". They open `REDIS_URI` without Flex mode, and here `REDIS_URI` was the Flex test database. Current main `ad721b72` failed both the same way on the same database. Both `/flex` subtests passed with each build.
- **Skips.** In the ordinary pass, 6 unmanaged tests skipped because they need `REDIS_SNAPSHOT_URI`. They passed in the unmanaged snapshot pass. In the snapshot pass, `TestSnapshotDirectoryAggregateHighRowIDs` skips on Flex ("Flex allocator retains its 2^53 ceiling"), and `TestSnapshotDirectoryAggregateProfile` is an opt-in profile.

## Other checks

Run locally at `9bed3111` (macOS arm64, Go 1.27.4):
- `gofmt -l .` and `go vet ./...` in `go/`: no output.
- `env -u REDIS_URI -u REDIS_SNAPSHOT_URI -u REDIS_FLEX_URI go test -count=1 -p 1 ./...`: every package passed. Integration tests skip without a database.
- `go run ./internal/cmd/genfunctions -check`: the server function inventory is unchanged.
- `python3 -m unittest discover -s benchmarks/olap-release -p 'test_*.py'`: 125 tests passed. One was skipped: `WorkerMemoryCgroupTests`, which needs a disposable container with a writable cgroup.

The same checks passed again at `69f37688`, after merging main. The harness count rose to 126 passed, with the same skip.

## Commands

In the harness client container on the host (`/private` is the SF1 private profile):

```sh
# Fresh database, then load with this change's driver (fix677 build, from 55cd08aa):
python run.py tpch --scale-factor 1 --private /private --output /work/results/load-fix677 --load-only
# For each build (main and fix677b), the row-count check and compaction gate before timing:
python run.py tpch --scale-factor 1 --private /private --output /work/results/<build>/prep --reuse-loaded --load-only
# Each harness pass, in ABBA order:
python run.py tpch --scale-factor 1 --private /private --output /work/results/<build>/q<n>-<time> --reuse-loaded --query <n>
```

- **Profiles.** The long-deadline profiles used a host-local script, not committed. It sets the driver's execution diagnostics file, runs the query with a 300 s deadline, fetches the whole result and compares it in order with DuckDB's.
- **Gate and QPF.** The gate was polled once a minute with the harness's own `flex_compaction.evaluate`. QPF was read through the management API, as described [above](#qpf).
- **Load build.** The load used the `fix677` build from `55cd08aa`. Its index layout is the same as `9bed3111`'s. The later commit lowered `keyTagRunMin` from 64 to 16, added the `keyTagMirrors` test switch and added tests.

## Not established

- **Other shapes.** Other TPC-H, SSB or TPC-DS queries were not timed with this change. Demands whose runs average 16 keys or more keep their NUMERIC plans, but single-key and short-run demands on other integer columns now use the mirror.
- **Mirror selection.** Every integer column of a Flex plain index is mirrored, including low-cardinality ones. At SF1, `l_linenumber`, `o_shippriority`, `ps_availqty` and `p_size` hold 70 MB, about a fifth of the mirror bytes. Mirroring only key-like columns would need a column policy; its load-time saving was not measured.
- **Load noise.** One load per build.
- **Scale.** 1 shard only. Cluster API and multi-shard Flex databases were not measured.
- **RAM mode.** Unchanged and not re-measured.
- **Upstream.** An `FT.CREATE` without `SKIPINITIALSCAN` over `lineitem`'s prefix, during the probe phase, was cancelled for exceeding the server's memory budget. It is reported to the user for upstream follow-up; the driver's own indexes keep `SKIPINITIALSCAN`.

## Cost and ownership

The host and its Redis Software fixture belong to the coordinating session's EC2 pass, which records cost and handles teardown. This work created no cloud resources. It created and then deleted one test database inside the fixture's cluster.
