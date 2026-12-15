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
- [SQL over hash and JSON indexes with ARROW.SEARCH](docs/arrow-search-select.md)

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

Compare **live, unmanaged and managed Arrow** modes with a **native Redis client**
and **PostgreSQL** for each workload below. Missing comparisons stay visible as
**not measured**. OLTP insert latency and bulk ingestion are separate workloads.

The linked studies used task-exclusive ARM64 EC2 `m7g.2xlarge` hosts, Redis
Software 8.8.0 RAM with verified active **4× QPF**, and PostgreSQL 18.7 where
compared. Each study records source revisions, scale, indexes, durability,
transport, timing boundaries and complete-result validation. Compare timings
within a study; historical results retain their actual settings.

| Workload | Live Arrow | Unmanaged Arrow | Managed Arrow | Native Redis client | PostgreSQL |
|---|---|---|---|---|---|
| [OLTP inserts](#oltp-inserts), individual transactions | Not measured | Not measured | Not measured | Not measured | Not measured |
| [OLTP point reads](#oltp-point-reads) | Measured | Measured | Measured | HMGET | Prepared/unprepared |
| [OLAP SSB](#olap-sql-ssb-tpc-ds-and-tpc-h), SF 0.1 | Not measured | Not measured | Measured | Not measured | Measured |
| [OLAP TPC-DS](#olap-sql-ssb-tpc-ds-and-tpc-h), SF 0.1 | Not measured | Not measured | Measured | Not measured | Measured |
| [OLAP TPC-H](#olap-sql-ssb-tpc-ds-and-tpc-h), SF 0.1 | Not measured | Not measured | Measured | Not measured | Measured |
| [Bulk ingestion](#bulk-ingestion) | Measured | Historical only | Historical only | HSET, with/without MULTI/EXEC | COPY |

“Historical only” refers to the December 8 table-mode campaign, whose durability
settings differ between engines. The December 15 matched-durability ingestion
campaign covers live mode, native Redis clients and PostgreSQL. Wide exports and
Arrow operator diagnostics follow the workload comparisons as supplementary
measurements; they do not establish SSB, TPC-DS or TPC-H performance in other modes.

### OLTP inserts

A matched comparison of individual insert transactions across all five paths is
**not measured**. The available 10,000-row, batched append and COPY results are
reported under [bulk ingestion](#bulk-ingestion), including each path's commit,
acknowledgment and visibility boundaries.

### OLTP point reads

The December 14 study used warm three-field lookups on 1,000 rows. PostgreSQL
used a primary-key index scan. Each case pooled **6,912 reads across 12 interleaved
trials**, fetching two integers and a string and verifying every value. Clients
connected over plain TCP on the same Docker bridge, with separate four-CPU sets
for servers and clients.

| Direct request path | p50 (µs) | p95 (µs) |
|---|---:|---:|
| Redis Arrow ADBC, live | 430.2 | 609.9 |
| Redis Arrow ADBC, managed | 498.8 | 646.9 |
| Redis Arrow ADBC, unmanaged | 527.0 | 684.7 |
| Redis `HMGET` (redis-py 8.2.0 + hiredis 3.5.0) | 52.4 | 67.2 |
| PostgreSQL prepared (psycopg 3.3.9) | 62.1 | 77.9 |
| PostgreSQL unprepared (psycopg 3.3.9) | 87.1 | 108.4 |

ADBC timings include SQL execution and a complete typed fetch. Live reads retained
the registration guard and Search index check. Managed/unmanaged reads used
experimental builds returning Arrow IPC inside the atomic snapshot read; driver
receipts and shard counters verified those paths.
[Workload and methodology](benchmarks/table-modes/oltp-point-latency.md#reproduce) ·
[Earlier local proxy control](https://github.com/redis/redis-adbc-driver/blob/f043fa095c1ed67348b21122acc7023667157bc6/README.md#oltp-point-reads).

<a id="olap-sql-on-managed-tables"></a>

### OLAP SQL: SSB, TPC-DS and TPC-H

The available suite results cover **managed Arrow mode and PostgreSQL only**.
Live Arrow, unmanaged Arrow and equivalent native Redis client workloads are
**not measured** in this campaign. A native-client comparison must define the
same joins, filters, aggregates and complete result materialization.

The December 14 suite comparison ran at **scale factor 0.1**. Each total sums
per-query medians of three timed complete Arrow fetches after one warmup. Clients
connected directly to Redis and PostgreSQL over the same Docker bridge using
plain TCP and separate four-CPU client/server sets. TPC-H and TPC-DS ran on
separate hosts in parallel, followed by SSB. PostgreSQL ADBC used JIT disabled
and up to four parallel workers per gather.

Main-default runs inherited the Arrow backend's `fastest` profile, automatic
projections, exact aggregate pushdown and streaming. Tuned runs supplied explicit
projections, module compute, disabled streaming and saved suite-specific options.
Each run measured its own PostgreSQL baseline.

| Suite | Validated queries | Redis Arrow ADBC, main defaults | Redis Arrow ADBC, tuned | PostgreSQL ADBC, main run | PostgreSQL ADBC, tuned run |
|---|---:|---:|---:|---:|---:|
| SSB | 13 | 0.186 s | 0.169 s | 0.287 s | 0.287 s |
| TPC-H | 22 | 0.690 s | 0.762 s | 1.134 s | 1.169 s |
| TPC-DS | 99 | 18.254 s | 18.348 s | 35.210 s | 35.212 s |

All **134 queries** matched PostgreSQL across warmup and measured repeats.
Main defaults took about 10% longer than tuned Redis on SSB, about 10% less time
on TPC-H and were within 1% on TPC-DS. Against earlier defaults, Arrow HMGET
calls fell from 11,688 to 92 on TPC-H and 92,538 to 17,040 on TPC-DS; tuned
runs issued 92 and 16,012 calls. Shard counters confirmed managed projections
and native Arrow segment execution.

Main-default runs used [driver `3538ccb`](https://github.com/redis/redis-adbc-driver/commit/3538ccb4a54e6349f726308f52379b886e68ebe8);
tuned runs used [driver `f043fa09`](https://github.com/redis/redis-adbc-driver/commit/f043fa095c1ed67348b21122acc7023667157bc6).
Both used Redis Software 8.8.0, Arrow module `d109dfbe` and PostgreSQL 18.7.
[Earlier direct EC2 results](https://github.com/redis/redis-adbc-driver/blob/146543e2a195d5c71a3c281dbd987dc107b221b6/README.md#olap-sql-on-managed-tables) ·
[Historical tuned results over TLS](https://github.com/redis/redis-adbc-driver/blob/1c917b4a54a1062485320a4e60f53e20ea489a53/README.md#olap-sql-on-managed-tables) ·
[Table ownership and consistency](#how-tables-and-snapshots-work).

### Bulk ingestion

#### Current batching default — December 15

With Arrow module **0.12.0**, `fastest` automatically requests a **4,096-row
ceiling** for eligible typed/packed source HASH inserts. The final two-host
confirmation inserted 10,000 rows per call, with seven measured repetitions
per cell. Values below are median durable-acknowledgment times. The full sweep
and final confirmation contain 288 trials; every stored field was validated.

| Insert fixture | 128 rows A (s) | Auto A (s) | Speedup A | 128 rows B (s) | Auto B (s) | Speedup B |
|---|---:|---:|---:|---:|---:|---:|
| 10,000 rows × 3 fields | 0.378 | 0.128 | 2.95× | 0.379 | 0.130 | 2.91× |
| 10,000 rows × 105 fields | 2.920 | 2.672 | 1.09× | 2.931 | 2.680 | 1.09× |

The gain comes with more blocking time for other clients. Same-shard native GET
p99 rose from roughly **5 to 40 ms** for narrow inserts and **37 to 87–88 ms**
for wide inserts. The selected default met the study's declared **100-ms p99 /
250-ms maximum** bounds. Those bounds describe this experiment; workloads with
stricter latency needs can request 128 rows explicitly. A 512-row ceiling was
faster for wide inserts but exceeded the p99 bound.

Set `adbc.redis.arrow_insert_batch_rows=auto|1..8192` on the database or connection.
`auto` uses 4,096 in `fastest` and 128 in `standard`. The module setting
`arrow.hash-insert-max-rows` accepts 128..8192 and defaults to 4,096. Older modules
and unavailable optional limit probes retain 128-row requests. Commands also obey
**1 MiB**, **128-field** and **65,536 decoded-cell** budgets; live appends retain
4,096-row validation windows. The requested ceiling can therefore produce smaller
commands.

These Go ADBC trials used integer/string fixtures, all public fields indexed
before timing, verified TLS and AOF always. They timed bound ExecuteUpdate through
conversion, framing and acknowledgment, with a concurrent GET canary. Setup,
input construction/binding and independent validation were excluded.
[Configuration, complete sweep, latency samples and source evidence](benchmarks/insert-batches/results/2026-12-15/README.md).

#### PostgreSQL COPY and Redis APIs — December 15

This earlier comparison measured driver `dd9b136` and module `91af367`, before
the configurable batching change. It used **10,000 rows × 105 mixed-type fields**
on two hosts, one engine per host, with matching CPU/memory/storage limits and
verified TLS over loopback. Both sides maintained indexes on every public field
before timing and acknowledged local durable persistence: Redis AOF always;
PostgreSQL logged tables with fsync and synchronous commit.

Each cell is the median of seven measured trials after one warmup. Typed Arrow
batches/Python rows were prepared before timing; encoding/conversion, submission
and acknowledgments were timed. Connections, DDL, construction/binding and exact
independent validation were excluded.

| Typed insert path | 128-row API batches (s) | 1,000-row API batches (s) | 10,000-row API batch (s) |
|---|---:|---:|---:|
| Redis Arrow ADBC, live, fastest | 3.680 | 2.783 | 2.682 |
| Redis native ADBC, live, fastest | 5.514 | 4.362 | 4.306 |
| Redis pipelined HSET | 9.452 | 9.079 | 9.069 |
| Redis pipelined HSET + MULTI/EXEC | 5.301 | 4.884 | 4.956 |
| PostgreSQL typed text COPY | 2.417 | 2.221 | 2.090 |
| PostgreSQL typed binary COPY | 2.289 | 2.181 | 2.043 |

At 1,000-row API batches, Arrow ADBC took **1.28×** the binary COPY time.
MULTI/EXEC improved raw HSET **1.86×**, and Arrow ADBC improved on native ADBC
**1.57×**. Both ADBC paths used `fastest`. The measured Arrow build split ten
1,000-row API batches into **80 internal commands**, each capped at 128 rows.
The current default's Go/canary results above use a different fixture and clock.

PostgreSQL primary-key/B-tree indexes and Redis key dictionary/Search indexes
provide comparable lookup coverage with different physical structures and
uniqueness rules. COPY commits each API batch; the Redis APIs have their recorded
batch and partial-write semantics. Acknowledgment excludes the later independent
index/count check. [All 144 trials, readiness times and matched conditions](benchmarks/copy-hset/results/2026-12-15-merged/README.md).

#### Historical table-mode ingestion comparison — December 8

This table retains the original table-mode comparison: 10,000 rows with 105 data
columns plus an ordinal, in ten 1,000-row batches. Values are medians of three
measured trials after one warmup. Write acknowledgment includes conversion and
submission; SQL visibility extends through a count on a separate connection,
with Redis Search readiness or PostgreSQL commit completed.

| Direct write path | Write acknowledged (s) | SQL visibility (s) |
|---|---:|---:|
| Redis Arrow ADBC, live | 2.318 | 2.644 |
| Redis Arrow ADBC, managed | 5.159 | 5.224 |
| Redis Arrow ADBC, unmanaged | 2.199 | 2.221 |
| Redis client, pipelined `HSET` | 3.978 | 4.001 |
| PostgreSQL `COPY FROM STDIN` | 0.708 | 0.709 |

Redis persistence was **disabled**. PostgreSQL used a logged table with a primary
key, an ordinal index and synchronous commits. Managed append includes snapshot
publication. Every stored value was checked outside timing, and shard counters
confirmed packed HASH writes for live/unmanaged append.
[Original fixture, clients and timing boundaries](benchmarks/table-modes/slide4-live-ec2-2026-12-08/README.md#fixtures-validation-and-timing-boundaries).

### OLAP wide scans by table mode

The latest December 15 comparison exports **100,000 rows × all 105 columns**,
including timestamps, from insertion-ordered typed segments on **two dedicated
m7g.2xlarge EC2 hosts**. Both engines use ADBC and matching full-process clocks:
worker startup/imports, source schema read, connection, execute, complete typed
Arrow fetch, IPC file output and shutdown. Each cell is a median of six measured
exports after one warmup per engine and host.

| Managed wide export | Host A (s) | Host B (s) |
|---|---:|---:|
| **Redis Arrow, typed segments, automatic fastest** | **1.011** | **1.046** |
| PostgreSQL ADBC, binary COPY, same campaign | 1.351 | 1.358 |
| Redis Arrow, same binaries/data, segment output disabled | 2.371 | 2.396 |
| Redis Arrow, fresh prior merged baseline | 2.278 | 2.308 |

Redis uses **23–25% less elapsed time than PostgreSQL** on this fixture and
**56–57% less than its same-binary HASH control**. Every type, value and row
multiplicity was independently validated; every Redis export also preserved
insertion order. All 140 successful exports across baseline, intermediate and
final campaigns passed. Two excluded early warmups caught a row-metric bug,
which was fixed before the reported campaigns.

V3 pages cover timestamps and up to 128 fields. The read performs **zero row HASH
accesses** and converts output by column, retaining compatible Arrow buffers.
Eligible fresh managed Arrow loads capture these pages automatically in `fastest`;
existing generations are not backfilled. Overlays, residuals, partial coverage and
unsupported contexts retain HASH execution. Extra capture/storage work occurs at
load time, outside this read benchmark. Software used RAM, a 4 GiB noeviction
database and active verified **4× QPF**; Redis used TLS and local PostgreSQL did not.

[Implementation, limits, all campaigns, failures, checks and audited results](benchmarks/wide-transfer/arrow-postgresql/FULL_SEGMENTS.md).
The [earlier typed-filter/covered-order campaign](benchmarks/wide-transfer/arrow-postgresql/SEGMENTS.md)
retains its original 105-column HASH timings and separate 17.7× ordered two-column
diagnostic; those clocks and revisions are distinct from this full-process result.
The [earlier typed HASH export](benchmarks/wide-transfer/arrow-postgresql/TYPED.md),
[driver profile](benchmarks/wide-transfer/arrow-postgresql/PROFILE.md), and
[one-pass module/PostgreSQL execution analysis](benchmarks/wide-transfer/arrow-postgresql/README.md)
retain their original revisions and results. The
[historical table-mode results](benchmarks/wide-transfer/arrow-postgresql/README.md#historical-table-mode-results)
retain the December 8 clients and timing boundaries. These follow-ups measure
managed Arrow mode only.

### Arrow query optimizations

A separate December 15 comparison measured driver `05ba0eb` and module `91af367`
against the original stack, using synthetic query shapes. Both hosts used verified
TLS, AOF always, matched indexes/resources and active verified 4× QPF. Eligible
paths were automatic in `fastest`. Query clocks cover ExecuteQuery through final
fetch, materialization and release; setup, assignment and exact validation are
excluded. Values are medians of seven measured repetitions.

| Workload | Rows | Columns | Original stack A (ms) | Merged A (ms) | Merged B (ms) | A speedup |
|---|---:|---:|---:|---:|---:|---:|
| Filtered derived top-K | 8,192 | 1 | 55.838 | 10.419 | 9.754 | 5.359× |
| Filtered derived top-K | 100,000 | 1 | 567.794 | 28.901 | 28.520 | 19.646× |
| Managed projection | 2,048 | 3 | 19.123 | 19.058 | 18.066 | 1.003× |
| Managed projection | 2,048 | 13 | 28.938 | 29.514 | 28.685 | 0.980× |
| Managed projection | 2,048 | 32 | 51.253 | 52.825 | 50.815 | 0.970× |
| Managed projection | 2,048 | 64 | 85.363 | 56.436 | 55.025 | 1.513× |
| Managed projection | 2,048 | 105 | 156.660 | 72.129 | 69.829 | 2.172× |

The same-host gains are **1.51–2.17×** for dense projections and **5.36–19.65×**
for filtered top-K. Sparse 13/32-column controls were **2.0%/3.1% slower** and
retained their prior API. Same-module original-driver controls on both hosts
separate driver path selection from upstream module improvements.
[All 360 trials, including the earlier append comparison, source pins and controls](benchmarks/arrow-three-features/results/2026-12-15-merged/README.md).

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
[scope and evidence](docs/redis-flex.md). That includes the driver-index-owned
[live mode](docs/redis-flex.md#live-hash-tables), with a plain index.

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
