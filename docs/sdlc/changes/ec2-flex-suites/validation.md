# Validation

2026-12-04 (UTC). Driver: main `681dcd68`. Harness: `benchmarks/olap-release` at the same commit, unchanged. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result at SF 0.1.** On Software Flex v2 with Search on disk, one EC2 host per suite, every query of the three suites validated on one build:

| Suite | Validated | Median of query medians | 90th percentile | Slowest median | Slowest timed run | Client OOM kills |
|---|---:|---:|---:|---|---:|---:|
| TPC-H | **22 / 22** | 1.71 s | 6.47 s | Q8 11.39 s | 11.48 s | 0 |
| SSB | **13 / 13** | 0.37 s | 4.04 s | Q4.2 4.29 s | 4.30 s | 0 |
| TPC-DS | **99 / 99** | 0.85 s | 3.89 s | Q14 7.93 s | 7.96 s | 0 |

- Each query had one warm-up and three timed runs under the 60 s statement deadline, every result fully fetched and validated against native DuckDB. Nothing timed out, was killed or failed validation, and no run was repeated or discarded. The 90th percentile is the nearest-rank value of the query medians.
- **Empty answers:** the same 16 queries as in the [local SF 0.1 record](../sf01-flex-suites/validation.md) return 0 rows from both engines. They are SSB Q3.3 and Q3.4, and TPC-DS Q8, Q24, Q25, Q37, Q41, Q44, Q54, Q58, Q64, Q65, Q82, Q85, Q91 and Q93.
- **SF1:** SSB 12 / 13, TPC-H 14 / 22 and TPC-DS 89 / 99 validated, every failure a warm-up timeout. TPC-H and TPC-DS needed a manual rewrite of unchanged rows before their indexes passed the compaction gate; see [SF1](#sf1).

The query records are in [`results/sf01-flex-ec2-681dcd68`](../../../../benchmarks/olap-release/results/sf01-flex-ec2-681dcd68/README.md).

## Deployment

- **Hosts:** three EC2 `m7gd.4xlarge` instances in one availability zone of `us-west-2`, one per suite. Each has 16 vCPUs (Graviton3, Neoverse-V1), 61 GiB reported memory and a 64 GiB gp3 root volume, and runs Ubuntu 24.04.5 LTS (kernel `7.0.0-1018-aws`) with Docker 29.1.3. Docker's data-root, its containerd image store and the Flex flash path are on the local NVMe instance store (ext4, `noatime`). Each suite ran alone on its host.
- **Network:** SSH only, from the developer's address and from inside the hosts' security group. No Redis or management port was reachable from outside a host.
- **Server:** per host, a fixture from `go/flex-setup.sh` with image `redislabs/redis@sha256:679d117a56fc26cf94a394e2c2e619a51235b109254b189ae65f9da499b293e6`, the image of the local records. The container limit was 20 GiB without swap and no CPU limit.
  - Database: Redis 8.8.0, `bigstore_version` 2, `search_on_bigstore`, 1 shard, 64 GiB with an 8 GiB RAM tier, `noeviction`, TLS.
  - Set through the management API before loading: Search disk settings 8% / 2% / 3 MiB and AOF every second. `search-fork-gc-clean-threshold` 100 and `search-fork-gc-run-interval` 30 were the defaults.
- **Client:** per host, `adbc-olap-release-client:20261123`, built there from `python:3.14.10-slim-bookworm`.
  - Pinned packages: DuckDB 2.0.1, PyArrow 26.0.1, ADBC driver manager 1.13.0 and `redis-py` 8.1.0. DuckDB's `tpch` and `tpcds` extensions are installed at build time. Main's Python package at `681dcd68` (0.1.0) is installed without dependencies.
  - The three builds have different image IDs: SSB `5abff91ec558`, TPC-H `cd61e72026d6`, TPC-DS `10c9027ae0f6`.
  - The container had 4 CPUs and 8 GiB without swap, and ran with `--network container:redis-adbc-flex`.
  - Route: a Linux client in the server container's network namespace, TLS to localhost. No published port, no macOS host.
  - 4 client threads and a shared client cgroup (no `worker_memory_limit_bytes`).
- **Driver:** `go/build-linux.sh arm64 v0.0.32-113-g681dcd68` in `redis-adbc-linux-builder:1.27.4-arm64`, from a `git archive` of `681dcd68`. SHA-256 `5fcc1319749408152d69d3c6f02cdb54a162addc58d316bea726beff87cf9111` on all three hosts. It was loaded through `REDIS_ADBC_LIBRARY`, and every record's `driver_library` and `driver_info` (`v0.0.32-113-g681dcd68`) match it.
- **Data:** source SHA-256s are in each result set's `sources.sha256`, and they were rechecked on each host before loading. Each suite's exported SQL hashes are in its `queries.sha256` and match the local records' exactly.

### Flex mode

`adbc.redis.flex` was unset, so each connection ran the default `auto` detection. The harness does not record which mode a connection chose. Every connection must have used Flex mode, because:
- In default mode the driver creates NUMERIC and TAG attributes as SORTABLE, and Search on disk refuses SORTABLE fields. Every table loaded with its index.
- Default mode refuses tables created in Flex mode (`table … was created in Flex mode`). Every query connection read them. The SF1 failures were deadline timeouts, not refusals.

### QPF

On every host, each management-API check reported active 4x QPF, 6 Search workers, `mnp`, 32 connections, 1 shard, 64 GiB / 8 GiB, AOF every second and the Search disk settings above, with no failed check. At SF 0.1, checks ran before loading, before timing and after timing; SF1's are [listed with its results](#qpf-at-sf1). The earlier checks on each host came from attempts that stopped before loading any row ([below](#setup-corrections)).

| Host | Checks (2026-12-04, UTC) |
|---|---|
| SSB | 00:18:37, 00:20:36, 00:21:56, 00:30:27 |
| TPC-H | 00:18:33, 00:20:34, 00:21:45, 00:23:26, 00:36:39 |
| TPC-DS | 00:18:30, 00:20:33, 00:21:43, 00:23:49, 00:45:07 |

### Setup corrections

All of these were fixed before any row was loaded. None changed the driver or the harness.
- **Flash capacity:** database creation first failed with `insufficient_resources`. Docker 29 keeps container filesystems in the containerd image store (`/var/lib/containerd`), not under its data-root, so Redis Software saw only the root volume's space. `/var/lib/containerd` was moved to the NVMe store and bind-mounted back; the container then saw the instance store.
- **Client image:** the first image resolved package versions afresh and could not open the DuckDB sources. It was rebuilt with the local image's exact package pins.
- **Driver package:** `run.py` imports `adbc_driver_redis.dbapi`, so main's Python package was added to the image.
- **DuckDB extensions:** `prepare()` loads the `tpch` and `tpcds` extensions, so they are installed at build time.
- **SSH access:** one host stopped accepting SSH from the developer's network. It was replaced with an identical host before any suite ran. Later sessions used one SSH connection to one host and reached the other two from inside the security group.

## SF 0.1

### Timeline

Each database held one suite, so no index was unmatched.

| Suite | Load (2026-12-04, UTC) | Gate, then timing | Gate wait |
|---|---|---|---:|
| SSB | 00:20:36–00:21:56 | 00:21:56–00:30:27 | 435 s, 30 polls |
| TPC-H | 00:21:45–00:23:25 | 00:23:26–00:36:39 | 510 s, 35 polls |
| TPC-DS | 00:21:43–00:23:49 | 00:23:49–00:45:07 | 556 s, 38 polls |

### Compaction gate

Before every query the gate was rechecked, and every recheck passed.

| Suite | Compacted | Exempt (uncompacted, at most 10,000 docs) | Below the GC threshold (100 docs) |
|---|---|---|---|
| TPC-H | customer, lineitem, orders, part, partsupp | supplier (1,000) | nation, region |
| SSB | lineorder, part | customer (3,000), date_ (2,556), supplier (200) | — |
| TPC-DS | catalog_page, catalog_returns, catalog_sales, customer, customer_demographics, date_dim, inventory, store_returns, store_sales, time_dim, web_sales | customer_address (5,000), household_demographics (7,200), item (1,800), web_returns (7,061) | call_center, income_band, promotion, reason, ship_mode, store, warehouse, web_page, web_site |

The exempt indexes are the same eight as in the [local record](../sf01-flex-suites/validation.md#small-indexes-without-a-first-cycle), again without a first disk GC cycle. Each `FT.CREATE` time comes from the shard log's "Successfully created index" lines, matched to its table by the gate's own field rule.

### Against the local SF 0.1 record

This is not a controlled comparison: the host, client route, driver build and connection profile all differ. The local record has no per-query execution diagnostics, so its plans can't be compared.
- **Host factor:** native DuckDB, with the same 4 CPUs and sources, had median per-query ratios (EC2 / local) of 2.42 for SSB, 2.54 for TPC-H and 2.56 for TPC-DS. Redis ADBC's median ratios were 2.24, 2.07 and 2.19.
- **Far above that factor:**
  - TPC-H Q8 went from 0.76 s to 11.39 s, 15×. The warm-up's diagnostics show a streaming snowflake join with 14,193 Redis commands and 25.4 worker-seconds of round trips in 11.4 s, with a grant of 32 workers.
  - SSB Q4.2 went from 0.32 s to 4.29 s, 13×, and Q4.1 from 0.36 s to 4.04 s, 11×.
- **Far below it:** TPC-H Q20 went from 7.14 s to 1.05 s, Q15 from 1.60 s to 0.41 s, and TPC-DS Q93 from 1.07 s to 0.10 s.
- **Not established:** whether the outliers come from driver changes between `a15b1e5c` and `681dcd68`, from the `auto` profile, or from the host.

### Results

The per-query tables are in the [results README](../../../../benchmarks/olap-release/results/sf01-flex-ec2-681dcd68/README.md). TPC-DS distribution of the 99 medians: 12 below 0.1 s, 43 from 0.1 to 1 s, 30 from 1 to 3 s, 14 from 3 to 8 s.

## SF1

Started 00:50Z on a newly created database on each host (`FRESH_DB=1`), after every SF 0.1 record validated.

**Result at SF1.** Every query of the three suites has a record from one build. SSB validated 12 / 13, TPC-H 14 / 22 and TPC-DS 89 / 99. Every failure was the 60 s statement deadline in the warm-up (`TIMEOUT … SQLSTATE: 57014`); there were no client OOM kills and no DuckDB failures.

| Suite | Validated | Timed out | Median of validated medians | 90th percentile | Slowest validated median | Slowest timed run | Client OOM kills |
|---|---:|---:|---:|---:|---|---:|---:|
| SSB | **12 / 13** | 1 | 7.49 s | 25.54 s | Q4.1 51.95 s | 52.31 s | 0 |
| TPC-H | **14 / 22** | 8 | 16.07 s | 32.50 s | Q20 50.27 s | 52.66 s | 0 |
| TPC-DS | **89 / 99** | 10 | 5.32 s | 20.64 s | Q29 44.95 s | 44.98 s | 0 |

- Each validated query had one warm-up and three fully fetched timed runs, each validated against native DuckDB. No run was repeated or discarded within a pass. The 90th percentile is the nearest-rank value of the validated medians.
- **Timed out:** SSB Q3.1; TPC-H Q1, Q3, Q4, Q5, Q9, Q10, Q18 and Q21; TPC-DS Q2, Q4, Q14, Q22, Q23, Q35, Q51, Q64, Q72 and Q76. The message says where the deadline hit, for example `failed to read rows`, `failed complete snapshot candidate read`, `failed to read snapshot row directory` or `failed to validate statement snapshot`.
- **SSB** ran in its first pass. Q3.1 is tracked in [#801](https://github.com/redis/redis-adbc-driver/issues/801); it validated at 27.17 s in the [local SF1 record](../sf1-flex-suites/validation.md).
- **TPC-H and TPC-DS** timed no query in their first two passes: the [compaction gate](#compaction-gate-refusals) refused one index each. A third pass on the same load ran after a manual rewrite of 20,000 unchanged rows in each of those indexes ([below](#rewrite-before-pass-3)). That rewrite is outside the harness protocol.

### Timeline

All times 2026-12-04, UTC. Each database held one suite, so no index was unmatched.

| Suite | Load | Pass 1 | Pass 2 | Rewrite | Pass 3 |
|---|---|---|---|---|---|
| SSB | 00:50:25–01:05:11 | 01:05:12–01:24:49; gate 510 s, 35 polls | — | — | — |
| TPC-H | 00:50:23–01:09:34 | 01:09:34–01:24:35, refused | 01:39:44–01:54:45, refused | 100 rows 03:35:17; 20,000 rows 04:21:34–04:21:46 | 04:26:46–04:50:48; gate first poll |
| TPC-DS | 00:50:20–01:22:21 | 01:22:22–01:37:23, refused | 01:39:44–01:54:46, refused | 100 rows 03:59:12; 20,000 rows 04:21:35–04:21:47 | 04:26:49–05:34:40; gate first poll |

Every pass ran `supervise.py --reuse-loaded`, which recounts every table before the gate. No pass reloaded data.

### Compaction gate refusals

Each refused pass waited the gate's full 900 s and stopped with `Flex Search indexes not compacted after 900.0 s; refusing to time`:
- **TPC-H:** `lineitem` (6,001,215 documents). It had had one disk GC cycle, and `disk_num_keys` still equalled `num_docs` on every NUMERIC field. Every other index was compacted or below the GC threshold.
- **TPC-DS:** `inventory` (11,745,000 documents), in the same state (11,158,087 keys on its field with NULLs). Every other index was compacted, below the GC threshold or exempt (`household_demographics`, `promotion`).

What the server logs show for both indexes:
- The one cycle ran right after indexing finished: 01:05:20–01:05:36 for `lineitem`, 01:12:32–01:12:40 for `inventory`. Every column family's full compaction reported success.
- The per-index Speedb `LOG` shows that compaction wrote one output record per input record for every NUMERIC and TAG column family (6,001,215 → 6,001,215), so it merged nothing.
- No later cycle ran. Nothing wrote to these tables after the load.

Most likely cause, not proven: the cycle overlapped the end of the driver's load. When indexing completes, the load runs one count over the index, `@__rowid:[1 +inf]`, which took 21 s on the uncompacted `lineitem` and 41–46 s on `inventory` when timed later. A live query snapshot during the compaction would explain why it merged nothing. The logs don't show which request held a snapshot.

SSB `lineorder` (6,001,171 documents) was in the same state after its first cycle. Documents were still being indexed after that cycle, and a second cycle at 01:11:42–01:13:42 compacted it.

### Rewrite before pass 3

The disk GC starts a cycle once enough documents of an index change, and Redis Software does not let a client start one. So I re-indexed rows of the two refused indexes by writing their own bytes back, with a short script that is not part of the repository:
- **One field per row:** `l_orderkey` for `lineitem` and `inv_item_sk` for `inventory`. Each row was read with `HGET`, written back with `HSET` and read again. Every read-back matched, so no row content changed.
- **100 rows** (the `search-fork-gc-clean-threshold`) at 03:35:17 and 03:59:12. Each index re-indexed all 100, but neither got a cycle in the next 19 and 4 minutes.
- **A scratch index on the TPC-H host** (its own prefix, dropped afterwards with its keys) showed the shard's GC still running. 200 documents written in one burst got no cycle in 14 minutes. 20,000 documents written in 10 batches got their first cycle within 7 minutes.
- **20,000 rows** per index (the lowest row IDs), in 10 batches about 1 s apart. While waiting, only `FT.INFO` ran, so no query held a snapshot. A second cycle compacted both indexes:

| | Rewrite finished | Second cycle first seen | `disk_num_keys` per NUMERIC field after |
|---|---|---|---|
| `lineitem` | 04:21:46 | 04:26:31 | 243,806–273,026 |
| `inventory` | 04:21:47 | 04:23:32 | 356,866–366,648 |

These writes went to driver-owned row HASHes outside the driver. That is not a supported operation, and the driver did not observe them. Pass 3 recounted every table at the loaded row counts, then the gate passed.

### Pass records

- **Passes 1 and 2:** the step that moves pass 1's output aside failed (`Permission denied` on container-owned files). So pass 2 appended to pass 1's `results/sf1/run/<suite>` events. Neither pass recorded any query. Pass 1's console log was kept separately.
- **Pass 3** wrote to a new directory, `results/sf1/run3/<suite>`, with the same command and `--output /work/results/run3`.

### Compaction gate in the timed passes

| Suite | Pass | Wait | Exempt (uncompacted, at most 10,000 docs) | Below the GC threshold (100 docs) |
|---|---|---|---|---|
| SSB | 1 | 510 s, 35 polls | date_ (2,556), supplier (2,000) | — |
| TPC-H | 3 | first poll | — | nation, region |
| TPC-DS | 3 | first poll | household_demographics (7,200), promotion (300) | call_center, income_band, reason, ship_mode, store, warehouse, web_page, web_site |

Every other index was compacted, including `lineitem` (2 cycles, at most 273,026 keys per NUMERIC field) and `inventory` (2 cycles, at most 366,648). The gate was rechecked before every query, and every recheck passed.

### QPF at SF1

| Host | Checks (2026-12-04, UTC) |
|---|---|
| SSB | 00:50:25, 01:05:12, 01:24:49 |
| TPC-H | 00:50:23, 01:09:34, 01:24:35, 01:39:44, 01:54:45, 04:26:46, 04:50:48 |
| TPC-DS | 00:50:20, 01:22:22, 01:37:23, 01:39:44, 01:54:46, 04:26:49, 05:34:40 |

Each check ran before loading or before or after a pass. Every one reported active 4x QPF, 6 Search workers, `mnp`, 32 connections, 1 shard, 64 GiB / 8 GiB, AOF every second, the Search disk settings above and the default GC settings, with no failed check.

### Against the local SF1 record

This is not a controlled comparison: the host, client route, driver build and connection profile all differ.
- **Host factor:** native DuckDB had median per-query ratios (EC2 / local) of 2.34 for SSB, 2.26 for TPC-H and 2.17 for TPC-DS. Redis ADBC's, over the queries that validated in both records, were 1.01 (12 queries), 1.58 (12) and 1.93 (77).
- **Outcomes that changed:**
  - **SSB:** Q3.1 timed out; it validated at 27.17 s locally.
  - **TPC-H:** the same 14 / 22. Q5 and Q18 timed out (40.47 s and 27.14 s locally). Q15 and Q20, which timed out locally, validated at 4.52 s and 50.27 s.
  - **TPC-DS:** 12 queries that failed locally validated. Q18, Q28, Q39, Q40, Q44, Q49, Q75 and Q85 had timed out, and Q78, Q80, Q93 and Q95 had been OOM kills. Q51 and Q76 timed out (34.69 s and 32.97 s locally). Q2, Q4, Q14, Q22, Q23, Q35, Q64 and Q72 failed in both; Q72 was an OOM kill locally.
- **Far above the host factor:** TPC-DS Q3 went from 0.30 s to 5.02 s, Q90 from 0.17 s to 2.29 s, Q12 from 0.14 s to 1.25 s and Q29 from 8.95 s to 44.95 s; SSB Q4.3 from 2.06 s to 17.33 s. None of them reads a table whose rows were rewritten.
- **Far below it:** SSB Q3.2 went from 13.68 s to 5.39 s and TPC-DS Q31 from 15.32 s to 6.22 s.
- **Not established:** whether these differences come from driver changes between `7c83c486` and `681dcd68`, from the `auto` profile, or from the host.

### Results

The per-query tables are in the [results README](../../../../benchmarks/olap-release/results/sf1-flex-ec2-681dcd68/README.md).

## Commands

On each host, in the client container described above (`/private` is that suite's private profile, `<sf>` is `0.1` or `1`):

```sh
python run.py <suite> --scale-factor <sf> --private /private --output /work/results/load --load-only
python supervise.py <suite> --scale-factor <sf> --private /private --output /work/results/run --reuse-loaded
```

The first command was stopped once its tables had loaded and been count-checked, as in the [local record](../sf01-flex-suites/validation.md#commands): its gate reads `flex-index-created.json` when it starts. The second recounted every table, passed the gate and ran every query. At SF 0.1 it exited 0 on all three hosts. At SF1 it exited 0 for SSB; for TPC-H and TPC-DS it exited 1 twice at the gate, then 0 in the third pass, which used `--output /work/results/run3`.

## Not established

- **Variance:** one pass per suite, no cold-cache series, no second host.
- **Causes** of the per-query differences from the local record (above).
- **DuckDB over Redis ADBC:** not run.
- **Worker grants and client memory peaks:** recorded only in the warm-up diagnostics, not for the timed runs.
- **Other deployments:** more shards, a larger RAM tier, x86 hosts, Redis Cloud, other Software or Search versions.
- **The cause of the uncompacted SF1 indexes:** the snapshot overlap above is the most likely explanation, not a proven one.
- **The rewrite as a general workaround:** it was tried on two indexes of one build. Its threshold between 100 and 20,000 rows was not narrowed.
- **Review:** human review is pending.

## Cost and ownership

Owned by this session: four on-demand `m7gd.4xlarge` hosts (three, plus the SSB replacement) and their security group. All carried the naming and ownership tags that company policy requires, set in the creation requests. No key pair or IAM resource was created.

| Host | Launched (UTC) | Terminated (UTC) | Hours |
|---|---|---|---:|
| SSB, first host | 2026-12-03 23:53:18 | 2026-12-04 00:06:57 at the latest | 0.23 |
| SSB, replacement | 2026-12-04 00:06:57 | 2026-12-04 01:40:40 | 1.56 |
| TPC-H | 2026-12-03 23:53:20 | 2026-12-04 05:31:05 | 5.63 |
| TPC-DS | 2026-12-03 23:53:22 | 2026-12-04 05:36:01 | 5.71 |

- **Cost:** 13.13 instance-hours at the on-demand rate of $0.8543 per hour (AWS Price List API, `us-west-2`) is $11.22. The 64 GiB gp3 root volumes add about $0.09, for a total of about $11.31.
- **Teardown:** every host was terminated, and each root volume was deleted with its host. The security group was deleted after the last host had terminated.
- **Kept locally, not in the repository:** the hosts' shard logs and per-index Speedb logs.
