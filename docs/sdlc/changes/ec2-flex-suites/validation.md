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
- **SF1:** started after this result; see [SF1](#sf1).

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
- Default mode refuses tables created in Flex mode (`table … was created in Flex mode`). Every query connection read them and validated.

### QPF

On every host, each management-API check reported active 4x QPF, 6 Search workers, `mnp`, 32 connections, 1 shard, 64 GiB / 8 GiB, AOF every second and the Search disk settings above, with no failed check. Checks ran before loading, before timing and after timing. The earlier checks on each host came from attempts that stopped before loading any row ([below](#setup-corrections)).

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

Started 00:50Z on a newly created database on each host (`FRESH_DB=1`), after every SF 0.1 record validated. The results follow in this record when the runs finish.

## Commands

On each host, in the client container described above (`/private` is that suite's private profile, `<sf>` is `0.1` or `1`):

```sh
python run.py <suite> --scale-factor <sf> --private /private --output /work/results/load --load-only
python supervise.py <suite> --scale-factor <sf> --private /private --output /work/results/run --reuse-loaded
```

The first command was stopped once its tables had loaded and been count-checked, as in the [local record](../sf01-flex-suites/validation.md#commands): its gate reads `flex-index-created.json` when it starts. The second recounted every table, passed the gate and ran every query; at SF 0.1 it exited 0 on all three hosts.

## Not established

- **Variance:** one pass per suite, no cold-cache series, no second host.
- **Causes** of the per-query differences from the local record (above).
- **DuckDB over Redis ADBC:** not run.
- **Worker grants and client memory peaks:** recorded only in the warm-up diagnostics, not for the timed runs.
- **Other deployments:** more shards, a larger RAM tier, x86 hosts, Redis Cloud, other Software or Search versions.
- **Review:** human review is pending.

## Cost and ownership

Owned by this session: three on-demand `m7gd.4xlarge` hosts, plus one replacement, and their security group. All carry the naming and ownership tags that company policy requires, set in the creation requests. Cost and teardown are recorded when the hosts are removed.
