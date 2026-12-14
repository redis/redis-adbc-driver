# Spec

2026-12-03; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## What is measured

- **Suites:** TPC-H (22 queries), SSB (13) and TPC-DS (99), exported unchanged by `benchmarks/olap-release/run.py`.
- **Data:**
  - **SF 0.1:** the sources of [sf01-flex-suites](../sf01-flex-suites/spec.md#what-is-measured), byte for byte, renamed to `<suite>-sf0.1.duckdb` (SSB `.tbl` files unchanged) for the per-scale source names of [#754](https://github.com/redis/redis-adbc-driver/issues/754).
  - **SF1:** the sources of [sf1-flex-suites](../sf1-flex-suites/spec.md#what-is-measured), with the same SHA-256s (TPC-H `d652d81d…`, SSB `5e029600…`, TPC-DS `508d4f5a…`).
- **Driver:** a Linux ARM64 library built from main `681dcd68` with `go/build-linux.sh` (c-shared, `driverlib` tag, version linker flag), loaded through `REDIS_ADBC_LIBRARY` by main's Python package at that commit (0.1.0).
- **Server, one per suite:** Redis Software with a Redis 8.8.0 database on Flex v2 (`bigstore_version` 2) with Search on disk (`search_on_bigstore`). 1 shard, 8 GiB RAM tier of 64 GiB, `noeviction`, TLS, verified active 4x QPF.
- **Connection profile:** `adbc.redis.flex` unset, so the driver's default `auto` [detection](../../../redis-flex.md#selecting-the-mode) chooses the mode. Also set: the suite's `adbc.redis.default_schema`, 4 client threads, the compaction gate's opt-in exemption for indexes of at most 10,000 documents, and the Flex tier sampler.
- **Client:** a 4-CPU / 8 GiB Linux container in the server container's network namespace, shared client cgroup. The client image is built on each host with pinned packages.
- **Harness protocol, unchanged:** native DuckDB then direct Redis ADBC in fresh processes. Each engine gets one warm-up and three fully fetched timed runs under a 60 s statement deadline. Validation is a separate, disk-backed multiset comparison (relative 1e-7, absolute 1e-6). The [Flex compaction gate](../../../../benchmarks/olap-release/README.md#flex-index-compaction-gate) must pass before any query is timed.

## Acceptance

- **SF 0.1 passes** when every query record of every suite has `duckdb_status` and `redis_status` `ok` from one build, with no client OOM kill. SF1 starts only after that.
- **SF1:** every query of every suite has a record from that build, either validated or failed with its phase and cause.
- The management API reports active 4x QPF and the recorded settings before and after each suite's timing.
- The query records, metadata, source checksums and host provenance are retained without deployment identifiers or addresses.
- The hosts and their security group are removed after the results are retained; their cost and ownership are recorded.
