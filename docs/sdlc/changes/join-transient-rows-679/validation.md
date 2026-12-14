# Validation

2026-12-08; base `6ae1cd0a` (main); issue
[#679](https://github.com/redis/redis-adbc-driver/issues/679). See [intent](intent.md),
[spec](spec.md), [plan](plan.md).

## TPC-H Q9 on Redis Software Flex

Environment:

- **Host:** a dedicated EC2 m7gd.4xlarge (arm64, 16 vCPUs, Ubuntu 24.04.5, Docker 29.1.3,
  Go 1.27.4) in us-west-2. It ran nothing else. It was terminated, and its security group
  deleted, after the results were copied.
- **Server:** Redis Software 8.8.0 in Docker on the same host:
  - Flex v2 (`bigstore_version` 2, `search_on_bigstore`), 1 shard, 64 GiB with 8 GiB RAM,
    `noeviction`;
  - AOF every second;
  - 4x QPF active, 6 Search workers, `mnp` routing and 32 connections, asserted through the
    management API before and after each ABBA sequence.
- **Client:** 4 CPUs (CPUs 12–15, `GOMAXPROCS=4`), in the server's Linux network namespace
  (TLS to localhost, no published port).
- **Data:** TPC-H SF 0.1 managed tables (`adbc.redis.flex=true`), loaded once with main's
  build. Both builds read the same tables. Every harness folder passed the Flex compaction
  gate: five tables compacted, two below the GC threshold, and `supplier` (10,000 rows)
  exempt by its recorded `FT.CREATE` time.
- **Builds:** `make build` of main `6ae1cd0a` (`v0.0.34-main.6ae1cd0a`, library sha256
  `48998030…`) and of this change at `d03f342b` (`v0.0.34-96-gd03f342b`, `f7f6ebcb…`). Later
  commits change only tests, the harness's plan allowlist and these records.

### In-process profile

Method:

- A scratch `go test` runner (not committed) was linked into each build. It ran Q9 five
  times per process, read the full Arrow stream and hashed every value.
- Two processes per build ran in ABBA order: main, change, change, main. Each used
  `-cpuprofile`, `-memprofile` and `-memprofilerate 65536`.
- Each run starts after `runtime.GC()`. Allocation is the run's `runtime.MemStats`
  `TotalAlloc` and `Mallocs`.
- GC CPU is the run's `/cpu/classes/gc/total` from `runtime/metrics`. GC share is GC CPU
  over GC plus user CPU (`/cpu/classes/user`).
- The pprof GC share is the cumulative samples under `gcBgMarkWorker`, `gcAssistAlloc`,
  `bgsweep` and `bgscavenge`, over the whole process, without a node cutoff.

**All 20 runs returned the same 175 rows (value hash `ea7605961644e2bd`).**

| per run (5 runs per process) | main, 1st | change, 1st | change, 2nd | main, 2nd |
|---|---:|---:|---:|---:|
| allocated | 618.2–630.6 MB | 515.1–527.1 MB | 515.3–527.1 MB | 618.3–630.4 MB |
| mallocs | 8.56–8.61M | 7.93–7.98M | 7.93–7.97M | 8.56–8.61M |
| GC CPU (mean) | 0.215 s | 0.182 s | 0.181 s | 0.217 s |
| GC share, `runtime/metrics` | 10.4–12.1% (mean 11.5%) | 9.1–10.1% (9.4%) | 9.4–10.2% (9.6%) | 9.9–12.0% (11.4%) |
| GC cycles | 19–26 | 18–26 | 19–26 | 19–26 |
| run time (median) | 2.734–2.836 s (2.762) | 2.591–2.670 s (2.614) | 2.606–2.646 s (2.617) | 2.747–2.807 s (2.773) |
| heap in use after a run | 86–292 MB | 48–148 MB | 133–147 MB | 50–288 MB |

| per process | main, 1st | change, 1st | change, 2nd | main, 2nd |
|---|---:|---:|---:|---:|
| CPU samples | 10.52 s | 9.80 s | 9.81 s | 10.55 s |
| GC samples (pprof GC share) | 1.48 s (14.1%) | 1.10 s (11.2%) | 1.15 s (11.7%) | 1.40 s (13.3%) |

Reading:

- Allocation per run fell by 16.6% (about 103 MB), and mallocs by 7.4%.
- GC CPU per run fell by about 16%. The GC share fell from 11.4–11.5% to 9.4–9.6% by
  `runtime/metrics`, and from 13.3–14.1% to 11.2–11.7% by pprof. The per-run ranges overlap
  at their edges: main's lowest run was 9.9%, and the change's highest 10.2%.
- Heap in use after a run stayed at or below 148 MB here and reached 288–292 MB on main.
  The join's output rows are no longer held until the derived table evaluates them.
- In-process run time fell by 5.5% (median), with no overlap between the builds' ranges.
  This covers one query at SF 0.1 on one shard. It does not show an SF1 latency gain, where
  the readers mostly wait on replies.
- The change's CPU profiles run through `selectStreamedJoin`, `transientChunk` and
  `consumeBatch`. Main's run through `snowflakeJoinRows` and `starRowProbe.ownedRow`.

Allocation sites (`alloc_space`, the first process of each build, five runs; process totals
2.96 GB on main and 2.48 GB here):

| site | main | this change |
|---|---:|---:|
| dimension columns copied into output maps (`colStore.copyRow`) | 241.1 MB | — |
| decoded values (`hashReplyLayout.decodeInto`) | 212.2 MB | 105.6 MB |
| row maps (`scanIter.rowMap`) | 155.0 MB | 5.1 MB |
| batch fact values (`starBatch.addFact`, cumulative) | — | 3.4 MB |
| dimension retention (`storedCol.put`, `starDimRows.link`) | 211.3 MB | 212.2 MB |
| select list (`evalItems`, cumulative) | 214.4 MB | 225.2 MB |
| derived table's result rows (`memTable`) | 105.0 MB | 109.2 MB |

What remains of `decodeInto` is map entries written into maps that no pool has reused yet,
and decimal parsing (`parseSmallDecimal`, about 35 MB in both builds). go-redis reply parsing and HMGET command construction (`NewSliceCmd`,
`queueHashFetchCommands`, `readSlice`, `ReadReply`) and `snapshotKeyPair` are unchanged.

Earlier builds of this change, profiled in the same way (5 runs per process):

- The first build, without ABBA, sent each fact's values as positional `[]Value`s with a
  free list per worker. It allocated 541.0–553.6 MB per run, against 618.2–630.6 MB on main.
- The second build shared one free list among the workers. Its ABBA (main, change, change,
  main) gave the same 541.1–553.2 MB, against 618.3–630.3 MB. `starBatch.addFact` still
  allocated 127.7 MB over five runs. With 32 workers and 126 chunks of about one batch each,
  nearly every batch was in flight at once, so few came back for reuse. Storing the fact
  values column by column (`colStore`) made each fact's integer and decimal columns 8 bytes
  each instead of 144, which removed that allocation.
- The third build, `d03f342b` without its plan marker and integration test, gave
  515.1–527.1 MB against 618.2–631.4 MB in ABBA.

### Release harness

Method:

- `benchmarks/olap-release/run.py tpch --scale-factor 0.1 --reuse-loaded --query 9`, on the
  same host and tables, in ABBA order: main, change, change, main. The client ran in a
  4-CPU, 8 GiB container in the server's network namespace.
- Each run used a fresh output folder. A `--load-only --reuse-loaded` setup first recounted
  the tables and passed the Flex compaction gate.
- The harness's single-query protocol is one warm-up and three timed executions in fresh
  processes. Every execution is validated against DuckDB in a separate process.
- Allocation is the warm-up execution's `process_allocated_bytes_during_execute`.

| | main, 1st | change, 1st | change, 2nd | main, 2nd |
|---|---:|---:|---:|---:|
| timed executions | 2.751, 2.743, 2.783 s | 2.612, 2.607, 2.621 s | 2.587, 2.603, 2.599 s | 2.877, 2.781, 2.781 s |
| median | 2.751 s | 2.612 s | 2.599 s | 2.781 s |
| allocated (warm-up) | 630.2 MB | 526.8 MB | 527.1 MB | 630.4 MB |
| result | 175 rows, 4 of 4 validated | 175 rows, 4 of 4 validated | 175 rows, 4 of 4 validated | 175 rows, 4 of 4 validated |

Reading:

- All 16 executions returned 175 rows that matched DuckDB, with `redis_status: ok`.
- Allocation fell by 16.4%, as in the in-process profile.
- The median fell by about 5%, from 2.751–2.781 s to 2.599–2.612 s. As above, this is one
  query at SF 0.1 on one shard, and it does not establish an SF1 latency gain.
- The plan in both builds is `parallel_streaming_star_join` over complete Flex candidates (32
  workers, 126 chunks, 4 dimensions, 2 read in parallel).
- The harness at main records only allowlisted plan fields, so these folders do not show
  `transient_rows`. One more folder, with this change's build and allowlist, recorded
  `transient_rows: true` for the same plan: 175 rows, 4 of 4 validated, 527.0 MB, median
  2.622 s.
- The QPF check after the last folder again reported 8.8.0, 4x active, 6 workers, `mnp`,
  one shard, Flex v2 and `search_on_bigstore`.

### Server restart during the second build's runs

During the second build's ABBA, the shard stopped answering at 20:34:58 UTC, while it
created a connection's Flex capability probe index. After 80 s of failed pings, `node_wd`
restarted the shard from AOF. The third and fourth harness folders of that sequence failed to
connect (EOF, then `LOADING`) and were discarded.

The probe is unchanged by this change. Every result above comes from sequences that started
after the restart and ran to completion. The third build's in-process runs, made right
after the restart, took about 4.1 s for main and 3.95 s for the change. The final sequence's
runs, made later, were back to about 2.77 s and 2.61 s. So no times are compared across the
restart.

## Unit checks

On the final tree, on macOS arm64 with Go 1.27.4:

- `gofmt -l .` printed nothing, and `go vet ./...` was clean.
- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: every package `ok`. In the root
  package, 1,192 top-level tests passed and 1,109 skipped. The skips are the integration
  tests, which need a Redis endpoint; they do not show Redis compatibility.
- The new tests run in that pass (`go/join_transient_rows_test.go`):
  - `TestStarScratchMatchesMergedRows`;
  - `TestStarScratchStoreChangeAndSinkError`;
  - `TestStarScratchAllocations`, which requires zero allocations for a scratch row, a batch's
    consumption and a recycled batch's refill;
  - `TestTransientParallelChunksMatchMapPages`;
  - `TestSelectStreamedJoinMatchesMaterialized`;
  - `TestSelectStreamedJoinErrorPrecedence`;
  - `TestStreamedJoinSelectRefusesNonLocalExpressions`.
- `-race` runs of `TestTransientParallel`, `TestStarScratch` and the existing `ParallelStar`
  tests were clean.
- `python3 -m unittest discover -s benchmarks/olap-release -p 'test_*.py'`: 195 tests `OK`,
  3 skipped.

## Integration

Fixture: a local disposable Redis Software 8.8.0 database (RAM, 3 shards) on macOS Docker,
in its own Compose project and ports. `software-setup.sh` verified 4x QPF, its Search
workers and routing before each run (`software_qpf_4x`). This is a correctness check, not a
benchmark.

Ordinary selection, the root package's tests whose names touch joins, scans, partitions,
candidates, directories, replies, subqueries, derived tables or the benchmark shapes (588
listed). It ran on `d03f342b`:

```bash
COMPOSE_PROJECT_NAME=adbc679 SOFTWARE_API_PORT=19679 SOFTWARE_DB_PORT=16679 \
  bash software-setup.sh --exec go test -count=1 -v -p 1 -timeout=60m \
  -run 'Snowflake|Star|Spill|Join|Demand|Dimension|Outer|Union|Parallel|Partition|Candidate|Delta|Directory|Scan|TPC|SSB|Semi|Cross|Sideways|Prefetch|Owned|Reply|Replies|Streamed|Transient|Derived|Subquery' .
```

Result: `ok` in 222 s. 493 top-level tests passed and none failed (1,106 passes including
subtests). `TestSQLSnowflakeJoinsManaged` reported transient rows for q7 (the serial
snowflake join), `dims` (the parallel fact reader with parallel dimensions) and `rows` (the
parallel exact-directory reader). It reported none for the aggregating q3 and q5. Each
query's rows matched the eager join and the streamed join materialized before its select
list. The 95 top-level skips were rerun as the snapshot selection below.

Snapshot selection: those 95 tests by exact name, on the same fixture with
`REDIS_SNAPSHOT_URI` set to it and `-race`, as CI's snapshot shards run. It ran after the
ordinary selection, never alongside it:

```bash
COMPOSE_PROJECT_NAME=adbc679 SOFTWARE_API_PORT=19679 SOFTWARE_DB_PORT=16679 \
  bash software-setup.sh --exec bash -c 'export REDIS_SNAPSHOT_URI="$REDIS_URI";
  exec go test -count=1 -v -p 1 -race -timeout=60m -run "$0" .' '^(TestLiveHashPartitionProcessHelper|…)$'
```

Result: `ok` in 64 s. 70 top-level tests passed (77 including subtests), with no failures and
no race reports. The other 25 still skipped:

- 5 Cluster API snapshot tests (`REDIS_SNAPSHOT_CLUSTER_URI`), not run;
- 2 reader lease model tests, which need the owned Software API gate;
- 2 owned-fixture gates (Search configuration changes, an unlimited standalone policy);
- 16 opt-in profiles and subprocess helpers.

### After merging main at e2080bcf

Main had added the fact-first read of a small keyed fact (`join_fact_first.go`). Its rows are
owned copies probed by the serial probe, so a derived select list now streams them as
transient rows as well. The merge kept both plan keys on the snowflake plan and added
`transient_rows` to the two fact-first plans that replace the streamed marker (the star plan
and the empty-fact plan). The merge was rechecked on a new fixture with the same project and
ports:

- Unit-only pass: every package `ok`.
- The ordinary selection above, with `FactFirst|KeyUnion|LongKey` added: `ok` in 177 s,
  499 top-level tests passed (1,120 passes including subtests), none failed and 96 skipped.
  In `TestSQLStreamedJoinSmallKeyedFactReadsFirst`, the five select-list queries that read
  the fact first (inner, left, snowflake, equality, empty) reported both `fact_first_rows`
  and `transient_rows`. The grouped star query kept map rows, as aggregates do, and the
  two queries that keep the streamed plan reported transient rows only. Every query's rows
  matched the eager join's.
- The 96 skipped tests as the snapshot selection with `-race`: `ok` in 63 s, 71 top-level
  tests passed (78 including subtests), no failures, no race reports. The other 25 still
  skipped, as in the earlier run. The 96th, `TestSnapshotIndexNotificationsBoundLongKeys`,
  was selected by the added `LongKey` term.

The Q9 profiles were not rerun after the merge. They ran on Flex, where the fact-first read
is off (`readFactFirst` returns at once).

## Limitations

- The profiles cover one query, TPC-H Q9, at SF 0.1 on a one-shard Flex database. No SF1 or
  multi-shard run was made. At SF1 the readers mostly wait on replies, so the latency change
  here is not evidence of an SF1 gain.
- The in-process GC share depends on `GOGC` and on the heap the process already holds. Both
  builds used the default `GOGC` and the same runner.
- The in-process runs were compared with each other by value hash. The harness validated its
  executions against DuckDB.
- Aggregates over a streamed join at the same level, and the derived table's own result rows
  (`memTable`), still use maps ([plan](plan.md#remaining)).
- The integration selection ran on a local RAM Redis Software fixture, not on Flex. The Flex
  candidate path with transient rows was exercised end to end by the 12 validated Q9 harness
  executions of this change's build (two ABBA folders and the confirmation folder).
- Only the selections above ran. The rest of the default Software suite and of the snapshot
  suite, the Cluster API fixture, the Flex REDIS_URI suite and the ADBC validation suite were
  not run. The Test and Flex REDIS_URI workflows run them on nightly schedules; a pull request
  that changes only Go sources does not trigger them.
