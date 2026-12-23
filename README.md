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

Current source builds default to **live mode**: `adbc.redis.live_tables=true`,
`adbc.redis.schema_ownership=live`, and default schema `redis_live`. New SQL
schemas are live; existing schemas and tables retain their ownership. For OLAP
workloads and benchmarks, explicitly set `adbc.redis.schema_ownership=managed`,
`adbc.redis.default_schema=redis_managed`, and `adbc.redis.live_tables=false` (enable live
visibility only for a deliberately labeled comparison). Retained-result-only
connections default to `redis_managed`. Selecting
`adbc.redis.foreign_indexes_mode=unmanaged` defaults unqualified names to
`redis_unmanaged`; unmanaged HASH adoption uses that schema too. Explicit
`adbc.redis.default_schema` overrides any mode default. Existing `public` data
remains accessible by its original name. Foreign-index discovery continues to
register tables in `redis_foreign`; qualify those names explicitly. This changes source-build defaults;
historical results and previously released drivers keep their recorded behavior.

The driver has **three table modes**. The main difference is who owns the HASHes
and who maintains the Search indexes.

| | Managed | Live HASH tables (default) | Unmanaged |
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
Select this mode explicitly for OLAP workloads and benchmarks.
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

ADBC defaults to autocommit. Managed connections can use
[ADBC manual transactions](docs/snapshots.md#adbc-manual-transactions) or
[SQL blocks](docs/snapshots.md#managed-sql-blocks) to stage writes across
permanent managed tables for atomic commit or rollback.
Managed tables automatically
retain [undo for eligible committed writes](docs/snapshots.md#undo-a-committed-managed-write).
Unmanaged and live tables have no managed row snapshot: concurrent SQL and Redis
changes can interleave, and read-modify-write updates can lose intervening changes.
Direct Redis writes bypass SQL validation.

See [managed snapshots](docs/snapshots.md) for storage compatibility and fixed limits,
or the [ownership comparison](docs/managed-vs-unmanaged-tables.md) for more detail.

## Quick start

This walkthrough builds the current source, starts a disposable Redis Software
fixture, and queries sample managed tables. Its shared connection helper selects
managed mode explicitly because the sample includes analytical benchmarks.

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
| BI through Redis Arrow Flight | [Tableau](docs/integrations/tableau.md), [Metabase](docs/integrations/metabase.md) |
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

This section focuses on **OLAP and bulk ingestion**, comparing live, unmanaged
and managed Arrow with a native Redis client and PostgreSQL. The coverage table
shows measured paths and missing comparisons.

The studies used task-exclusive ARM64 EC2 `m7g.2xlarge` hosts and Redis Software
8.8.0 RAM with active, verified **4× QPF**. PostgreSQL comparisons used 18.7.
Each table belongs to a separate study with its own source revisions, indexes,
durability, transport and timing boundary. Timings are comparable within that
study; the linked reports preserve full samples and validation.

| Workload | Live Arrow | Unmanaged Arrow | Managed Arrow | Native Redis client | PostgreSQL |
|---|---|---|---|---|---|
| [OLAP SSB](#olap-sql-ssb-tpc-ds-and-tpc-h), SF 0.1 | Not measured | Not measured | Measured | Not measured | Measured |
| [OLAP TPC-DS](#olap-sql-ssb-tpc-ds-and-tpc-h), SF 0.1 | Not measured | Not measured | Measured | Not measured | Measured |
| [OLAP TPC-H](#olap-sql-ssb-tpc-ds-and-tpc-h), SF 0.1 | Not measured | Not measured | Measured | Not measured | Measured |
| [Bulk ingestion](#bulk-ingestion) | Measured | Measured | Measured | HSET, with/without MULTI/EXEC | COPY |

<a id="oltp-inserts"></a>
<a id="oltp-point-reads"></a>

For individual insert transactions and point-read latency, see the separate
[OLTP report](benchmarks/oltp.md).

“Historical only” means the December 8 ingestion study, which used different
persistence settings between engines. The later matched-durability ingestion
comparison covers live Arrow, native Redis clients and PostgreSQL.

<a id="olap-sql-on-managed-tables"></a>

### OLAP SQL: SSB, TPC-DS and TPC-H

At **scale factor 0.1**, managed Arrow completed all three suites in less time
than PostgreSQL. All **134 queries** matched PostgreSQL in warmup and measured
runs. Live Arrow, unmanaged Arrow and equivalent native Redis client workloads
are **not measured**.

| Suite | Validated queries | Redis Arrow ADBC, main defaults | Redis Arrow ADBC, tuned | PostgreSQL ADBC, main run | PostgreSQL ADBC, tuned run |
|---|---:|---:|---:|---:|---:|
| SSB | 13 | 0.186 s | 0.169 s | 0.287 s | 0.287 s |
| TPC-H | 22 | 0.690 s | 0.762 s | 1.134 s | 1.169 s |
| TPC-DS | 99 | 18.254 s | 18.348 s | 35.210 s | 35.212 s |

Each total sums per-query medians of three complete Arrow fetches after one
warmup. These December 14 runs used plain TCP on the same Docker bridge and
separate four-CPU client/server sets. PostgreSQL ADBC used JIT disabled and up to
four parallel workers per gather. TPC-H and TPC-DS ran on separate hosts in
parallel, followed by SSB; each run measured its own PostgreSQL baseline.

Main defaults used `fastest`, automatic projections, exact aggregate pushdown and
streaming. Tuned runs used explicit projections, module compute, disabled
streaming and saved suite options. Defaults were about 10% slower than tuned
Redis on SSB, 10% faster on TPC-H and within 1% on TPC-DS.

<details>
<summary>SQL suite source revisions and execution evidence</summary>

Main-default runs used [driver `3538ccb`](https://github.com/redis/redis-adbc-driver/commit/3538ccb4a54e6349f726308f52379b886e68ebe8);
tuned runs used [driver `f043fa09`](https://github.com/redis/redis-adbc-driver/commit/f043fa095c1ed67348b21122acc7023667157bc6).
Both used Arrow module `d109dfbe`. Against earlier defaults, HMGET calls fell
from 11,688 to 92 on TPC-H and 92,538 to 17,040 on TPC-DS; tuned runs issued 92
and 16,012 calls. Shard counters confirmed managed projections and native segment
execution. A native Redis client comparison still needs equivalent joins,
filters, aggregates and complete result materialization.

[Earlier direct EC2 results](https://github.com/redis/redis-adbc-driver/blob/146543e2a195d5c71a3c281dbd987dc107b221b6/README.md#olap-sql-on-managed-tables) ·
[Historical tuned results over TLS](https://github.com/redis/redis-adbc-driver/blob/1c917b4a54a1062485320a4e60f53e20ea489a53/README.md#olap-sql-on-managed-tables) ·
[Table ownership and consistency](#how-tables-and-snapshots-work).

</details>

### Bulk ingestion

The [merged-main direct-shard rerun](benchmarks/direct-copy-arrow/results/2026-12-17-merged-main/README.md)
validated 392 measured trials at 1,000 and 10,000 rows. At 10,000 rows without
secondary indexes, COPY loaded 108.4k rows/s, direct typed Arrow loaded 13.7k,
and native Redis with MULTI/EXEC loaded 11.4k. With all 105 fields indexed,
COPY and direct Arrow loaded 4.95k and 4.93k rows/s. The report includes full
reads and each ADBC mode, with dynamic batches and the Redis proxy bypassed.

The [2026-12-17 direct-shard load/read study](benchmarks/direct-copy-arrow/results/2026-12-17/README.md)
compares COPY, native Redis pipelines and MULTI/EXEC, direct typed Arrow, and
ADBC live/unmanaged/managed modes at 1,000 and 10,000 rows. Its 392 measured
trials use matched loopback TCP paths with the **Redis Software proxy bypassed**,
verified durable settings, both secondary-index settings, and dynamic
ARROW.LIMITS discovery (4,096-row defaults). At 10,000 rows without secondary
indexes, median load/read throughput was 100.4k/57.3k rows/s for COPY,
11.3k/17.9k for native Redis with MULTI/EXEC, and 11.9k/19.2k for direct typed
Arrow. With all 105 public fields indexed, COPY and direct Arrow loads were
4.90k and 4.64k rows/s. The report keeps all ADBC modes, complete read paths,
API semantics, actual batch sizes and per-host evidence visible.

The [load/read profiling follow-up](benchmarks/direct-copy-arrow/profiling/README.md)
traces PostgreSQL COPY source and reports 139 diagnostic cases. It identifies
wide listpack searches and client-side row decoding as separate bottlenecks.
The tested one-pass module projection reduced 10,000-row direct reads from
522 ms to 180 ms with unchanged sampled HASH size; the driver fix honors larger
configured request sizes. Existing live/unmanaged SQL reads have separate
remaining client costs.

The earlier matched-durability study below compares COPY with live Arrow and
Redis clients using its historical transport and timing boundaries. A separate
report covers larger Arrow batches.

#### PostgreSQL COPY versus Redis inserts

This fresh December 15 rerun uses merged driver `d586b4c6` and
module `8d72f55f` (**0.12.0**), including configurable batching.
Each cell inserts **10,000 rows × 105 mixed-type fields** and reports median
durable-acknowledgment time across seven measured trials after one warmup.

| Typed insert path | 128-row API batches (s) | 1,000-row API batches (s) | 10,000-row API batch (s) |
|---|---:|---:|---:|
| Redis Arrow ADBC, live, fastest | 3.650 | 2.430 | 2.305 |
| Redis native ADBC, live, fastest | 5.396 | 4.288 | 4.218 |
| Redis pipelined HSET | 9.357 | 9.009 | 8.972 |
| Redis pipelined HSET + MULTI/EXEC | 5.271 | 4.866 | 4.915 |
| PostgreSQL typed text COPY | 2.339 | 2.122 | 2.074 |
| PostgreSQL typed binary COPY | 2.264 | 2.046 | 1.959 |

At 1,000-row API batches, Arrow ADBC takes **1.19×** the binary COPY time.
Both ADBC backends use `fastest`. Arrow uses `auto`, requesting up to **4,096 rows
per command**, further bounded by bytes/cells; the measured command counts for
128-, 1,000- and 10,000-row API batches are **79 / 20 / 17**.
API batch sizes and internal commands are distinct; COPY commits each API batch.

Two task-exclusive ARM64 `m7g.2xlarge` EC2 hosts ran one engine each with matched
CPU, memory and encrypted gp3 storage limits. Redis Software had verified active
**4× QPF**. Both engines maintained lookup indexes on every public field before
timing, used CA/hostname-verified TLS over Linux loopback through Docker published
ports, and acknowledged local durable persistence: Redis AOF always; PostgreSQL
logged tables with fsync and synchronous commit.

Timing includes encoding/conversion, submission and acknowledgment. Connections,
DDL, input construction/binding and exact independent validation are excluded.
Index/count readiness is a separate cumulative clock. Physical index structures,
uniqueness and partial-write semantics differ between APIs.
[All 144 trials, readiness times, exact source pins and cleanup](benchmarks/copy-hset/results/2026-12-15-latest/README.md).
The [earlier comparison](benchmarks/copy-hset/results/2026-12-15-merged/README.md)
retains its original pre-configurable-batching sources and timings.

<a id="larger-arrow-batches"></a>

For the batch-size selection study, configuration and latency tradeoffs, see
[larger Arrow batches](benchmarks/larger-arrow-batches.md).

<a id="historical-ingestion-across-all-table-modes--december-8"></a>

For the December 8 live, unmanaged and managed comparison, see
[historical ingestion across all table modes](benchmarks/historical-ingestion.md).

<a id="olap-wide-scans-by-table-mode"></a>
<a id="arrow-query-optimizations"></a>

See [wide-export measurements](benchmarks/supplementary-measurements.md) and
[Arrow query optimizations](benchmarks/arrow-query-optimizations.md) for additional
benchmarks.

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

Dynamic packed/typed source batching, its `ARROW.LIMITS` ACL requirement and
runtime configuration behavior are documented in [Arrow dynamic batching](docs/arrow-dynamic-batching.md).
