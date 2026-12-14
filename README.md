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

The comparison tables use direct plain TCP from a Python client container on
the same Arm64 Docker bridge as the servers. Redis clients connected to the
primary shard. PostgreSQL clients connected directly to PostgreSQL. The local
fixture used Redis Software 8.8.0 on one RAM shard with verified active 4× QPF
and PostgreSQL 18.7. [Table ownership and consistency](#how-tables-and-snapshots-work)

### OLTP point reads

The December 14 run measured warm three-field lookups from a 1,000-row
fixture. PostgreSQL used a primary-key index scan. Each case pooled 6,912
reads across 12 interleaved trials. The client fetched two integers and a
string and verified the returned values for every read.

| Direct request path | p50 (µs) | p95 (µs) |
|---|---:|---:|
| Redis Arrow ADBC, live | 124.0 | 302.5 |
| Redis Arrow ADBC, managed | 167.6 | 309.7 |
| Redis Arrow ADBC, unmanaged | 192.3 | 312.3 |
| Redis `HMGET` (redis-py 8.2.1 + hiredis 3.5.0) | 22.3 | 36.1 |
| PostgreSQL prepared (psycopg 3.3.10) | 27.8 | 45.8 |
| PostgreSQL unprepared (psycopg 3.3.10) | 32.0 | 53.6 |

The Arrow ADBC timings include SQL execution and a complete typed fetch.
Driver receipts and shard counters confirmed that live reads used guarded
Arrow HASH reads with the registration and Search index checks. Managed and
unmanaged reads used an experimental driver and module build that returned
Arrow IPC within the atomic snapshot read, with the snapshot and Search index
checks in place.

For context, an earlier Docker-bridge run measured Redis `HMGET` through the
Software proxy over TLS at 40.6 µs p50 and 65.5 µs p95. The proxy path and TLS
both contribute to those timings. The host-client run is documented in the
[previous OLTP point-read results](https://github.com/redis/redis-adbc-driver/blob/1c917b4a54a1062485320a4e60f53e20ea489a53/README.md#oltp-point-reads) and
[benchmark methodology](benchmarks/table-modes/oltp-point-latency.md#reproduce).

### OLTP inserts

One writer inserted 10,000 rows with 105 data columns and an ordinal field
in ten 1,000-row batches. Each result is the median of three measured trials
after one warmup. Managed Arrow ADBC appended to driver-owned tables. Live
and unmanaged Arrow ADBC appended to application HASHes. The Redis client
used pipelined `HSET` with an application index. Write acknowledgement includes
client conversion and submission. SQL visibility ends when a separate
connection counts all rows. The Redis paths also check Search readiness.
The PostgreSQL connection counts rows after commit.

| Direct write path | Write acknowledged (s) | SQL visibility (s) |
|---|---:|---:|
| Redis Arrow ADBC, live | 1.231 | 1.381 |
| Redis Arrow ADBC, managed | 2.801 | 2.821 |
| Redis Arrow ADBC, unmanaged | 1.160 | 1.170 |
| Redis client, pipelined `HSET` | 1.928 | 1.940 |
| PostgreSQL `COPY FROM STDIN` | 0.339 | 0.340 |

Managed append includes snapshot publication. Shard counters confirmed packed
HASH writes for live and unmanaged append. Every trial verified the stored
values outside the timed interval. Redis persistence was disabled. PostgreSQL used a logged table with a primary key, an ordinal
index, and synchronous commits.

[Earlier insert results and TLS controls](https://github.com/redis/redis-adbc-driver/blob/1c917b4a54a1062485320a4e60f53e20ea489a53/README.md#oltp-inserts) ·
[Fixture and original benchmark methodology](benchmarks/table-modes/slide4-live-ec2-2026-12-08/README.md#fixtures-validation-and-timing-boundaries)

### OLAP wide scans by table mode

Each scan fetched 100,000 rows and all 105 columns. The Redis fixture had a
4 GiB memory limit. Each result is the median of three measured trials after
one warmup. Timing includes the full fetch and conversion to a typed Arrow
table. The Redis client enumerated keys through a Search cursor and pipelined
`HMGET`. The PostgreSQL client used psycopg and converted the fetched rows to
Arrow. Every scan was checked against the same typed fixture.

| Direct scan path | Median (s) |
|---|---:|
| Redis Arrow ADBC, live | 6.638 |
| Redis Arrow ADBC, managed | 3.420 |
| Redis Arrow ADBC, unmanaged | 4.162 |
| Redis client, Search cursor and pipelined `HMGET` | 8.994 |
| PostgreSQL full-table `SELECT` | 1.076 |

[Earlier wide-scan results](https://github.com/redis/redis-adbc-driver/blob/1c917b4a54a1062485320a4e60f53e20ea489a53/README.md#olap-wide-scans-by-table-mode) ·
[Fixture and original benchmark methodology](benchmarks/table-modes/slide4-live-ec2-2026-12-08/README.md#fixtures-validation-and-timing-boundaries)

### OLAP SQL on managed tables

These historical EC2 SQL suites compare managed Redis Arrow ADBC with
PostgreSQL 18.7. At scale factor 0.1, each suite total sums the median of three
measured full fetches per query after one warmup.

| Suite | Queries | Run date | Redis Arrow ADBC, managed | PostgreSQL 18.7 | Redis time saved |
|---|---:|---|---:|---:|---:|
| [SSB](https://github.com/redis/redis-adbc-driver/blob/b49acd3e9c4bbc552c5e42a79b2cd4018022e776/README.md#olap-sql-on-managed-tables) | 13 | Dec 13, 2026 | 0.2235 s | 0.2841 s | 21.3% |
| [TPC-H](https://github.com/redis/redis-adbc-driver/blob/704e4ea1/benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/cumulative-dec14-tpch-timings.csv) | 22 | Dec 14, 2026 | 0.7218 s | 1.0903 s | 33.8% |
| [TPC-DS](https://github.com/redis/redis-adbc-driver/blob/704e4ea1/benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/cumulative-dec14-tpcds-timings.csv) | 99 | Dec 14, 2026 | 14.1494 s | 35.4595 s | 60.1% |

All 121 queries in the December 14 TPC-H and TPC-DS runs passed result
validation. Redis met the per-query margin on **19 of 22 TPC-H** and **50 of 99
TPC-DS** queries. The margin allows Redis up to 20% or 5 ms above PostgreSQL
per query, whichever is larger. [TPC-H validation](https://github.com/redis/redis-adbc-driver/blob/704e4ea1/benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/cumulative-dec14-tpch-validation.json) ·
[TPC-DS validation](https://github.com/redis/redis-adbc-driver/blob/704e4ea1/benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/cumulative-dec14-tpcds-validation.json)

Each suite ran on dedicated Arm64 EC2 with Redis Software, verified active 4×
QPF, and RESP3 over TLS. These are the historical EC2 timings. The direct-shard
results above come from the later Docker-bridge benchmarks.
[EC2 benchmark method](https://github.com/redis/redis-adbc-driver/blob/704e4ea1/benchmarks/olap-release/ec2/README.md) ·
[Benchmark history](https://github.com/redis/redis-adbc-driver/blob/704e4ea1/benchmarks/olap-release/HISTORY.md)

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
