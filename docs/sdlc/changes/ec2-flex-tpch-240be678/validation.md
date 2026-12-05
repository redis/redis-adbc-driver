# Validation

2026-12-05 (UTC). Driver: main `240be678`. Harness: `benchmarks/olap-release` at the same commit, unchanged. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.** On Software Flex v2 with Search on disk, on a newly loaded database whose indexes passed the compaction gate without any rewrite, 19 of 22 TPC-H SF1 queries validated. Q1, Q4 and Q18 timed out in the warm-up under the 60 s statement deadline (`TIMEOUT … SQLSTATE: 57014`), and timed out again when rerun right after the pass.

| Validated | Timed out | Median of validated medians | 90th percentile | Slowest validated median | Slowest timed run | Client OOM kills |
|---:|---:|---:|---:|---|---:|---:|
| **19 / 22** | 3 | 6.50 s | 38.80 s | Q21 44.00 s | 44.43 s | 0 |

- Each validated query had one warm-up and three fully fetched timed runs, each validated against native DuckDB. No run was repeated or discarded. The 90th percentile is the nearest-rank value of the validated medians.
- **Newly validated** against the [`681dcd68` pass](../ec2-flex-suites/validation.md#sf1): Q3, Q5, Q9, Q10 and Q21.
- The query records are in [`results/sf1-flex-ec2-240be678`](../../../../benchmarks/olap-release/results/sf1-flex-ec2-240be678/README.md).

## Deployment

- **Host:** one EC2 `m7gd.4xlarge` in `us-west-2`: 16 vCPUs (Graviton3), 61 GiB reported memory, Ubuntu 24.04 (kernel `7.0.0-1018-aws`), Docker 29. As in [ec2-flex-suites](../ec2-flex-suites/validation.md#deployment), Docker's data-root, its containerd image store and the Flex flash path are on the local NVMe instance store.
  - The host was one of a fleet with one host per TPC-H workstream. Its own workstream (Q21, #818) had finished before this run, and nothing else ran on it during the load, the pass and the rerun.
- **Server:** the fleet's fixture container, image `redislabs/redis@sha256:679d117a56fc26cf94a394e2c2e619a51235b109254b189ae65f9da499b293e6` (the image of the earlier records), 20 GiB container limit without swap.
  - The host's earlier database, which had the 20,000-row `lineitem` rewrite, was deleted. A new one was created with `go/flex-setup.sh`.
  - That script and `go/compose.yaml` were the fleet's copies from main `42ef6b47`. Up to `240be678` they changed only to refuse another checkout's fixture and to allow another container name, neither of which changes the database.
  - Database: Redis 8.8.0, `bigstore_version` 2, `search_on_bigstore`, 1 shard, 64 GiB with an 8 GiB RAM tier, `noeviction`, TLS.
  - Set through the management API before loading: Search disk settings 8% / 2% / 3 MiB and AOF every second. `search-fork-gc-clean-threshold` 100 and `search-fork-gc-run-interval` 30 were the defaults.
- **Client:** `adbc-olap-release-client:20261123`, rebuilt on the host from `python:3.14.10-slim-bookworm` with the [ec2-flex-suites](../ec2-flex-suites/validation.md#deployment) pins (DuckDB 2.0.1, PyArrow 26.0.1, ADBC driver manager 1.13.0, `redis-py` 8.1.0). It has main's Python package at `240be678` (0.1.0), installed without dependencies.
  - 4 CPUs and 8 GiB without swap, `--network container:redis-adbc-flex`.
  - Route: a Linux client in the server container's network namespace, TLS to localhost. No published port, no macOS host.
  - 4 client threads and a shared client cgroup (no `worker_memory_limit_bytes`).
- **Driver:** `make build` on the host (Go 1.27.4), from a `git archive` of `240be678`, version `v0.0.32-202-g240be678`, SHA-256 `669f9a58cc1e9e2e9af3a5005248bdd233066f7a27a4eea6ca08c3e0ac938e6b`. Every record's `driver_library` and `driver_info` match it.
- **Data:** the TPC-H source's SHA-256 was checked on the host before loading. The exported SQL hashes in `queries.sha256` match the `681dcd68` set exactly, in both the pass and the rerun.

### Flex mode

`adbc.redis.flex` was unset, so each connection ran the default `auto` detection. As in [ec2-flex-suites](../ec2-flex-suites/validation.md#flex-mode), every connection must have used Flex mode: every table loaded with its index on Search on disk, which refuses the SORTABLE fields of default mode, and every query connection read tables that default mode refuses.

### QPF

Each management-API check reported active 4x QPF, 6 Search workers, `mnp`, 32 connections, 1 shard, 64 GiB / 8 GiB, AOF every second, the Search disk settings above and the default GC settings, with no failed check.

| Check | Time (2026-12-05, UTC) |
|---|---|
| After database creation, before loading | 01:37:49 |
| After the load | 02:13:06 |
| Before the pass | 02:21:11 |
| After the pass | 02:41:06 |
| Before the rerun | 02:44:55 |
| After the rerun | 02:48:00 |

## Timeline

All times 2026-12-05, UTC. The database held only TPC-H, so no index was unmatched.

| Step | Time |
|---|---|
| Library built | 01:37:15–01:37:27 |
| Earlier database deleted, new database created and verified | 01:37:27–01:37:49 |
| Load (`run.py --load-only`) | 01:37:49–02:13:05 |
| Gate polls, once a minute | 02:13:07–02:21:11, 9 polls |
| Pass (`supervise.py --reuse-loaded`), exit 0 | 02:21:12–02:41:05 |
| Rerun of Q1, Q4 and Q18 | 02:44:55–02:48:00 |

- **Load:** every table's ingested row count matched its source: `lineitem` 6,001,215 rows in 1,381.6 s, `orders` 1,500,000 in 634.1 s, `partsupp` 800,000 in 62.3 s, `part` 200,000 in 18.2 s, `customer` 150,000 in 15.8 s, `supplier` 10,000 in 0.9 s, `nation` and `region` under 0.1 s each. The loader was stopped once its own gate wait started, as in [ec2-flex-suites](../ec2-flex-suites/validation.md#commands). Every later run recounted every table before its gate.
- **Load time:** 35 minutes, against 19 minutes for the `681dcd68` load on another host. This build adds #834's TAG mirror fields and #821's wait for a GC cycle on the two tables over 1M rows. How the extra time divides between them was not measured.

### Compaction gate

No row was written outside the driver at any point.

| Index | Documents | First poll, 02:13:07 | Last poll, 02:21:11 |
|---|---:|---|---|
| `lineitem` | 6,001,215 | compacted, 2 cycles, at most 221,950 keys per NUMERIC field | same |
| `orders` | 1,500,000 | compacted, 1 cycle, at most 146,203 | same |
| `partsupp` | 800,000 | no cycle yet | compacted, 1 cycle, at most 71,826 |
| `part` | 200,000 | no cycle yet | compacted, 1 cycle, at most 14,797 |
| `customer` | 150,000 | compacted, 1 cycle, at most 10,299 | same |
| `supplier` | 10,000 | exempt (uncompacted, at most 10,000 docs) | same |
| `nation`, `region` | 25, 5 | below the GC threshold (100 docs) | same |

The pass's gate passed at its first poll. It was rechecked before every query of the pass and the rerun, and every recheck passed.

## Against the `681dcd68` pass

This is not a controlled comparison:
- **Fixture:** the `681dcd68` pass ran on a `lineitem` index with a 20,000-row `l_orderkey` rewrite ([ec2-flex-suites](../ec2-flex-suites/validation.md#rewrite-before-pass-3)). In later single-query measurements on the fleet, that rewrite left `lineitem` Search reads 3–19× slower than on a fixture that compacted on its own. This fixture had no rewrite.
- **Host and build:** another host of the same type, and a library built with `make build` rather than `go/build-linux.sh`.

So each change below combines driver changes with that fixture difference.

| Query | Issue | `681dcd68`, EC2 (2026-12-04) | `240be678`, EC2 (2026-12-05) |
|---|---|---|---|
| Q1 | #636 | timeout in warm-up | timeout in warm-up |
| Q2 | | 32.50 s | 38.80 s |
| Q3 | #636 | timeout in warm-up | 7.42 s |
| Q4 | #636 | timeout in warm-up | timeout in warm-up |
| Q5 | #636 | timeout in warm-up | 6.87 s |
| Q6 | | 5.84 s | 5.93 s |
| Q7 | #636 | 18.65 s | 5.30 s |
| Q8 | #636 | 22.16 s | 4.05 s |
| Q9 | #636 | timeout in warm-up | 25.11 s |
| Q10 | #658 | timeout in warm-up | 6.50 s |
| Q11 | | 1.64 s | 1.28 s |
| Q12 | #658 | 15.14 s | 15.95 s |
| Q13 | #658 | 18.46 s | 18.87 s |
| Q14 | #658 | 2.84 s | 3.05 s |
| Q15 | #717 | 4.52 s | 5.41 s |
| Q16 | | 9.92 s | 3.78 s |
| Q17 | | 17.01 s | 775 ms |
| Q18 | #636 | timeout in warm-up | timeout in warm-up |
| Q19 | #636 | 4.82 s | 4.57 s |
| Q20 | #658 | 50.27 s | 14.92 s |
| Q21 | #636 | timeout in warm-up | 44.00 s |
| Q22 | | 18.36 s | 14.55 s |

- **Much faster:** Q7, Q8, Q16, Q17, Q20 and Q22.
- **Slower:** Q2, 32.50 s → 38.80 s. #833 added join-reader window counts that Q2's correlated subquery repeated in every correlated run; [#846](https://github.com/redis/redis-adbc-driver/pull/846), merged after `240be678`, skips them. Q15 went from 4.52 s to 5.41 s; its cause was not investigated.
- **Native DuckDB** medians were within 2 ms of the `681dcd68` pass for every query, from the same sources and client image pins.

## Q1, Q4 and Q18

Warm-up execution diagnostics, pass and rerun:

| Query | Plan | Rows processed at 60 s (pass / rerun) | Redis commands (pass / rerun) | Round-trip time per command (pass / rerun) |
|---|---|---:|---:|---:|
| Q1 | `partitioned_exact`; the row-ID window proof (#819) refused its candidates as over budget | 2,769,152 / 1,994,752 | 2,788,148 / 2,007,635 | 0.63 / 0.89 ms |
| Q4 | `select_scan`, grant 32 (#822) | 3,994,112 / 4,280,576 | 4,016,569 / 4,303,915 | 0.45 / 0.44 ms |
| Q18 | `partitioned_exact` | 5,220,848 / 5,380,592 | 5,293,728 / 5,446,315 | 0.35 / 0.32 ms |

Round-trip time per command is the recorded `redis_round_trip_worker_seconds` divided by `redis_commands`. All three must read all of `lineitem`, each issued about one Redis command per processed row, and each had a worker grant of 32.
- **Likely a cold RAM tier.** Corrected 2026-12-05: this record first said a cold RAM tier was ruled out, which the evidence below doesn't support.
  - Q1 ran first in the pass, 8 minutes after the load, and read 46,000 rows/s. In [#819's record](../flex-aggregate-window-counts/validation.md), main's first, cold Q1 run read about 42,000 rows/s, and Q1 with `lineitem` warm about 150,000 rows/s.
  - [#822's record](../flex-parallel-semijoin-build/validation.md#q18-finding) measured Q18's full `lineitem` read at about 6.5 µs per row warm and 28 µs cold. Here Q18 ran at 11.5 µs per row and Q4 at 15.0 µs.
  - The rerun doesn't show that `lineitem` was in the RAM tier: each query stops at the deadline, and the pass's other queries read other tables in between.
  - Tracked in [#851](https://github.com/redis/redis-adbc-driver/issues/851), [#852](https://github.com/redis/redis-adbc-driver/issues/852) and [#853](https://github.com/redis/redis-adbc-driver/issues/853).
- **The flash tier grew during the pass:** the tier sampler counted 5.72M objects on flash before Q1, 7.59M before Q22 and 7.66M–7.71M in the rerun. RAM held 7.08M–7.71M objects throughout.
- **Single-host measurements were faster:** in their own validation, on other fleet hosts with the older fixture, Q1 took about 41 s ([#819](https://github.com/redis/redis-adbc-driver/pull/819), on a host whose `lineitem` had the rewrite), Q4 38 s and Q18 45 s warm ([#822](https://github.com/redis/redis-adbc-driver/pull/822)). Each of those ran after earlier runs had read `lineitem` in full or in part, which moves its rows into the RAM tier.

## Commands

On the host, in the client container described above (`/private` is the private profile):

```sh
python run.py tpch --scale-factor 1 --private /private --output /work/results/load --load-only
python supervise.py tpch --scale-factor 1 --private /private --output /work/results/full-240be678 --reuse-loaded
```

The rerun prepared a new output directory, then ran each query with the harness's single-query protocol:

```sh
python run.py tpch --scale-factor 1 --private /private --output /work/results/rerun --reuse-loaded --load-only
python run.py tpch --scale-factor 1 --private /private --output /work/results/rerun --reuse-loaded --query 1   # then 4, then 18
```

Every command exited 0, apart from the load, which was stopped as described above.

## Not established

- **`lineitem`'s RAM-tier residency** when Q1, Q4 and Q18 ran: the tier sampler records totals for the database, not per table. A cold tier is the likely cause of their timeouts, not a measured one.
- **Driver changes against the fixture difference:** how much of each change from the `681dcd68` pass comes from the driver and how much from the rewrite on that pass's `lineitem`.
- **Later changes:** #835, #846 and #847 merged after `240be678` and are not measured here.
- **Variance:** one pass and one rerun on one host, no cold-cache series.
- **The load time split** between #834's mirror fields and #821's GC wait ([#854](https://github.com/redis/redis-adbc-driver/issues/854)).
- **DuckDB over Redis ADBC:** not run.
- **Review:** human review is pending.

## Cost and ownership

Owned by this session: a fleet of eight EC2 hosts launched on 2026-12-04 at 16:35Z for the TPC-H workstreams (seven `m7gd.4xlarge`, one per workstream, and an SSH jump host), and their security group. All carried the naming and ownership tags that company policy requires, set in the creation requests.

- **Cost:** about 11.1 hours per host, about $67 for the fleet. This run's host accounts for about $9.50 of that, shared with its Q21 workstream.
- **Teardown:** every host was terminated with its root volume, and the security group was deleted afterwards. No instance, security group, volume or Elastic IP remained.
- **Kept locally, not in the repository:** the load, gate and rerun logs and the host's console output.
