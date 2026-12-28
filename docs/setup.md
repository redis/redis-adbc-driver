# Choose your tool and connect

The standard way to integrate your application with Redis is to use the
[official Redis clients and libraries](https://redis.io/docs/latest/develop/clients/)
for your programming language. Redis ADBC is another option for workflows that
benefit from SQL and Apache Arrow, including the data-tool integrations described here.

Start here to install Redis ADBC. The driver requires a Redis database with
Search (Query Engine). Redis Software is the default development target; Redis
Cloud and supported Redis Open Source deployments also work. Redis Flex v2 with
Search on disk runs in [Flex mode](redis-flex.md), which excludes live HASH
tables. Older Flex builds, Valkey and Redis 7.2 derivatives are unsupported.
See [server requirements](driver-reference.md#server-requirements)
for versions and ACL permissions. Set QPF to 4× where supported, with sufficient
server CPU capacity, for concurrent query performance. Connections use autocommit; transactions are
unsupported. Managed tables are the default for SQL/Arrow workflows. Compare
[managed tables and application-owned data](managed-vs-unmanaged-tables.md#choose-by-use-case)
by ownership, freshness and storage cost. Existing application HASHes need [copy or adoption](driver-reference.md#existing-hash-collections-redis-adbc)
before they appear as SQL tables. These operations now create private managed
copies; refresh explicitly to observe later application changes. See the
[current snapshot storage contract](snapshots.md) before opening an existing
database; legacy driver catalogs are not upgraded.

## Install without building

For native clients such as DuckDB, use the [managed native installer](native-installation.md)
for automatic downloads, checksum verification, stable library paths, upgrades
and uninstall. The Python wheel path below remains the simplest Python setup.

Python 3.14 or newer is required for the package and integrations. Wheels include the native library for Linux x86-64/ARM64
(glibc 2.28+) and macOS ARM64 (macOS 15+). Windows, macOS Intel and musl Linux
have no published wheels. Installing a driver does not start a Redis server.

```sh
python -m pip install 'adbc-driver-redis[dbapi]'
python -m adbc_driver_redis doctor --offline
```

Set `REDIS_URI` in your application's environment or secret manager. Examples
below read it rather than embedding credentials. An explicit ACL username and
nonempty password are required, along with RESP3 and Redis Functions. Use
`redis://username:password@host:port/0` for plaintext or
`rediss://username:password@host:port/0` for verified TLS, URI-encoding reserved
characters. Replace the example credentials with your configured ACL credentials.
See [function initialization and ACL permissions](driver-reference.md#acl-users).
Use the deployment's endpoint and port, rather than assuming 6379.

```sh
export REDIS_URI='redis://app:YOUR_URL_ENCODED_PASSWORD@localhost:6379/0'
python -m adbc_driver_redis doctor
```

### Automatic Functions setup

The driver bundles its Functions library and installs it automatically when it
first connects to a server where that version is missing. No Lua files or manual
`FUNCTION LOAD` command are needed. Supply an explicit ACL username and password;
the connecting user needs its normal application permissions, `+fcall`,
`+fcall_ro`, and `+function|load` when installation is needed. The online `doctor` command above
exercises this same setup path.

For restricted application users, run `doctor` first using a trusted setup user's
credentials supplied through the environment or secret manager. After it succeeds,
applications can connect with their own ACL credentials, `+fcall` and
`+fcall_ro` without `+function|load`. Repeat the setup with the new driver before deploying an upgrade
that changes its bundled library, and initialize new Cluster nodes before restricted
clients use them. Existing libraries coexist. See the
[ACL reference](driver-reference.md#acl-users) for the full application grants;
FCALL and FCALL_RO alone do not authorize SQL data access.

`doctor` returns 0 when requested checks pass, 1 on a diagnostic failure and 2
for invalid arguments. Without a URI it runs offline. `--offline` ignores
`REDIS_URI`; `--uri` overrides the environment but may expose credentials in
shell history/process arguments. Raw native errors and URI values are not printed.
Online checks first report Redis capabilities for the selected table mode. The
inspection verifies RESP3 and `FT._LIST`, reads the eviction policy and uses
`COMMAND INFO` for the common, mode-specific, and optional `ARROW.*` commands
known to the driver. `MISSING` means Redis returned evidence that the command
or setting is absent. `DENIED` means the ACL blocked the check. `UNKNOWN` means
the inspection could not verify it. Cluster API inspection samples individual
primaries. Registered commands can still be restricted by ACLs, server options,
or storage mode. Arrow command registration is optional for the driver.

Doctor then opens a normal driver connection, including its metadata setup and
recovery, and fetches and validates `SELECT 1`. The capability report is
informational and remains visible if the connection or query fails. The output
reports the selected transport (Arrow or go-redis) and the `CLIENT SETINFO`
values sent for that transport. The library
name also carries the configured table mode (`managed`, `unmanaged`, or `live`). Redis may
refuse this metadata, so the output reports the values sent even without
`+client|setinfo`. Manifest checks report the transport and identity separately
for each driver they load. Read/write timeouts are set to five seconds per command;
connection retries and URI settings can make the total run longer. A successful
plaintext connection does not test TLS. Use your actual `rediss://` endpoint to
check TLS, leaving certificate verification enabled.
For a private CA, add `--ca-file /path/to/ca.pem`. The trust bundle applies to
capability inspection, the direct connection and both manifest discovery checks.

By default `doctor` checks live HASH tables. `--mode` applies to capability
inspection, the direct connection and both manifest discovery checks. Choose
the [table mode](managed-vs-unmanaged-tables.md) your application uses.

- `--mode live` sets `adbc.redis.live_tables=true`, as [live HASH table](live-hash-tables.md)
  clients do.
- `--mode managed` selects managed tables, including for OLAP workloads.
- `--mode unmanaged` sets `adbc.redis.foreign_indexes=true` with mode `unmanaged`,
  as [unmanaged foreign-index](unmanaged-tables.md#register-foreign-indexes) clients
  do. It uses discovery `existing`, so `doctor` registers no application indexes.
  For tables from unmanaged HASH adoption, use the mode of the application's
  connection.

On a database whose application Search indexes exist before the driver's catalog,
managed setup refuses the connection. Live and unmanaged modes create the catalog
next to those indexes.

`--mode live` also fails on a [managed schema named `redis_live`](live-hash-tables.md#a-managed-schema-named-redis_live)
left by driver releases v0.0.23 to v0.0.29, and names the fix.

Every mode fails unless the database's eviction policy is `noeviction`, and
`doctor` says so. Redis Cloud databases start with `volatile-lru`; see the
[server requirements](driver-reference.md#prerequisites).

`doctor` checks connection setup, not table grants, so a pass does not prove that
a user can read or write a given table. For example, live tables also need the
source key pattern, `+scan` and, for registration, `+hkeys`; see
[live table permissions](live-hash-tables.md#permissions). On the Cluster API, a
user without `+cluster|shards +cluster|slots +command` cannot connect in any mode;
`doctor` fails and names those commands. On Redis Flex, the option's default
`adbc.redis.flex=auto` picks Flex mode only when the user may run Flex detection.
A user without those permissions, such as the read-only user, gets the non-Flex
default mode. Doctor can pass in that case. Set `adbc.redis.flex=true` on the
application connection to read Flex tables with such a user. See
[selecting the mode](redis-flex.md#selecting-the-mode).

See [driver installation for all 50 integrations](integration-installation.md) for
the complete package/placement matrix and automated release distributions.

## Pick an integration

| Tool | Install/configure | Detailed guide |
|---|---|---|
| pandas / Polars | Install the `pandas` or `polars` extra; use the bundled driver | [pandas](integrations/pandas.md), [Polars](integrations/polars.md) |
| SQLAlchemy | Install the `sqlalchemy` extra; use `redis+adbc://` or `rediss+adbc://` | [SQLAlchemy](integrations/sqlalchemy.md) |
| Superset 6.1 | Unsupported on Python 3.14+; the adapter moved to redis-adbc-integrations | [Superset](integrations/superset.md) |
| Dagster | Install the `dagster` extra; use RedisADBCIOManager or the documented ADBCResource path | [Dagster](integrations/dagster.md) |
| DuckDB | Choose `redis_adbc`, which has the driver built in and reads only, or `adbc_scanner` with this driver for catalogs and writes | [DuckDB](duckdb.md) |
| Airflow | Install the `airflow` extra in every task environment; use RedisAdbcHook | [Airflow](integrations/airflow.md) |
| Prefect / dlt | Install the corresponding extra and configure the task/destination | [Prefect](integrations/prefect.md), [dlt](integrations/dlt.md) |
| Ray Data / Dask | Install the corresponding extra in every worker environment | [Ray](integrations/ray.md), [Dask](integrations/dask.md) |
| dbt | Install/configure the separate Redis adapter | [dbt adapter](https://github.com/redis/redis-dbt-adapter/tree/main/v1) |
| Spark / Databricks | Custom Python integration, or evaluate a separate Flight SQL server and JDBC client | [Ecosystem comparison](data-engineering-adbc-support.md) |
| Kafka Connect / Flink / Beam / NiFi | Custom integration, or evaluate the tool's JDBC path with Flight SQL | [Ecosystem comparison](data-engineering-adbc-support.md) |
| Fabric / Power Query | Custom connector and gateway deployment required; native Windows wheels unavailable | [Ecosystem comparison](data-engineering-adbc-support.md) |
| Fivetran / Airbyte / Trino | Custom connectors or separate projects; installing an ADBC wheel alone is insufficient | [Ecosystem comparison](data-engineering-adbc-support.md) |
| Snowflake / BigQuery | External ingestion pipeline; driver installation does not create native warehouse federation | [Ecosystem comparison](data-engineering-adbc-support.md) |

The [dedicated integration guides](integrations/README.md) document runnable
examples, version requirements and limitations. The [50-tool ecosystem comparison](data-engineering-adbc-support.md)
records test evidence and distinguishes candidate paths from implemented helpers.
Repository capabilities may require a newer build than the latest published wheel;
check the relevant guide before assuming an installed release includes a helper.

## Python DataFrames and DB-API

Python clients using this package resolve the bundled library automatically;
they do not need manifests. Install pandas or Polars only when using that example.

```python
import os
from adbc_driver_redis import dbapi

with dbapi.connect(os.environ["REDIS_URI"]) as conn:
    with conn.cursor() as cur:
        cur.execute("SELECT 1 AS one")
        print(cur.fetch_arrow_table())
```

```python
import os
import pandas as pd
from adbc_driver_redis import dbapi

with dbapi.connect(os.environ["REDIS_URI"]) as conn:
    print(pd.read_sql("SELECT 1 AS one", conn))
```

```python
import os
import polars as pl

print(pl.read_database_uri("SELECT 1 AS one", os.environ["REDIS_URI"], engine="adbc"))
```

To query application data, replace the constant query with a SQL table already
created, ingested or adopted through the driver. Current source builds default to live mode and schema `redis_live`; explicitly
select managed ownership and schema `public` for OLAP workloads and benchmarks.

## SQLAlchemy and Superset

SQLAlchemy URLs add `+adbc` to the Redis scheme. This example preserves URI
encoding and TLS when converting an existing Redis URI:

```python
import os
from sqlalchemy import create_engine, text
from sqlalchemy.engine import make_url

url = make_url(os.environ["REDIS_URI"])
if url.drivername not in ("redis", "rediss"):
    raise ValueError("Expected redis:// or rediss://")
engine = create_engine(url.set(drivername=url.drivername + "+adbc"))
try:
    with engine.connect() as conn:
        print(conn.execute(text("SELECT 1 AS one")).all())
finally:
    engine.dispose()
```

Superset 6.1 is unsupported on Python 3.14+. For Superset, use the
[moved guide](https://github.com/Redislabs-Solution-Architects/redis-adbc-integrations/blob/main/docs/integrations/superset.md);
restoration issue [#471](https://github.com/redis/redis-adbc-driver/issues/471) is closed.

## DuckDB and other native ADBC clients

Register the wheel's library for tools that load drivers by name:

```sh
python -m adbc_driver_redis install-manifest --user
python -m adbc_driver_redis doctor --check-manifests
```

The second command uses `REDIS_URI` and tests both `redis` and `rediss` driver
names against that same endpoint. It verifies discovery and query execution;
it tests TLS only if the endpoint URI uses `rediss://`.

Use `--venv` instead of `--user` for clients using an active Python environment's
manifest directory. A separate DuckDB process must search that location too;
otherwise use user registration or a shared custom manifest directory:

```sh
python -m adbc_driver_redis install-manifest --directory /path/to/manifests
export ADBC_DRIVER_PATH=/path/to/manifests
python -m adbc_driver_redis doctor --check-manifests
```

Manifests contain absolute paths into the installed package. Keep that environment
in place and rerun registration after moving, replacing or deleting it. A service
must run as the same user or receive `ADBC_DRIVER_PATH` in its own environment.

In DuckDB, after registration:

```sql
-- DuckDB 2.0 uses Query.Farm's signed extension repository.
SET allow_extension_repositories = 'allowed';
CREATE EXTENSION REPOSITORY IF NOT EXISTS query_farm
  WITH PREFIX 'https://duckdb-extensions.query.farm';
INSTALL adbc_scanner FROM query_farm;
LOAD adbc_scanner FROM query_farm;
ATTACH 'redis://app:YOUR_URL_ENCODED_PASSWORD@localhost:6379/0' AS r (TYPE adbc, driver 'redis', READ_ONLY);
SELECT * FROM adbc_scan('r', 'SELECT 1 AS one');
DETACH r;
```

This uses `adbc_scanner`. Use your client’s parameter support for
credentials. See [DuckDB setup](duckdb.md) for telemetry settings, writes,
schema names and version limits. If you only read, the separate
[`redis_adbc` extension](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb/blob/main/README.md) has the driver built in, so it needs no
manifest, and has its own SQL; [Choose an extension](duckdb.md#choose-an-extension)
compares the two and gives its registry status.

For native-only installations, download the matching archive and checksum from
[GitHub releases](https://github.com/redis/redis-adbc-driver/releases), verify
the SHA-256, extract into a stable directory, then run `./install.sh --user` there.
The native installer requires Python 3.14+ without additional Python packages.
The Python `doctor` command requires the Python package; it is not in native tarballs.

For a managed installation, use [install, upgrade and uninstall](native-installation.md)
instead of unpacking into a temporary directory. The existing tarball installer
remains available for manual library placement.

## Airflow

Use the package's `RedisAdbcHook` and the [dedicated Airflow guide](integrations/airflow.md),
which covers provider compatibility, autocommit handling, worker installation,
connection extras and a runnable TaskFlow DAG. Generic AdbcHook defaults need
special care; use the Redis helper for the documented get_records() behavior.
The generic-hook limitation is reported upstream as
[apache/airflow#76273](https://github.com/apache/airflow/issues/76273) (open,
needs-triage when checked on 2026-11-24).
