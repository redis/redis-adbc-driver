# Spec

2026-12-05 (UTC); see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## What is measured

- **Suite:** TPC-H (22 queries), exported unchanged by `benchmarks/olap-release/run.py`.
- **Data:** the TPC-H SF1 source of [ec2-flex-suites](../ec2-flex-suites/spec.md#what-is-measured), SHA-256 `d652d81d…`.
- **Driver:** a Linux ARM64 library built from main `240be678` with `make build` (c-shared, version linker flag), loaded through `REDIS_ADBC_LIBRARY` by main's Python package at that commit (0.1.0).
- **Harness:** `benchmarks/olap-release` at `240be678`, unchanged.
- **Server:** Redis Software with a Redis 8.8.0 database on Flex v2 (`bigstore_version` 2) with Search on disk (`search_on_bigstore`). 1 shard, 8 GiB RAM tier of 64 GiB, `noeviction`, TLS, verified active 4x QPF. The database is newly created and loaded by the measured build.
- **Connection profile:** as in [ec2-flex-suites](../ec2-flex-suites/spec.md#what-is-measured): `adbc.redis.flex` unset (`auto`), 4 client threads, the gate's exemption for indexes of at most 10,000 documents, and the Flex tier sampler.
- **Client:** a 4-CPU / 8 GiB Linux container in the server container's network namespace, shared client cgroup.
- **Harness protocol, unchanged:** native DuckDB then direct Redis ADBC in fresh processes; one warm-up and three fully fetched timed runs each under a 60 s statement deadline; separate disk-backed multiset validation (relative 1e-7, absolute 1e-6). The [Flex compaction gate](../../../../benchmarks/olap-release/README.md#flex-index-compaction-gate) must pass before every query.

## Acceptance

- Every TPC-H query has a record from one build, either validated or failed with its phase and cause.
- No row is rewritten outside the driver; the gate passes on its own.
- The management API reports active 4x QPF and the recorded settings before and after the pass and the rerun.
- The query records, metadata, source checksum and host provenance are retained without deployment identifiers or addresses.
