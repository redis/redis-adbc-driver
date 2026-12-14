# Validation

2026-12-08; base `786ad064` (main); issue
[#679](https://github.com/redis/redis-adbc-driver/issues/679). See [intent](intent.md),
[spec](spec.md), [plan](plan.md).

## TPC-H on Redis Software Flex

Environment:

- **Host:** a dedicated EC2 m7gd.4xlarge (arm64, 16 vCPUs, Ubuntu 24.04.5, Docker 29.1.3,
  Go 1.27.4) in us-west-2. It ran nothing else. It was terminated after the results were
  copied.
- **Server:** Redis Software in Docker on the same host (the pinned arm64 `redislabs/redis`
  image of the earlier Flex runs), with a Redis 8.8.0 database:
  - Flex v2 (`bigstore_version` 2, `search_on_bigstore`), 1 shard, 64 GiB with 8 GiB RAM,
    `noeviction`;
  - AOF every second;
  - 4x QPF active, 6 Search workers, `mnp` routing and 32 connections. These were asserted
    through the management API nine times: after setup, after the load, and before and after
    each profile and harness sequence. Every check passed.
  - The shard started once (23:43:45 UTC) and was not restarted during any run.
- **Client:** 4 CPUs (CPUs 12–15, `GOMAXPROCS=4`), in the server's Linux network namespace
  (TLS to localhost, no published port).
- **Data:** TPC-H SF 0.1 managed tables (`adbc.redis.flex=true`), loaded once with main's
  build. Both builds read the same tables. Every harness folder passed the Flex compaction
  gate: five tables compacted, `nation` and `region` below the GC threshold, and `supplier`
  (1,000 rows) exempt by its recorded `FT.CREATE` time.
- **Builds:** `make build` of main `786ad064` (`v0.0.34-116-g786ad064`, library sha256
  `097bbc83…`) and of this change at `9b8f2e23` (`v0.0.34-117-g9b8f2e23`, `51c9a53a…`). Later
  commits change only these records.

### In-process profiles

Method, as in [#908's record](../join-transient-rows-679/validation.md#in-process-profile):

- A scratch `go test` runner (not committed) was linked into each build. It ran each query
  five times per process, read the full Arrow stream and hashed every value.
- Two processes per build ran in ABBA order (main, change, change, main) for Q9, then Q5,
  then Q3. Each used `-cpuprofile`, `-memprofile` and `-memprofilerate 65536`.
- Each run starts after `runtime.GC()`. Allocation is the run's `runtime.MemStats`
  `TotalAlloc` and `Mallocs`.
- GC CPU is the run's `/cpu/classes/gc/total` from `runtime/metrics`. GC share is GC CPU
  over GC plus user CPU (`/cpu/classes/user`).
- The pprof GC share is the cumulative samples under `gcBgMarkWorker`, `gcAssistAlloc`,
  `bgsweep` and `bgscavenge`, over the whole process.

Every run of a query returned the same rows in both builds: Q9 175 rows (value hash
`435428953f8f2f88`), Q5 5 rows (`cc16cb753cc6d9ac`), Q3 10 rows (`0690025f338f99a9`).

**Q9** (per run, five runs per process):

| | main, 1st | change, 1st | change, 2nd | main, 2nd |
|---|---:|---:|---:|---:|
| allocated | 515.1–527.5 MB | 492.7–504.7 MB | 492.6–504.9 MB | 515.1–527.3 MB |
| mallocs | 7.93–7.98M | 7.77–7.81M | 7.77–7.81M | 7.93–7.98M |
| GC CPU (mean) | 0.185 s | 0.181 s | 0.184 s | 0.182 s |
| GC share, `runtime/metrics` | 8.4–9.4% (mean 9.0%) | 9.0–9.9% (9.5%) | 8.9–10.1% (9.4%) | 8.7–9.9% (9.2%) |
| GC cycles | 18–27 | 19–25 | 19–26 | 19–26 |
| run time (median) | 2.757–2.930 s (2.762) | 2.710–2.792 s (2.732) | 2.759–2.801 s (2.780) | 2.730–2.819 s (2.742) |
| GC share, pprof (per process) | 11.5% | 11.3% | 13.5% | 11.1% |

**Q5 and Q3** (per run; the first run of each process is the highest allocation):

| | main, 1st | change, 1st | change, 2nd | main, 2nd |
|---|---:|---:|---:|---:|
| Q5 allocated | 148.1–159.9 MB | 144.4–156.4 MB | 144.4–156.2 MB | 148.2–159.6 MB |
| Q5 mallocs | 1.99–2.04M | 1.96–2.01M | 1.96–2.01M | 1.99–2.04M |
| Q5 GC share, `runtime/metrics` (mean) | 10.6% | 10.8% | 10.6% | 10.9% |
| Q5 run time (median) | 0.555 s | 0.546 s | 0.553 s | 0.555 s |
| Q3 allocated | 240.7–252.7 MB | 239.5–250.5 MB | 239.4–250.9 MB | 240.6–252.1 MB |
| Q3 mallocs | 3.17–3.22M | 3.16–3.20M | 3.16–3.20M | 3.17–3.21M |
| Q3 GC share, `runtime/metrics` (mean) | 13.7% | 12.8% | 12.5% | 14.1% |
| Q3 run time (median) | 0.483 s | 0.477 s | 0.483 s | 0.489 s |

Allocation sites (`alloc_space`, the first process of each build, five runs):

| site | main | this change |
|---|---:|---:|
| Q9: process total | 2,468 MB | 2,359 MB |
| Q9: derived table's result maps (`memTable`) | 111.4 MB | — |
| Q9: outer aggregate (`serialDriverAggregate`'s row function, cumulative; almost all `writeKey`) | 24.3 MB | 24.4 MB |
| Q9: select list (`evalItems`, cumulative) | 212.3 MB | 212.2 MB |
| Q5: join read as map pages (`scanStarJoinPages`, cumulative) | 243.2 MB | — |
| Q5: row maps (`scanIter.rowMap`) | 15.4 MB | 7.1 MB |
| Q5: owned fact rows (`starRowProbe.ownedRow`, cumulative) | 45.8 MB | 32.2 MB |
| Q3: row maps (`scanIter.rowMap`) | 12.1 MB | — |
| Q3: owned fact rows (`starRowProbe.ownedRow`, cumulative) | 29.8 MB | 21.4 MB |

Reading:

- Q9's allocation per run fell by 4.4% (22.5 MB), and its mallocs by 2.0%. That is the
  derived table's result maps, which the change no longer builds: `memTable` held 109–111 MB
  per process on main. The outer aggregate's own allocation is unchanged.
- Q5's allocation fell by 2.6% and Q3's by 0.5%. Their aggregates now read the join as
  transient rows through the parallel batches (`transientChunk`), so the join's output maps
  are gone. Their reads still decode owned fact rows.
- GC CPU and the GC share did not change measurably. For Q9, GC CPU per run varied by
  0.17–0.21 s within each process, and the GC shares of the two builds overlap fully, by
  both measures. The removed maps were about 4% of Q9's bytes, at most one of its 19–27 GC
  cycles per run. The issue's GC share target was met by the earlier changes: 22.8–24.4% on
  main before [#902](https://github.com/redis/redis-adbc-driver/pull/902), 9.0–9.2% here.
- Run times did not change beyond their spread: Q9's medians were 2.742–2.762 s on main and
  2.732–2.780 s here.

### Release harness

Method, as in #908's record: `benchmarks/olap-release/run.py tpch --scale-factor 0.1
--reuse-loaded`, in a 4-CPU, 8 GiB client container in the server's network namespace. Each
run used a fresh output folder after a `--load-only --reuse-loaded` setup that recounted the
tables and passed the compaction gate. The single-query protocol is one warm-up and three
timed executions in fresh processes, each validated against DuckDB in a separate process.
Allocation is the warm-up execution's `process_allocated_bytes_during_execute`.

**Q9 in ABBA order:**

| | main, 1st | change, 1st | change, 2nd | main, 2nd |
|---|---:|---:|---:|---:|
| timed executions | 2.688, 2.677, 2.709 s | 2.666, 2.673, 2.654 s | 2.674, 2.649, 2.673 s | 2.701, 2.657, 2.696 s |
| median | 2.688 s | 2.666 s | 2.673 s | 2.696 s |
| allocated (warm-up) | 526.6 MB | 504.6 MB | 504.4 MB | 526.9 MB |
| result | 175 rows, 4 of 4 validated | 175 rows, 4 of 4 validated | 175 rows, 4 of 4 validated | 175 rows, 4 of 4 validated |

All 16 executions matched DuckDB. Allocation fell by 4.2%, as in the in-process profile. The
plan is `parallel_streaming_star_join` over complete Flex candidates (32 workers, 126 chunks)
with `transient_rows: true` in both builds, from #908's derived select list.

**Every TPC-H query, once per build** (main 23:57–00:00 UTC, then the change 00:00–00:03 UTC).
This pass checks results and allocation. It ran in AB order only, so its medians include
drift and are not compared:

| query | rows | plan | `transient_rows` main / change | median main / change | allocated main / change |
|---|---:|---|---|---:|---:|
| Q1 | 4 | `partitioned_exact` | no / no | 4.659 / 4.708 s | 4892.4 / 4888.5 MB (−0.1%) |
| Q2 | 44 | `streaming_snowflake_join` | no / no | 1.351 / 1.396 s | 106.5 / 106.4 MB (−0.1%) |
| Q3 | 10 | `parallel_streaming_star_join` | no / yes | 0.491 / 0.499 s | 252.2 / 251.0 MB (−0.5%) |
| Q4 | 5 | `select_scan` | no / no | 3.756 / 3.904 s | 941.0 / 941.0 MB (0.0%) |
| Q5 | 5 | `parallel_streaming_star_join` | no / yes | 0.561 / 0.577 s | 160.1 / 156.3 MB (−2.4%) |
| Q6 | 1 | — | no / no | 0.533 / 0.543 s | 38.6 / 38.6 MB (+0.1%) |
| Q7 | 4 | `parallel_streaming_star_join` | yes / yes | 0.375 / 0.381 s | 124.1 / 124.1 MB (0.0%) |
| Q8 | 2 | `streaming_snowflake_join` | yes / yes | 0.877 / 0.885 s | 144.9 / 144.7 MB (−0.1%) |
| Q9 | 175 | `parallel_streaming_star_join` | yes / yes | 2.863 / 2.892 s | 527.0 / 505.3 MB (−4.1%) |
| Q10 | 20 | `parallel_streaming_star_join` | no / yes | 0.686 / 0.680 s | 289.8 / 276.2 MB (−4.7%) |
| Q11 | 2,541 | `parallel_streaming_star_join` | no / no | 0.210 / 0.208 s | 59.3 / 59.2 MB (−0.2%) |
| Q12 | 2 | `parallel_streaming_star_join` | no / yes | 1.384 / 1.384 s | 226.8 / 223.8 MB (−1.3%) |
| Q13 | 37 | `lookup_join_order` | no / no | 1.869 / 1.852 s | 727.0 / 718.7 MB (−1.1%) |
| Q14 | 1 | `parallel_streaming_star_join` | no / no | 0.340 / 0.342 s | 63.5 / 63.2 MB (−0.5%) |
| Q15 | 1 | `lookup_join_order` | no / no | 0.481 / 0.480 s | 133.4 / 133.5 MB (+0.1%) |
| Q16 | 2,762 | `select_scan` | no / no | 0.441 / 0.442 s | 72.0 / 72.1 MB (+0.1%) |
| Q17 | 1 | `parallel_streaming_star_join` | no / no | 0.045 / 0.044 s | 6.4 / 6.5 MB (+1.0%) |
| Q18 | 5 | `streaming_snowflake_join` | no / yes | 4.074 / 4.090 s | 2337.2 / 2337.1 MB (0.0%) |
| Q19 | 1 | `lookup_join_order` | no / no | 0.167 / 0.163 s | 9.8 / 9.4 MB (−4.0%) |
| Q20 | 9 | `lookup_join_order` | no / no | 0.328 / 0.324 s | 34.1 / 34.1 MB (+0.1%) |
| Q21 | 47 | `select_scan` | no / no | 2.753 / 2.701 s | 1512.6 / 1512.6 MB (0.0%) |
| Q22 | 7 | `select_scan` | no / no | 1.481 / 1.468 s | 350.6 / 349.9 MB (−0.2%) |

Reading:

- All 176 executions (22 queries, 4 each, two builds) returned `redis_status: ok` and matched
  DuckDB.
- The aggregates over a streamed join now report `transient_rows`: Q3, Q5, Q10, Q12 and Q18.
  Q7, Q8 and Q9 reported it in both builds, from their derived select lists.
- Allocation fell most for Q10 (4.7%) and Q9 (4.1%). Q13's derived table is renamed by a
  column alias list. Its held rows are now built into maps once, where main built them and
  then copied them to rename, so its allocation fell by 1.1%. Its outer aggregate still reads
  map pages ([intent](intent.md#exclusions)).
- A single warm-up's allocation varied by up to 0.3 MB between folders of one build (Q9:
  526.6 and 526.9 MB). Q8's derived table has about 240 rows at SF 0.1; its 0.16 MB saving is
  about what their maps cost. Q7's derived table has about 600 rows, and its allocation
  changed by 0.03 MB. Whether its outer aggregate read the held rows on Flex was not
  established. The unit tests cover its shape (`TestTransientAggregateMatchesMapPages`, q7),
  and a closer one, with three group keys, `EXTRACT(YEAR …)` and a date range, also kept its
  rows held in a scratch run.
- Q4's median was 3.9% higher in this AB pass, with identical allocation. It was rerun in
  ABBA: medians 3.869 and 3.881 s on main, 3.906 and 3.915 s here (+0.9%), 941.2–941.4 MB in
  all four. In-process ABBA runs of Q4 (five per process) overlapped: 3.851–3.927 s on main,
  3.852–3.978 s here. Its CPU profile reaches none of the changed functions but
  `serialDriverAggregate` (1.5% of samples on main, 1.8% here), which reads native rows on
  this plan. Main's own Q4 median moved by 3% between the two passes.

## Unit checks

On the final tree, on macOS arm64 with Go 1.27.4:

- `gofmt -l .` printed nothing, and `go vet ./...` was clean.
- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: every package `ok`. In the root
  package, 1,212 top-level tests passed and 1,111 skipped. The skips are the integration
  tests, which need a Redis endpoint; they do not show Redis compatibility.
- `-race` runs of the new tests (`go/aggregate_transient_rows_test.go`) and the existing
  `TestTransientParallel`, `TestStarScratch` and `ParallelStar` tests were clean.
- Mutation checks, each reverted after it failed a test:
  - reporting the sink's error at once fails `TestStreamJoinSinkErrorAtPageEnd`;
  - returning the aggregate's error before later residual errors fails
    `TestTransientMemAggregateErrorPrecedence`;
  - removing the subquery and residual refusals fails `TestTransientMemAggregateRefusals`.

## Integration

### Default Software suites

CI's Software layout on a dedicated EC2 m6id.4xlarge (amd64, Intel Xeon Platinum 8375C, 16
vCPUs, Ubuntu 24.04.5, Docker 29.1.3, Go 1.27.4) in us-west-2:

- four snapshot shards in parallel, then three ordinary shards, through
  `scripts/ci_go_suites.py run`, each with its own copy of the tree at `9b8f2e23`, its own
  Compose project, ports and `TMPDIR`, and its own fresh `make redis-up` fixture: Redis
  Software 8.2.6-58 (`redislabs/redis:latest`), a Redis 8.8.0 RAM database with 3 shards. `software-setup.sh` verified 4x QPF, its Search workers and
  routing for each fixture before the run (`software_qpf_4x`);
- `REDIS_SNAPSHOT_URI` and `REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed` for the snapshot
  shards, as in `.github/workflows/test.yml`; neither for the ordinary shards;
- then `ci_go_suites.py verify` over the seven reports.

Result:

| | shards | time per shard | top-level passed | skipped | failed |
|---|---:|---:|---:|---:|---:|
| snapshot | 4 | 684–761 s | 895 | 109 | 0 |
| ordinary | 3 | 430–473 s | 1,866 | 467 | 0 |

`verify` passed (exit 0): every report complete, 2,333 ordinary and 1,004 snapshot tests
accounted for. The new and changed tests ran on Redis there:

- `TestSQLSnowflakeJoinsManaged` (ordinary shard 1), which now requires transient rows for
  q3, q5 and q7 and compares every query with the eager join and with the streamed join read
  as map pages;
- `TestSQLStreamedJoinSmallKeyedFactReadsFirst` (shard 0);
- every test in `go/aggregate_transient_rows_test.go` (shards 0–2).

### Flex REDIS_URI suite

`go/flex-uri-suite.sh`, the script of the nightly Flex REDIS_URI workflow, ran on the same
m6id.4xlarge after the CI layout, on a fresh copy of the tree at `9b8f2e23`
(`REDIS_ADBC_TELEMETRY_DISABLED=true`, as in the workflow). The fixture was new: Redis
Software 8.2.6-58, a Redis 8.8.0 database with Flex v2 (`bigstore_version` 2,
`search_on_bigstore`), 1 shard, 2,048 MiB with 512 MiB in RAM and active 4x QPF, which the
script verified through the management API. The known-failures checker's own tests
(`scripts/test_flex_uri_suite.py`) passed first.

Result: the run passed its check against `scripts/flex_uri_known_failures.txt` (exit 0, in
1,493 s). 1,725 top-level tests passed (3,904 including subtests), 597 skipped and one
failed: `TestSQLTagLongValues`, the one listed known failure (an upstream Search on Flex
limit). `TestSQLSnowflakeJoinsManaged` passed there, so q3's, q5's and q7's transient rows
also held on Flex. `TestSQLStreamedJoinSmallKeyedFactReadsFirst` skips on Flex, where the
fact-first read is off.

## Limitations

- The profiles cover TPC-H at SF 0.1 on a one-shard Flex database. No SF1 or multi-shard
  run was made. At SF1 the readers mostly wait on replies, so these run times are no evidence
  of an SF1 change.
- The in-process GC share depends on `GOGC` and on the heap the process already holds. Both
  builds used the default `GOGC` and the same runner.
- The in-process runs were compared with each other by value hash. The harness validated its
  executions against DuckDB.
- Q7's outer aggregate over its held rows was not confirmed on Flex (see the harness
  reading).
- The Cluster API fixture and the ADBC validation suite were not run. The Cluster API
  snapshot tests (`TestSnapshotCluster*`) need a licensed three-node fixture; CI skips them
  too.
