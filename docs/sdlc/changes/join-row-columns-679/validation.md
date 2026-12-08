# Validation

2026-12-08; base `b3157cec` (main); issue
[#679](https://github.com/redis/redis-adbc-driver/issues/679). See [intent](intent.md),
[spec](spec.md), [plan](plan.md).

## TPC-H Q9 on Redis Software Flex

Environment:

- **Host:** a dedicated EC2 m7gd.4xlarge (arm64, 16 vCPUs, Ubuntu 24.04, Docker 29.1.3,
  Go 1.27.4) in us-west-2. It ran nothing else. It was terminated, and its security group
  deleted, after the results were copied.
- **Server:** Redis Software 8.8.0 in Docker on the same host:
  - Flex v2 (`bigstore_version` 2, `search_on_bigstore`), 1 shard, 64 GiB with 8 GiB RAM;
  - AOF every second;
  - 4x QPF active, 6 Search workers, `mnp` routing and 32 connections, checked through the
    management API before and after the runs (`checks_failed: []`).
- **Client:** 4 CPUs (`taskset`, `GOMAXPROCS=4`), in the server's Linux network namespace
  (TLS to localhost, no published port).
- **Data:** TPC-H SF 0.1 managed tables (`adbc.redis.flex=true`), loaded once. Both builds
  read the same tables, and every folder passed the Flex compaction gate.
- **Builds:** `make build` of main `b3157cec` (`v0.0.34-84-gb3157cec`, library sha256
  `7e0a33d2…`) and of this change at `a96fbb56` (`v0.0.34-86-ga96fbb56`, `7f4d72f3…`).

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
  `bgsweep` and `bgscavenge`, over the whole process.

**All 20 runs returned the same 175 rows (value hash `435428953f8f2f88`).**

| per run (5 runs per process) | main, 1st | change, 1st | change, 2nd | main, 2nd |
|---|---:|---:|---:|---:|
| allocated | 779.5–790.8 MB | 618.3–630.2 MB | 618.4–630.4 MB | 779.4–791.7 MB |
| mallocs | 11.48–11.53M | 8.56–8.61M | 8.56–8.61M | 11.48–11.53M |
| GC CPU (mean) | 0.585 s | 0.216 s | 0.232 s | 0.606 s |
| GC share, `runtime/metrics` | 19.3–26.1% (mean 22.8%) | 10.9–12.0% (11.5%) | 11.3–12.6% (11.8%) | 21.0–26.5% (24.4%) |
| GC cycles | 12–18 | 19–26 | 18–26 | 12–19 |
| run time (median) | 3.03–3.09 s (3.044) | 2.83–2.94 s (2.847) | 2.83–2.89 s (2.841) | 3.00–3.07 s (3.033) |

| per process | main, 1st | change, 1st | change, 2nd | main, 2nd |
|---|---:|---:|---:|---:|
| CPU samples | 14.33 s | 10.49 s | 10.63 s | 14.34 s |
| GC samples (pprof GC share) | 3.40 s (23.7%) | 1.40 s (13.3%) | 1.47 s (13.8%) | 3.62 s (25.2%) |

In the change's processes, `gcAssistAlloc` fell below pprof's 0.05 s node cutoff, so it is not
counted there. It was 0.34–0.39 s on main.

Reading:

- Allocation per run fell by 20.6% (about 161 MB), and mallocs by 25.4%.
- GC CPU per run fell by about 62%. The GC share roughly halved, from 22.8–24.4% to
  11.5–11.8% by `runtime/metrics` and from 23.7–25.2% to 13.3–13.8% by pprof.
- Each GC cycle got cheaper: retained dimension columns are pointer-free, so the live heap
  that each cycle marks is smaller. The collector ran more cycles, because the smaller live
  heap reaches its next goal sooner. Heap in use after a run was 197–293 MB here and
  256–469 MB on main.
- In-process run time fell by 6.5% (median), with no overlap between the builds' ranges.
  This covers one query at SF 0.1 on one shard. It does not show an SF1 latency gain, where
  the readers mostly wait on replies.

Allocation sites (`alloc_space`, the first process of each build, five runs; process totals
3.64 GB on main and 2.99 GB here):

| site | main | this change |
|---|---:|---:|
| `hashReplyLayout.decodeInto` (decoded values) | 0.90 GB | 0.22 GB |
| `scanIter.rowMap` (row maps) | 0.20 GB | 0.16 GB |
| dimension retention: `streamJoinPages` bucket keys and slices | 0.19 GB | — |
| dimension retention: `storedCol.put` and `starDimRows.link` | — | 0.21 GB |
| dimension columns copied into output rows (`ownedRow` on main, `colStore.copyRow` here) | 0.24 GB | 0.25 GB |

The remaining decoded values and row maps are the fact rows, which stay maps. go-redis reply
parsing and HMGET command construction (`NewSliceCmd`, `queueHashFetchCommands`,
`readSlice`, `ReadReply`) are unchanged.

An earlier build of this change, `48a8dc6c`, kept its free list per scan iterator. Its ABBA
profile gave the same GC share (12.3–14.3% per run, against 20.0–25.5% on main), but
allocation did not fall: 779.9–792.0 MB against 779.5–791.7 MB on main. The profile showed
`decodeInto` still allocating 0.89 GB, because each Flex candidate chunk is a single page and
no iterator ever reused a map. The row pool now spans each worker's scans.

### Release harness

Method:

- `benchmarks/olap-release/run.py tpch --scale-factor 0.1 --reuse-loaded --query 9`, on the
  same host and tables, in ABBA order: main, change, change, main.
- Each run used a fresh output folder. A `--load-only --reuse-loaded` setup first recounted
  the tables and passed the Flex compaction gate.
- The harness's single-query protocol is one warm-up and three timed executions in fresh
  processes. Every execution is validated against DuckDB in a separate process.
- Allocation is the warm-up execution's `process_allocated_bytes_during_execute`.

| | main, 1st | change, 1st | change, 2nd | main, 2nd |
|---|---:|---:|---:|---:|
| timed executions | 3.012, 3.043, 3.061 s | 2.836, 2.817, 2.818 s | 2.822, 2.838, 2.831 s | 3.132, 3.064, 3.048 s |
| median | 3.043 s | 2.818 s | 2.831 s | 3.064 s |
| allocated (warm-up) | 791.3 MB | 630.5 MB | 630.3 MB | 791.5 MB |
| result | 175 rows, 4 of 4 validated | 175 rows, 4 of 4 validated | 175 rows, 4 of 4 validated | 175 rows, 4 of 4 validated |

Reading:

- All 16 executions returned 175 rows that matched DuckDB, with `redis_status: ok`.
- Allocation fell by 20.3%, as in the in-process profile.
- A main smoke run before the ABBA folders, on the same host, had a 2.999 s median and
  allocated 791.2 MB; all 4 of its executions validated.
- The median fell by 7.5%, from 3.043–3.064 s to 2.818–2.831 s. As above, this is one query
  at SF 0.1 on one shard, and it does not establish an SF1 latency gain.
- The QPF check after the last folder again reported 8.8.0, 4x active, 6 workers, `mnp`,
  32 connections and one shard, with `checks_failed: []`.

## Unit checks

On the final tree (`a96fbb56` plus these records), on macOS arm64 with Go 1.27.4:

- `gofmt -l .` printed nothing, and `go vet ./...` was clean.
- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: every package `ok`. In the root
  package, 1,179 top-level tests passed and 1,108 skipped. The skips are the integration
  tests, which need a Redis endpoint; they do not show Redis compatibility.
- The new tests run in that pass: `join_dim_rows_test.go` and `scan_transient_rows_test.go`.
  So do the existing probe, demand, outer-join and parallel tests, which now build their
  dimensions through `starDimRowsFromBuckets`.

## Integration

Fixture: a local disposable Redis Software 8.8.0 database (RAM, 3 shards) on macOS Docker,
in its own Compose project and ports. `software-setup.sh` verified 4x QPF, its Search
workers and routing before each run (`software_qpf_4x`). This is a correctness check, not a
benchmark.

Ordinary selection, the root package's tests whose names touch joins, scans, partitions,
candidates, directories, replies or the benchmark shapes (565 listed; one run):

```bash
COMPOSE_PROJECT_NAME=adbc679 SOFTWARE_API_PORT=19479 SOFTWARE_DB_PORT=16479 \
  bash software-setup.sh --exec go test -count=1 -v -p 1 -timeout=60m \
  -run 'Snowflake|Star|Spill|Join|Demand|Dimension|Outer|Union|Parallel|Partition|Candidate|Delta|Directory|Scan|TPC|SSB|Semi|Cross|Sideways|Prefetch|Owned|Reply|Replies' .
```

Result: `ok` in 710 s. 471 top-level tests passed and none failed (1,060 passes including
subtests). The 95 top-level skips are:

- 70 snapshot tests, which need `REDIS_SNAPSHOT_URI` and ran separately (below);
- 5 Cluster API snapshot tests (`REDIS_SNAPSHOT_CLUSTER_URI`), not run;
- 20 opt-in profiles, subprocess helpers and owned-fixture gates.

Snapshot selection: the 70 skipped snapshot tests, by exact name, on the same fixture with
`REDIS_SNAPSHOT_URI` set to it and `-race`, as CI's snapshot shards run. It ran after the
ordinary selection, never alongside it:

```bash
COMPOSE_PROJECT_NAME=adbc679 SOFTWARE_API_PORT=19479 SOFTWARE_DB_PORT=16479 \
  bash software-setup.sh --exec bash -c 'export REDIS_SNAPSHOT_URI="$REDIS_URI";
  exec go test -count=1 -v -p 1 -race -timeout=60m -run "^(TestLiveSchemaPartitions|…)$" .'
```

Result: `ok` in 62 s. All 70 top-level tests passed (77 including subtests), with no skips and
no race reports. They include `TestManagedCandidatePagesBoundedAndComplete`,
`TestManagedDirectoryPagesRetainTail`, `TestSnapshotCandidatesFilterBeforeHashFetch`,
`TestSnapshotJoinsViewsDDLAndCatalogs` and `TestSnapshotLookupJoinUsesVisibleCandidates`.

## Limitations

- The profiles cover one query, TPC-H Q9, at SF 0.1 on a one-shard Flex database. No SF1 or
  multi-shard run was made. At SF1 the readers mostly wait on replies, so the latency change
  here is not evidence of an SF1 gain.
- The in-process GC share depends on `GOGC` and on the heap the process already holds. Both
  builds used the default `GOGC` and the same runner.
- Fact rows and join output rows are still maps. Copying dimension columns into each output
  map is now the largest join-side allocation ([plan](plan.md#remaining)).
- The integration selection ran on a local RAM Redis Software fixture, not on Flex. The Flex
  read paths were exercised end to end by the 16 validated Q9 executions above.
- Only the selections above ran. The rest of the default Software suite and of the snapshot
  suite, the Cluster API fixture, the Flex REDIS_URI suite and the ADBC validation suite were
  not run. The Test and Flex REDIS_URI workflows run them on nightly schedules; a pull
  request that changes only Go sources does not trigger them. An earlier full default suite run,
  started before the row-pool edits, was stopped at 282 passes and no failures and is not
  counted here.
