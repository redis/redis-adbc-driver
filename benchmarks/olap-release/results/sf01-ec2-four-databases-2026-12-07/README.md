# SF 0.1: Redis Software, DuckDB, PostgreSQL and ClickHouse on EC2

Measured on 2026-12-07 (UTC) on three dedicated EC2 m7g.2xlarge hosts in the same
availability zone in us-west-2, one suite per host. **All 134 queries passed on
all four engines, including every warm-up and timed repetition: 2,144 validated
executions.** No SF 1 or SF 10 benchmark was run.

See [the full per-query results](RESULTS.md), [machine-readable summary](summary.json),
[repeatable EC2 scripts and instructions](../../ec2/README.md), and
[change/validation record](../../../../docs/sdlc/changes/ec2-sf01-four-database-benchmark/validation.md).

The follow-up [driver bottleneck investigation](BOTTLENECKS.md) traces saved
warm-up counters to execution paths and ranks proposed optimizations. Reproduce
its statistics with [diagnostic_summary.py](../../diagnostic_summary.py).

Sum of the median query latencies, in seconds; each median uses three complete
fetches after one warm-up. These are sums of query medians, **not** suite wall
clock, throughput or official TPC scores.

| Suite | Queries | DuckDB | Redis ADBC | PostgreSQL ADBC | ClickHouse Arrow |
|---|---:|---:|---:|---:|---:|
| SSB | 13 | 0.0803 | 4.1893 | 0.2869 | 0.2683 |
| TPC-H | 22 | 0.2066 | 33.5351 | 1.1566 | 0.6014 |
| TPC-DS | 99 | 1.1018 | 96.9356 | 35.4632 | 4.1413 |

Redis is slower on these complete-suite aggregates at this small scale and
these explicit profiles. The embedded/server architectures, transport and
memory allowances differ; this is not an equal-cost comparison or a claim
about larger scales or tuned deployments.

## Engines, sources and resources

- **Redis:** Redis Software RAM; data-server version 8.8.0, one primary shard,
  active 4x QPF verified before the final pass and independently after it:
  six Search workers, mnp routing, 32 connections, noeviction. TLS certificate
  verification and RESP3 were checked. Public image digests and postflight
  configuration proofs are in each suite's environment/postflight JSON.
- **Driver:** source build from commit
  [`4a641e2f6c42399db0e828330508bca47752e2bd`](https://github.com/redis/redis-adbc-driver/commit/4a641e2f6c42399db0e828330508bca47752e2bd).
  ADBC GetInfo reports v0.1.0; that is the build's linked version string, not a
  claim that a v0.1.0 release was used. The native library SHA-256 is retained
  in metadata and every Redis worker's provenance. No driver behavior changed.
- **Comparators:** DuckDB 2.0.1, PostgreSQL 18.7 through ADBC 1.13.0, ClickHouse
  26.11.13.2 through clickhouse-connect 1.14.0 returning Arrow. PyArrow 26.0.1;
  SQLGlot 30.38.0. Full actual dependency and image versions are retained.
- **Data:** identical source values/schema per engine within each suite, loaded
  once for the accepted fixture and reused for final timing. TPC-H/TPC-DS use
  DuckDB's extension generators at SF 0.1. SSB uses pinned upstream tools and
  generator commits, SF 0.1 facts/dimensions, and the fixed full 1992–1998
  calendar (2,557 rows). Source file hashes and actual table counts are retained.
- **Hosts:** 8 Graviton3 vCPUs and nominal 32 GiB RAM, Ubuntu 24.04. Servers use
  CPUs 0–3; client CPUs 4–7, four threads/GOMAXPROCS=4, 8 GiB memory cap. Redis
  Software has a 16 GiB container cap and 4 GiB database memory. PostgreSQL and
  ClickHouse have 8 GiB container caps; PostgreSQL shared_buffers is 2 GiB.
  Each worker records its observed affinity and 8 GiB client cgroup limit.
- **Route:** a native Linux client container shares the Software server's
  network namespace. Redis uses authenticated localhost TLS; PostgreSQL uses
  its local wire protocol; ClickHouse uses local uncompressed HTTP Arrow.
  Native DuckDB executes inside the client. All servers are resident; timed
  client engines execute sequentially in fresh processes.

## Method and dialects

The original query text and both comparator translations are retained in each
suite's `queries/`, with SHA-256 manifests. Translation, loading, connection
opening, typed-file export and validation are outside timing. Timing includes
execution and complete result consumption/Python materialization. Each engine
gets a warm-up and three timed runs; all four outputs are independently checked
against the DuckDB warm-up through the existing digest-verified, disk-backed
multiset validator. Duplicates and NULLs matter. Numeric tolerance is relative
1e-7 and absolute 1e-6; output ordering and exact Arrow physical type identity
are not validated. The narrow existing TPC-DS Q78 reference rounding correction
is recorded explicitly for PostgreSQL numeric semantics (Redis/PostgreSQL).

PostgreSQL has B-tree indexes on source key/sk and DATE columns, ANALYZE,
four parallel workers per gather, 64 MB work_mem and JIT off. NUMERIC Arrow text
is decoded to Decimal using its PostgreSQL type metadata. Its COPY adapter
removes the terminal statement delimiter and supplies numeric input to
ROUND(value, places).

ClickHouse uses Nullable source types, exact stored Decimal precision/scale,
MergeTree ORDER BY tuple(), four threads, an 8 GiB query memory limit, a
60-second statement limit and disabled result caching. SQL-compatible join,
empty-aggregate and ROLLUP NULL settings are enabled. Mixed Decimal/Float64
expressions use the floating common supertype. SQLGlot folds unquoted names,
qualifies columns, preserves floating division and guards sample deviation for
groups with fewer than two values. These generic dialect adaptations preserve
workload semantics; the validator is unchanged. An untimed 99/99 ClickHouse
preflight preceded the final frozen timed pass. See the
[adapter implementation](../../comparison_adapters.py).

## Files and earlier attempts

Each of `ssb/`, `tpch/`, `tpcds/` contains untouched final query records/metadata,
original and executed dialect SQL, result-file hashes, query/source manifests,
environment facts and an independent Redis postflight proof. Result-file hashes
identify the private typed files actually consumed by validation; cross-engine
hashes need not match because physical Python types and row order can differ.

`attempts/` retains earlier query records and setup events, separately labeled;
none enters the final summary. It includes the rejected SSB calendar truncation,
initial PostgreSQL COPY/ROUND and ClickHouse Decimal/NULL dialect failures,
partial passes, and an earlier fully validated SSB/TPC-H profile. Historical
records retain their actual settings. See [attempt notes](attempts/README.md).

The separate `rerun-smoke/` evidence tests the saved bootstrap/collector on an
isolated new SSB fixture on an already owned EC2 host. It is excluded from the
primary performance tables; the original server was still resident during that
workflow check.

Operational configuration, instance/network identifiers, credentials, source
rows, license material, raw private result files and diagnostic logs are not
included. Temporary EC2 cleanup and aggregate cost are recorded in `cleanup.json`.

Benchmark SQL attribution and upstream license notices are retained in [licenses/](licenses/README.md).
