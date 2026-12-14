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

The OLTP benchmarks compare managed, unmanaged, and live table modes. The OLAP
benchmarks cover wide scans across those modes and full SQL queries on managed
tables. All three modes support module-backed HASH scans for eligible SQL reads
with `adbc.redis.backend=arrow`. The full OLAP Arrow run also exercised compute
and projections on managed tables.
[Table ownership and consistency](#how-tables-and-snapshots-work) ·
[Arrow backend requirements](docs/sdlc/changes/arrow-backed-scans/spec.md#database-backend)

### OLTP point reads

The December 14 main-branch run measured warm known-key reads with the
[driver at `901e3c0b`](https://github.com/redis/redis-adbc-driver/commit/901e3c0becd35bd2c69ae141cebd0caa4b28e172)
and the [Arrow module at `266169d`](https://github.com/Redislabs-Solution-Architects/apachearrow-module/commit/266169dd6db2d9285d15f807ad133817a974cf1a).
Redis ADBC used `adbc.redis.backend=arrow`. Live reads used the guarded Arrow HASH
command. Managed and unmanaged reads used the atomic snapshot point-read path.

| Read | Go p50 (ms) | Go p95 (ms) | Python p50 (ms) | Python p95 (ms) |
|---|---:|---:|---:|---:|
| Redis ADBC, live | 0.295 | 0.502 | 0.309 | 0.478 |
| Redis ADBC, managed | 0.327 | 0.465 | 0.339 | 0.482 |
| Redis ADBC, unmanaged | 0.337 | 0.480 | 0.353 | 0.513 |
| Redis `HMGET` (go-redis or redis-py + hiredis) | 0.194 | 0.279 | 0.227 | 0.316 |
| PostgreSQL, psycopg 3.3.10, prepared | — | — | 0.154 | 0.203 |
| PostgreSQL, psycopg 3.3.10, unprepared | — | — | 0.160 | 0.221 |
| PostgreSQL, ADBC 1.13.0 | — | — | 0.471 | 0.571 |

Prepared psycopg had the lowest latency. Across the three modes, Python Redis
ADBC had 25–34% lower p50 and 10–16% lower p95 than Python PostgreSQL ADBC.

Each case pooled 3,456 measured reads across six runs. One persistent client
fetched two integers and a string by exact key from a 1,000-row warm table.
Timings include execution and a complete typed fetch. Redis Software 8.8.0
ran on one RAM shard with RESP3 and verified active 4× QPF. PostgreSQL 18.7
used a primary-key index scan. Both ran over TLS on the same Arm64 Docker
host in separate runs. Redis clients connected through the Redis Software
database proxy, and PostgreSQL clients connected directly to the server.
[Redis workload and reproduction steps](benchmarks/table-modes/oltp-point-latency.md#reproduce)

#### Direct Redis shard and PostgreSQL

A separate December 14 run measured warm three-field lookups over plain TCP
from one Python client container on the same Arm64 Docker bridge as both
servers. Redis Software 8.8.0 ran on one RAM shard with verified active 4× QPF.
PostgreSQL 18.7 used a primary-key index scan. Each case pooled 6,912 reads
across 12 interleaved trials. The client fetched two integers and a string
and verified the returned values for every read.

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

A separate run on the same Docker bridge measured the Redis Software proxy
over TLS and direct PostgreSQL over TLS. Each case pooled 6,912 reads across
12 interleaved trials.

| TLS request path | p50 (µs) | p95 (µs) |
|---|---:|---:|
| Redis `HMGET`, Software database proxy | 40.6 | 65.5 |
| PostgreSQL prepared, direct | 29.4 | 42.7 |
| PostgreSQL unprepared, direct | 35.5 | 50.6 |

The Redis proxy timings include both the proxy path and TLS. The Docker
bridge runs and the earlier host-client run cover different network paths.

### OLTP inserts

The December 14 local run compared packed writes against
[driver main `be2b8fdf`](https://github.com/redis/redis-adbc-driver/commit/be2b8fdfbbf9b6ab45cafd67312831bdcd99c5d7)
on the same fixture. Both used `adbc.redis.backend=arrow`. The packed path
uses a module built on [Arrow module main `ea8b346d`](https://github.com/Redislabs-Solution-Architects/apachearrow-module/commit/ea8b346d20407f3d5cb58b4bfc1a8464ed745937).
It sends field names once per batch and checks live registration before creating
rows. Live Arrow-bound ADBC write time fell 36.5%, from 3.634 s to 2.308 s.
Unmanaged Arrow-bound ADBC write time fell 15.6%, from 2.451 s to 2.070 s.

| Redis write path | Main write (s) | Main SQL visibility (s) | Packed write (s) | Packed SQL visibility (s) |
|---|---:|---:|---:|---:|
| Live SQL INSERT | 3.209 | 3.879 | 2.660 | 3.338 |
| Live Arrow-bound ADBC append | 3.634 | 4.296 | 2.308 | 2.982 |
| Unmanaged SQL INSERT | 3.024 | 3.078 | 2.642 | 2.696 |
| Unmanaged Arrow-bound ADBC append | 2.451 | 2.509 | 2.070 | 2.122 |

| Direct Redis and PostgreSQL controls | Write acknowledged (s) | SQL visibility (s) |
|---|---:|---:|
| Redis live, direct Arrow module | 1.135 | 1.807 |
| Redis unmanaged, direct Arrow module | 1.090 | 1.141 |
| PostgreSQL, SQL INSERT | 0.961 | 0.962 |
| PostgreSQL, psycopg COPY FROM STDIN | 0.331 | 0.332 |
| PostgreSQL, Arrow-bound ADBC append | 0.127 | 0.128 |

PostgreSQL COPY acknowledged writes in 0.331 s. Packed Arrow-bound ADBC took
about 7.0× that time for Redis live tables and 6.3× for Redis unmanaged tables.
Direct module ingestion used `ARROW.INGEST HASH` to write application HASHes
outside the ADBC write path.

Each timing is the median of three trials after one warmup. One writer inserted
10,000 new rows in ten 1,000-row batches over persistent TLS connections on
the same Arm64 host. The input was the 105-column December 8 fixture plus its
ordinal field. Write time includes client conversion, submission, and
acknowledgement. SQL visibility also includes a successful count of all rows
and, for Redis, Search index readiness. Every trial verified all typed values
outside the timed intervals.
[Fixture and original benchmark methodology](benchmarks/table-modes/slide4-live-ec2-2026-12-08/README.md#fixtures-validation-and-timing-boundaries)

Redis Software 8.8.0 ran on one RAM shard with persistence disabled, verified
active 4× QPF, and Search indexes on the registered HASHes. PostgreSQL 18.7 used
a logged table with a primary key on the destination key and an index on the
ordinal field. The PostgreSQL clients were psycopg 3.3.10 and ADBC 1.13.0.
The server used `fsync=on`, `synchronous_commit=on`, and `full_page_writes=on`.
A separate PostgreSQL connection verified visibility after the writes committed.

#### PostgreSQL unlogged control

An earlier December 14 run used an unlogged table with the same indexes, data,
clients, and batch sizes.

| PostgreSQL write path | Write acknowledged (s) | SQL visibility (s) |
|---|---:|---:|
| SQL INSERT | 0.920 | 0.921 |
| psycopg COPY FROM STDIN | 0.306 | 0.307 |
| Arrow-bound ADBC append | 0.115 | 0.116 |

#### December 8 EC2 insert results

| Workload | Managed ADBC | Unmanaged ADBC | Live ADBC | redis-py + hiredis |
|---|---:|---:|---:|---:|
| Insert 10K rows, median total (s) | 7.656 | 6.107 | 11.608 | 4.775 |

The December 8 insert run used driver `47040563` on a dedicated Arm64 EC2
m7g.2xlarge with Redis Software RAM, verified active 4× QPF, and RESP3 over TLS.
Medians use three trials per mode, with 1,000 rows per API call. Timings include
worker startup, conversion, connection setup, and any visibility wait. The
redis-py reference uses pipelined `HSET`.
[Benchmark report and replay scripts](benchmarks/table-modes/slide4-live-ec2-2026-12-08/README.md) ·
[Raw timing summary](benchmarks/table-modes/slide4-live-ec2-2026-12-08/summary.json) ·
[Separate Arrow Search pooling study](https://github.com/redis/redis-adbc-driver/pull/933#connection-pooling-benchmark)

### OLAP wide scans by table mode

Managed ADBC fetched 100,000 rows in 5.912 seconds, compared with 11.661
seconds for unmanaged ADBC and 13.083 seconds for live ADBC.

| Workload | Managed ADBC | Unmanaged ADBC | Live ADBC | redis-py + hiredis |
|---|---:|---:|---:|---:|
| Fetch 100K rows, median (s) | 5.912 | 11.661 | 13.083 | 18.716 |

The December 8 comparison used a 105-column fixture. Each median covers six
timed full scans. Timings include worker startup, connection setup, conversion,
and full result transfer. [Wide-scan results and methodology](benchmarks/table-modes/slide4-live-ec2-2026-12-08/README.md#fixtures-validation-and-timing-boundaries)

### OLAP SQL on managed tables

Redis ADBC in Arrow mode recorded lower total query time than PostgreSQL 18.7
in the latest matched SSB, TPC-H, and TPC-DS runs. At scale factor 0.1, each
suite total sums the median of three measured full fetches per query after
one warmup.

| Suite | Queries | Run date | Redis ADBC (Arrow) | PostgreSQL 18.7 | Redis time saved |
|---|---:|---|---:|---:|---:|
| [SSB](https://github.com/redis/redis-adbc-driver/blob/b49acd3e9c4bbc552c5e42a79b2cd4018022e776/README.md#olap-sql-on-managed-tables) | 13 | Dec 13, 2026 | 0.2235 s | 0.2841 s | 21.3% |
| [TPC-H](https://github.com/redis/redis-adbc-driver/blob/704e4ea1/benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/cumulative-dec14-tpch-timings.csv) | 22 | Dec 14, 2026 | 0.7218 s | 1.0903 s | 33.8% |
| [TPC-DS](https://github.com/redis/redis-adbc-driver/blob/704e4ea1/benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/cumulative-dec14-tpcds-timings.csv) | 99 | Dec 14, 2026 | 14.1494 s | 35.4595 s | 60.1% |

All 121 queries in the December 14 TPC-H and TPC-DS runs passed result
validation. Redis met the per-query margin on **19 of 22 TPC-H** and **50 of 99
TPC-DS** queries. The margin allows Redis up to 20% or 5 ms above PostgreSQL
per query, whichever is larger. [TPC-H validation](https://github.com/redis/redis-adbc-driver/blob/704e4ea1/benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/cumulative-dec14-tpch-validation.json) ·
[TPC-DS validation](https://github.com/redis/redis-adbc-driver/blob/704e4ea1/benchmarks/olap-release/results/postgresql-full-tpch-tpcds-expanded-sf01-ec2-2026-12-13/cumulative-dec14-tpcds-validation.json)

Each row comes from its own matched run on dedicated Arm64 EC2 with Redis
Software, verified active 4× QPF, and RESP3 over TLS. The linked records specify
the driver and module revisions for each suite.
[EC2 benchmark method](benchmarks/olap-release/ec2/README.md) ·
[Benchmark history](benchmarks/olap-release/HISTORY.md)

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
