<img referrerpolicy="no-referrer-when-downgrade" src="https://static.scarf.sh/a.png?x-pxid=1e10821f-4aa3-466e-8539-4ae9a1f7c571" />

<!--
  Copyright (c) 2026 ADBC Drivers Contributors

  Licensed under the Apache License, Version 2.0 (the "License");
  you may not use this file except in compliance with the License.
  You may obtain a copy of the License at

          http://www.apache.org/licenses/LICENSE-2.0

  Unless required by applicable law or agreed to in writing, software
  distributed under the License is distributed on an "AS IS" BASIS,
  WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
  See the License for the specific language governing permissions and
  limitations under the License.
-->

# Arrow Database Connectivity (ADBC) driver for Redis

Use SQL to read and write Redis HASHes, fetch typed Apache Arrow results, and
connect Redis to data tools through [ADBC](https://arrow.apache.org/adbc/current/format/specification.html).
Redis Search (Query Engine) provides indexing; the driver supplies SQL execution,
Arrow conversion, and table management. Use the
[official Redis clients](https://redis.io/docs/latest/develop/clients/) for native
Redis commands; add ADBC when your workflow needs SQL or Arrow.

Choose whether the driver owns your data, your indexes, or both. You can keep
ordinary application HASHes directly accessible to Redis clients while querying
and updating those same HASHes through SQL.

[Documentation](https://redis.github.io/redis-adbc-driver/) ·
[Setup and installation](docs/setup.md) · [SQL reference](docs/driver-reference.md) ·
[Build from source](docs/building.md)

Connections require RESP3, Redis Functions, and an explicit ACL username and password.
Password-only connections and EVAL/EVALSHA compatibility fallbacks are unsupported.
See [connection and ACL requirements](docs/driver-reference.md#acl-users).

## Contents

- [How tables and snapshots work](#how-tables-and-snapshots-work)
- [Quick start](#quick-start)
- [Data tools and integration status](#data-tools-and-integration-status)
- [Performance benchmarks](#performance-benchmarks)
- [Compatibility and validation](#compatibility-and-validation)
- [Apache Arrow feature matrix](#apache-arrow-feature-matrix)
- [Redis Software feature matrix](#redis-software-feature-matrix)
- [Usage analytics](#usage-analytics)
- [Development](#development)

## How tables and snapshots work

The driver has **three table modes**. The main difference is who owns the HASHes
and who maintains the Search indexes.

| | Managed (default) | Live HASH tables | Unmanaged |
|---|---|---|---|
| HASH owner | Driver | Application | Application |
| Index manager | Driver | Driver | Application |
| SQL reads and writes | Yes | Yes, on the original HASHes | Yes, through a registered application index |
| Redis-style reads | Experimental snapshot-aware [NativeClient](docs/native-client.md) | Yes, through ordinary Redis clients | Yes, through ordinary Redis clients |
| Direct Redis writes | Unsupported; use SQL or Arrow | Yes | Yes |
| Read consistency | Statement snapshots | Live source values | Live source values |
| SQL write publication | Supported writes publish atomically | Per-row writes; a statement can partially succeed | Source writes can partially succeed |
| Copy of application data | Import creates a private copy | No copy | No copy |
| Arrow ingestion | Supported | Supported within the [live write contract](docs/live-hash-tables.md#write-arrow-data-to-live-hashes) | Supported within the unmanaged write contract |

The experimental native HASH client provides managed-table reads without SQL
translation. It is included in v0.0.29, uses internal `__rowid` values, and is
read-only. Ordinary Redis reads of physical managed keys do not resolve table
snapshots, row versions, or tombstones.

**Choose managed tables** when the driver should own both data and indexes.
They are the default for SQL/Arrow pipelines and consistent analytical reads.
Supported writes go through the driver; importing application HASHes creates a
private copy that needs explicit refresh. See the
[managed-table walkthrough](docs/sql-redis-example.md) and
[snapshot contract](docs/snapshots.md).

**Choose live HASH tables** when the application should own the data and the
driver should own the indexes. SQL and Redis clients operate on the original
HASHes; the driver creates and manages its Search index. This mode is included in v0.0.30 and later. See the [live HASH guide](docs/live-hash-tables.md) for
registration, SQL/Redis examples, automatic keys, and limits. Current source builds
also support named [live schemas](docs/live-hash-tables.md#live-schemas-and-sql-ddl)
with SQL `CREATE`/`DROP`/`ALTER SCHEMA`, and `CREATE TABLE` (including `AS
SELECT`), `DROP TABLE` (unregister, keeping HASHes) and `ALTER TABLE … RENAME TO`
for live tables.

Live Arrow ingestion supports `create`, `append`, `create_append`, and `replace`.
Creation requires an explicitly configured empty application prefix. Replacement
requires exact target/index consent and stopped application/driver writers and
DDL users; it removes old HASHes and TTLs and resets the index. Live writes can partially
succeed, and replacement has no whole-call rollback. See the
[live write contract](docs/live-hash-tables.md#write-arrow-data-to-live-hashes)
for configuration and recovery.

**Choose unmanaged tables** when the application should own both data and indexes.
Register an existing compatible Search index for SQL access to the original
HASHes. SQL and Redis clients operate on the same data; the application controls
index configuration and lifecycle. See the
[unmanaged guide](docs/unmanaged-tables.md) for registration, examples, and limits.

All modes use autocommit; multi-statement transactions and rollback are unsupported.
Unmanaged and live tables have no managed row snapshot: concurrent SQL and Redis
changes can interleave, and read-modify-write updates can lose intervening changes.
Direct Redis writes bypass SQL validation.

See [managed snapshots](docs/snapshots.md) for storage compatibility and fixed limits,
or the [ownership comparison](docs/managed-vs-unmanaged-tables.md) for more detail.

## Quick start

This walkthrough builds the current source, starts a disposable Redis Software
fixture, and queries sample managed tables.

You need Git, Make, the Go toolchain declared in [go/go.mod](go/go.mod), a C compiler,
Python 3.14+, Docker with Compose, OpenSSL, `curl`, and `jq`. For a packaged release instead,
use [installation without building](docs/setup.md#install-without-building).
Published packages can lag the capabilities described by this source checkout.

### 1. Build and install

```bash
git clone --depth 1 https://github.com/redis/redis-adbc-driver.git
cd redis-adbc-driver
make -C go build adbc-cli

python3 -m venv .venv
. .venv/bin/activate
python -m pip install -e './python[dbapi]'

case "$(uname -s)" in
  Darwin) export REDIS_ADBC_LIBRARY="$PWD/go/build/libadbc_driver_redis.dylib" ;;
  Linux)  export REDIS_ADBC_LIBRARY="$PWD/go/build/libadbc_driver_redis.so" ;;
esac
```

`REDIS_ADBC_LIBRARY` makes the Python wrapper use the library you just built.
`go/build/redis-adbc` is the command-line tool for inspecting, importing, and
registering HASH collections. See [building from source](docs/building.md) for
platform details and [native installation](docs/native-installation.md) for other
applications.

### 2. Start Redis Software

```bash
make -C go redis-up
source go/build/test.env
```

Setup starts an authenticated TLS Redis Software database with Search and verifies
active **4× Query Performance Factor (QPF)**. Source the generated environment file
in each terminal used for the examples; it supplies the endpoint, credentials, and
certificate trust. Keep it private.

Use a fresh, dedicated database. The sample loader replaces `customers` and `sales`;
legacy driver catalogs have no in-place upgrade path.

### 3. Load the sample dataset

```bash
python go/examples/load_sample.py
```

This creates `public.customers` with 50 rows through SQL and `public.sales` with
10,000 rows through Arrow ingestion. Pass `--rows N` to change the sales row count.

### 4. Run SQL and fetch Arrow results

```bash
python go/examples/sql.py "SELECT COUNT(*) FROM sales"
python go/examples/sql.py
```

The second command opens an interactive prompt. End each statement with `;`:

```sql
SELECT country, COUNT(*) AS orders, SUM(quantity) AS units
FROM sales
GROUP BY country
ORDER BY units DESC;

SELECT c.name, COUNT(*) AS orders
FROM sales s JOIN customers c ON s.customer_id = c.customer_id
WHERE s.status = 'shipped'
GROUP BY c.name
ORDER BY orders DESC, c.name
LIMIT 5;
```

From your own Python code:

```python
import os
from adbc_driver_redis import dbapi

with dbapi.connect(os.environ["REDIS_URI"]) as conn:
    with conn.cursor() as cur:
        cur.execute("SELECT country, quantity FROM sales WHERE quantity >= 18")
        table = cur.fetch_arrow_table()
        print(table)
```

Continue with [sample queries](docs/sample-queries.md) for subqueries, CTEs, window
functions, date/time expressions, views, and writes.

### 5. Clean up

When finished with the examples:

```bash
make -C go redis-down
```

## Data tools and integration status

| Workflow | Guides |
|---|---|
| Python and DataFrames | [PyArrow](docs/integrations/pyarrow.md), [pandas](docs/integrations/pandas.md), [Polars](docs/integrations/polars.md) |
| SQL exploration and BI | [DuckDB](docs/duckdb.md), [SQLAlchemy](docs/integrations/sqlalchemy.md), [R / DBI](docs/integrations/r-dbi.md) |
| Orchestration | [Airflow](docs/integrations/airflow.md), [Dagster](docs/integrations/dagster.md), [Prefect](docs/integrations/prefect.md) |
| Pipelines and migration | [dlt](docs/integrations/dlt.md), [Sling](docs/integrations/sling.md), [dbt](docs/integrations/dbt.md) |
| Partitioned processing | [Dask](docs/integrations/dask.md), [Ray Data](docs/integrations/ray.md) |

Framework adapters for Airflow, Dagster, Dask, Ray, Prefect, dlt, and Superset live
in the separate [redis-adbc-integrations](https://github.com/Redislabs-Solution-Architects/redis-adbc-integrations)
project, whose releases share the driver's version and require that driver
release. Follow each guide for installation and compatibility limits; the core
driver package does not install those adapters. Superset 6.1 has a documented
[compatibility blocker](docs/integrations/superset.md).

The [integration index](docs/integrations/README.md) and
[ecosystem comparison](docs/data-engineering-adbc-support.md) distinguish native
connectors, custom adapters, local validation, and unverified deployment paths.
For Flight SQL or JDBC, see the separate
[Redis Arrow Flight server](https://github.com/redis/redis-apache-arrow-flight).

## Performance benchmarks

### Main including #906 (2026-12-08)

Reran **SSB, TPC-H and TPC-DS at SF 0.1** from main frozen at run start, `e2080bcf`, including #905 and #906, on three dedicated EC2 m7g.2xlarge hosts using **Redis Software RAM with verified active 4x QPF**. All 134 queries passed full fetched-result validation on four products: **2,144 outputs**. Fresh RAM indexes have live-verified integer-key TAG mirrors. Seconds are sums of per-query native medians including full fetch.

| Suite | Queries | DuckDB | Redis | PostgreSQL | ClickHouse |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13 | 0.0695 | 2.0288 | 0.2786 | 0.2430 |
| TPC-H, SF 0.1 | 22 | 0.2173 | 23.8779 | 1.1842 | 0.6365 |
| TPC-DS, SF 0.1 | 99 | 1.0836 | 78.2207 | 35.2434 | 4.1451 |

Against the previous saved merged-main run (`4b924c4d`):

| Suite | Previous main Redis | Main with #906 Redis | Time change | Previous/current |
|---|---:|---:|---:|---:|
| SSB | 2.077727 | 2.028798 | -2.35% | 1.02x |
| TPC-H | 24.554602 | 23.877884 | -2.76% | 1.03x |
| TPC-DS | 80.090052 | 78.220707 | -2.33% | 1.02x |

Negative means faster. This is a fresh-host historical comparison of the merged changes together; it does not isolate each issue's contribution or establish statistical significance. The previous run already included #677, #679 and #899. See [complete results, per-query comparison, validation and replay scripts](benchmarks/olap-release/results/main906-sf01-ec2-2026-12-08/README.md).

### Merged #677, #679 and #899 (2026-12-08)

Reran **SSB, TPC-H and TPC-DS at SF 0.1** from merged main `4b924c4d` on three dedicated EC2 m7g.2xlarge hosts using **Redis Software RAM with verified active 4x QPF**. All 134 queries passed full fetched-result validation on four products: **2,144 outputs**. Fresh RAM indexes have live-verified integer-key TAG mirrors. Seconds are sums of per-query native medians including full fetch.

| Suite | Queries | DuckDB | Redis | PostgreSQL | ClickHouse |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13 | 0.0727 | 2.0777 | 0.2844 | 0.2478 |
| TPC-H, SF 0.1 | 22 | 0.2169 | 24.5546 | 1.2553 | 0.6771 |
| TPC-DS, SF 0.1 | 99 | 1.0833 | 80.0901 | 35.3169 | 4.1160 |

Against the previous saved #899 run:

| Suite | Saved #899 Redis | Merged main Redis | Time change | Previous/current |
|---|---:|---:|---:|---:|
| SSB | 4.102873 | 2.077727 | -49.36% | 1.97x |
| TPC-H | 28.307571 | 24.554602 | -13.26% | 1.15x |
| TPC-DS | 91.231810 | 80.090052 | -12.21% | 1.14x |

Negative means faster. This is a fresh-host historical comparison of the merged changes together; it does not isolate each issue's contribution or establish statistical significance. The previous run already included #899. See [complete merged-main results, validation and replay scripts](benchmarks/olap-release/results/merged-main-sf01-ec2-2026-12-08/README.md).

### Exact decimal expression scratch (#899, 2026-12-08)

All three **SF 0.1** suites completed on dedicated EC2 m7g.2xlarge hosts using **Redis Software RAM with verified active 4x QPF** and canonical go-redis. All 134 queries passed complete fetched-result validation on four products: **4,288 outputs** across fresh baseline/changed passes. Seconds are sums of per-query medians including full fetch.

| Suite | Queries | DuckDB | Redis | PostgreSQL | ClickHouse |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13 | 0.0744 | 4.1029 | 0.2756 | 0.2482 |
| TPC-H, SF 0.1 | 22 | 0.2043 | 28.3076 | 1.1452 | 0.5996 |
| TPC-DS, SF 0.1 | 99 | 1.0787 | 91.2318 | 35.2351 | 3.9991 |

Fresh same-host Redis comparison:

| Suite | Fresh baseline seconds | Changed seconds | Time change |
|---|---:|---:|---:|
| SSB | 4.109028 | 4.102873 | -0.15% |
| TPC-H | 28.595371 | 28.307571 | -1.01% |
| TPC-DS | 91.273244 | 91.231810 | -0.05% |

The balanced TPC-H Q1 native control measured **5.04% lower full-fetch latency**; separate profiles measured **36.86% fewer allocated bytes** and **44.98% fewer allocations**. Other selected controls and memory results vary; allocation savings do not imply the same query speedup or a universal peak-memory reduction. #679 join work is unchanged. See the [complete #899 study](benchmarks/olap-release/results/issue899-sf01-ec2-2026-12-08/README.md) for all per-query results, previous-run comparisons, controls, limitations and replay scripts.

### Managed aggregate inputs (#898, 2026-12-08)

All three suites completed at **SF 0.1** on three EC2 m7g.2xlarge hosts using **Redis Software RAM with verified active 4x QPF** and canonical go-redis. All 134 queries passed complete fetched-result validation on all four products: **4,288 validated outputs** across baseline and changed passes. Seconds are sums of per-query medians including full fetch.

| Suite, SF 0.1 | Queries | DuckDB | Redis | PostgreSQL | ClickHouse |
|---|---:|---:|---:|---:|---:|
| SSB | 13 | 0.0729 | 4.1034 | 0.2734 | 0.2420 |
| TPC-H | 22 | 0.2034 | 28.1702 | 1.1258 | 0.5817 |
| TPC-DS | 99 | 1.0880 | 91.9024 | 35.2804 | 4.0397 |

Against the fresh same-host baseline, Redis suite times changed **+0.21% SSB, -0.94% TPC-H and -0.003% TPC-DS**. Broader suite latency is effectively unchanged. A balanced native TPC-H Q1 control measured **3.71% lower latency**; separate profiles measured **24.73% fewer allocated bytes**. Peak-memory results were mixed and instrumented PING p99 worsened; these are targeted allocation gains, with no broad latency or peak-memory claim. #679 join work was left unchanged.

See the [complete #898 study](benchmarks/olap-release/results/issue898-sf01-ec2-2026-12-08/README.md) for per-query results, historical comparison, validation, limitations, cleanup and reproducible scripts.

### Previous canonical dependency run

On **2026-12-08**, **SSB, TPC-H and TPC-DS at SF 0.1** completed on three
EC2 m7g.2xlarge hosts using merged driver `dd3fbd25` and canonical go-redis
`v9.24.2-0.20261208160805-fb01e370b508`, with **no replacement**. Redis used
**Software 8.8 RAM with verified active 4x QPF**, managed snapshots, four workers
and authenticated TLS/RESP3; HASH batching stayed disabled.

All **134 queries passed on all four products** with one warm-up and three timed
complete fetches: **2,144 validated outputs**, zero failed query records.
Values below are sums of per-query medians in seconds, including full fetch.

| Benchmark | Queries per engine | DuckDB | Redis ADBC | PostgreSQL ADBC | ClickHouse Arrow |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13/13 | 0.0704 | 4.0976 | 0.2812 | 0.2429 |
| TPC-H, SF 0.1 | 22/22 | 0.2040 | 28.5550 | 1.1520 | 0.6266 |
| TPC-DS, SF 0.1 | 99/99 | 1.0996 | 92.0636 | 35.2609 | 4.2496 |

Versus the previous #888 candidate run, Redis time changed **-0.16% (SSB),
-0.38% (TPC-H), and +0.99% (TPC-DS)**: essentially flat, with no material
improvement established. All 134 queries have a matching complete DuckDB
reference result artifact across runs. Fresh hosts, three timed samples and
other intervening merged driver/upstream changes prevent attributing these
small differences to the canonical dependency alone.

See the [canonical run and comparison](benchmarks/olap-release/results/canonical-sf01-ec2-2026-12-08/README.md)
for all product/query timings, validation limits, compiled dependency proofs,
source/environment differences, replay scripts and verified cleanup. No SF 1 or
SF 10 suites were run. All three owned instances and their root volumes were
removed, along with the task-owned security group.

### Earlier #887 study

On **2026-12-08 UTC**, **SSB (Star Schema Benchmark), TPC-H, and TPC-DS**
completed at **SF 0.1** on dedicated EC2 m7g.2xlarge hosts. Redis used
**Software 8.8 RAM with verified active 4× QPF**, managed snapshot tables,
TLS/RESP3 and driver source `cdef5bd8` for [#887](https://github.com/redis/redis-adbc-driver/issues/887).
HASH batching remains disabled. Comparators were DuckDB 2.0.1, PostgreSQL 18.7
through ADBC, and ClickHouse 26.11.13.2 via Arrow.

All **134 queries passed on every engine**, with one warm-up and three timed
complete fetches: **2,144 validated outputs** per pass, **4,288** across baseline
and changed. Values are **sums of per-query medians in seconds**, including
result consumption.

| Benchmark | Queries validated per engine | DuckDB | Redis ADBC | PostgreSQL ADBC | ClickHouse Arrow |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13/13 | 0.0716 | 4.1025 | 0.2705 | 0.2447 |
| TPC-H, SF 0.1 | 22/22 | 0.1972 | 29.4322 | 1.1092 | 0.5813 |
| TPC-DS, SF 0.1 | 99/99 | 1.0867 | 98.3929 | 35.2004 | 4.1143 |

Combiner-local group-value storage reuse reduced repeated TPC-H Q1 profile
allocation from **1.853 GB to 1.569 GB**, about **15.35% fewer bytes**, with the
same 591,973 commands. Redis timing sums fell from **4.1116 to 4.1025 seconds**
(SSB), **30.3288 to 29.4322** (TPC-H), and **99.3473 to 98.3929** (TPC-DS).
Other products' timings also moved. These baseline-first passes with three timed
samples do not isolate every timing change or establish statistical significance,
a universal speedup or lower peak memory. Every query regression is retained in
the [full study](benchmarks/olap-release/results/issue887-sf01-ec2-2026-12-07/README.md).
Its 24 Go attribution-profile executions are separate from native timings;
24 supplemental fresh-process memory controls also passed exact typed-result
checks. Their mixed memory results are recorded in the study.

These are informal comparisons, not official TPC scores or suite wall times.
Embedded DuckDB and the other products have different transport/resource
profiles. Multiset validation preserves duplicates/NULLs with relative numeric
tolerance 1e-7 and absolute 1e-6; it does not assert ordering or exact Arrow types.
No SF 1 or SF 10 suites were run for this comparison.

See [#887 per-query timings](benchmarks/olap-release/results/issue887-sf01-ec2-2026-12-07/changed/RESULTS.md),
[saved EC2 scripts](benchmarks/olap-release/ec2/README.md), and
[Redis/go-redis capability opportunities](docs/redis-feature-opportunities.md).
The [raw RESP study](benchmarks/olap-release/results/managed-raw-sf01-ec2-2026-12-07/README.md),
[#871 study](benchmarks/olap-release/results/issue871-sf01-ec2-2026-12-07/README.md),
[#870 study](benchmarks/olap-release/results/issue870-sf01-ec2-2026-12-07/README.md),
[original comparison](benchmarks/olap-release/results/sf01-ec2-four-databases-2026-12-07/README.md)
and [earlier incomplete SF1 report](PERFORMANCE.md) retain their actual historical
builds, server settings and coverage.

### Experimental #888 upstream candidate

A separate [#888 study](benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/README.md)
reran all three **SF 0.1** suites on EC2 using **Redis Software RAM with verified
active 4× QPF**, DuckDB, PostgreSQL ADBC and ClickHouse Arrow. All 134 queries
passed on every product in three distinct phases: **6,432 fully validated
outputs**. The primary comparison isolates the streaming patch from a released
go-redis v9.24.1-only control; the older v9.24.0 pass stays separate.

| Benchmark | Redis pre-upgrade seconds | Redis control seconds | Experimental Redis seconds | Time change vs control |
|---|---:|---:|---:|---:|
| SSB, SF 0.1 | 4.1076 | 4.0879 | 4.1043 | +0.40% |
| TPC-H, SF 0.1 | 28.7748 | 28.5575 | 28.6653 | +0.38% |
| TPC-DS, SF 0.1 | 91.0504 | 91.2319 | 91.1623 | -0.08% |

These native timing sums are essentially flat: **no SQL latency gain is
demonstrated**. Q1 allocation profiles use about **5.92% fewer bytes**, and the
unprofiled synthetic TCP benchmarks improve. Memory remains mixed: OLAP Q1/Q4
peaks increase, and wide-value TCP retained/peak heap plus instrumented 20 MiB
bulk elapsed/system CPU regressions remain recorded.
Ordered phases with three timed samples do not establish statistical significance
or universal latency/memory improvements.

These measurements used the historical upstream-PR candidate `45c90d96` and
its explicitly recorded temporary replacement. [go-redis #4512](https://github.com/redis/go-redis/pull/4512)
merged on 2026-12-08; [driver #892](https://github.com/redis/redis-adbc-driver/pull/892)
now pins canonical `v9.24.2-0.20261208160805-fb01e370b508` with no replacement.
The [canonical integration record](docs/sdlc/changes/raw-streaming-888/canonical-integration.md)
tracks fresh tests and CI. The benchmark tables and their original dependency
identities remain unchanged; they are not new measurements of this canonical pin.
The #887 table above also retains its actual historical source/settings. See the
study for all four products, every query, controls, source/module hashes, scripts and
[verified cleanup](benchmarks/olap-release/results/issue888-sf01-ec2-2026-12-07/cleanup.json)
of all three owned benchmark instances.

## Compatibility and validation

**Redis Search (Query Engine) and RESP3 are required.** Development and tests use
Redis Software with active, verified **4× QPF**. QPF is a server setting, separate
from driver worker settings, and does not promise a 4× speedup.

The driver implements a PostgreSQL-oriented SQL dialect; it is not fully PostgreSQL
compatible. See the [SQL reference](docs/driver-reference.md) and
[compatibility report](docs/compatibility.md) for supported operations, measured
coverage, exact server versions, and historical validation limits. That report
includes Redis Software, Redis Open Source, and Redis Cloud configurations;
historical results apply to their recorded server and settings.

[SQL SELECT grants](docs/sql-rbac.md) provide a restricted, administrator-configured
Redis Software role/ACL mapping. They do not implement general SQL privileges.

The driver supports Redis Flex v2 with Search on disk: it detects Flex when it
connects and uses its Flex mode, which has a separate
[scope and evidence](docs/redis-flex.md). The new driver-index-owned live
mode is not supported on Flex.

## Apache Arrow feature matrix

See the [Arrow and ADBC matrix](docs/feature-matrices.md#apache-arrow-feature-matrix)
for types, ingestion, IPC, streaming, partitions, cancellation, and limits.
[Arrow interoperability](docs/arrow-interoperability.md),
[Substrait](docs/substrait.md), and [experimental CUDA execution](docs/gpu-execution.md)
describe their individual contracts. CPU execution is the default.

## Redis Software feature matrix

The [Redis Software matrix](docs/feature-matrices.md#redis-software-feature-matrix)
separates driver capabilities from server administration and companion services,
including authentication, TLS, cluster connectivity, recovery, and deployment limits.

## Usage analytics

[Product usage analytics](analytics/README.md) reports high-level statement types,
counts, timings, row counts, and documented source/deployment metadata. SQL text,
query parameters, results, and database contents are not collected. Reporting is
on by default, using `https://adbc-telemetry.sa.redislabs.com/v1/usage`.

Opt out with the database option `adbc.redis.telemetry.enabled=false`.

## Development

```bash
make -C go build adbc-cli
make -C go test-software
```

The test target verifies effective 4× QPF and `noeviction` through the management
API before running. Tests modify data; use a dedicated fixture. Concurrent
sessions need separate Compose project names and API/database ports.

Read [CLAUDE.md](CLAUDE.md), [building and testing](docs/building.md), and the
[development workflow](docs/sdlc/README.md). The Go implementation builds on
[driverbase-go](https://github.com/adbc-drivers/driverbase-go) and uses the
[ADBC validation suite](https://github.com/adbc-drivers/validation).
For native distribution and registration, see the
[managed installer](docs/native-installation.md) and [dbc guide](docs/dbc.md).
