# DuckDB

Start with [driver installation and diagnostics](setup.md#duckdb-and-other-native-adbc-clients)
to verify the library and driver-name discovery before configuring DuckDB.

The standalone [`redis_adbc` extension](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb/blob/main/README.md) targets
DuckDB 2.0 and embeds
the driver for streaming SELECT queries without a separate driver installation.
Each driver release gets a matching extension release (extension `vX.Y.Z` embeds
driver `vX.Y.Z`) after the extension passes its tests with that driver.
The [DuckDB community registry](https://duckdb.org/community_extensions/extensions/redis_adbc.html)
builds each release separately, so it can trail the latest extension release.
On 2026-12-07 it served extension 0.0.34 for DuckDB 2.0.1 on Linux amd64/arm64
and macOS arm64, and the older 0.0.31 build (reported as `v0.1.0`) for DuckDB
2.0.0. On Ubuntu 24.04 (glibc 2.39) `INSTALL redis_adbc FROM community`
succeeded for both Linux builds, but `LOAD redis_adbc` then failed with
`cannot allocate memory in static TLS block`, in the CLI and in Python
([extension issue #26](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb/issues/26)).
On the same hosts on 2026-12-08 (UTC), the extension's GitHub release
[v0.0.34-1](https://github.com/Redislabs-Solution-Architects/redis-adbc-duckdb/releases/tag/v0.0.34-1)
loaded in the DuckDB 2.0.1 CLI and in Python, and `redis_adbc_scan` returned a
constant one-row query from Redis 8.
macOS was not checked. Until a registry build loads on Linux, use the extension's
[release binaries or a source build](integration-installation.md#native-clients-r-and-duckdb)
and check that `LOAD` succeeds.
The integration below uses the
existing `adbc_scanner` extension and supports attached catalogs and writes.

**Recommended Redis configuration:** Redis Search (Query Engine) enabled
and query performance factor (QPF) set to **4×** where supported.
Search is required; 4× QPF is recommended for concurrent query performance
and needs sufficient server CPU capacity. Configure these on the Redis server;
see [server requirements](driver-reference.md#server-requirements) and the
[QPF benchmarks](driver-reference.md#query-performance-factor-qpf).

Python integration CI selects the latest stable DuckDB **2.0.x** with
`duckdb==2.0.*`. It builds a pinned commit of
[Query.Farm's v2.0 source](https://github.com/Query-farm/adbc_scanner/tree/v2.0)
against the selected DuckDB release to validate a known source and matching ABI.
The pinned commit, `ec1f2c2c06`, includes the automatic
[partitioned reads](#partitioned-reads-from-read_only-attachments) described below.
End users can first try the signed Query.Farm
repository below; its DuckDB 2.0.0 packages were verified on macOS ARM64 and
Linux ARM64 in an isolated installation journey. `ADBC_SCANNER_EXTENSION` points
the integration test at that local unsigned build; installation and loading
failures remain test failures.

[Query.Farm's adbc_scanner](https://query.farm/products/extensions/adbc_scanner/)
loads the native driver into DuckDB. Install a driver manifest first (see
[Python and native installation](python-integrations.md#install-and-discover-the-driver)),
or replace `driver 'redis'` below with the absolute library path.

When loaded, this extension sends its version and DuckDB's version/platform to
Query.Farm unless `QUERY_FARM_TELEMETRY_OPT_OUT` is set. To opt out, set that
environment variable before launching DuckDB:

```sh
export QUERY_FARM_TELEMETRY_OPT_OUT=1
```

```sql
-- DuckDB 2.0 uses Query.Farm's signed extension repository.
SET allow_extension_repositories = 'allowed';
CREATE EXTENSION REPOSITORY IF NOT EXISTS query_farm
  WITH PREFIX 'https://duckdb-extensions.query.farm';
INSTALL adbc_scanner FROM query_farm;
LOAD adbc_scanner FROM query_farm;
ATTACH 'redis://localhost:6379/0' AS r (TYPE adbc, driver 'redis', READ_ONLY);
SELECT * FROM r.public.orders LIMIT 10;
USE r.public;
SELECT * FROM orders LIMIT 10;
SELECT * FROM adbc_scan('r', 'SELECT country, COUNT(*) AS n FROM public.orders GROUP BY country');
USE memory; -- switch away from the attached default catalog before detaching
DETACH r;
```

If a binary for your exact DuckDB release/platform has not been published,
build the upstream v2.0 source against that release, as CI does. Do not use a
binary built for a different engine version. The standalone `redis_adbc`
extension is built separately from this repository; it is not `adbc_scanner`.

Use the driver's actual schema (`public` by default, configurable through
`adbc.redis.default_schema`). Current adbc_scanner reads the connection's default
schema; older builds defaulted to `main`, so explicit `r.public.orders` is also
portable across those versions.

For writes, attach without `READ_ONLY` and run outside an explicit transaction:

```sql
ATTACH 'redis://localhost:6379/0' AS r (TYPE adbc, driver 'redis');
CALL adbc_execute('r', 'CREATE TABLE IF NOT EXISTS public.duckdb_orders (id integer, country text)');
SELECT * FROM adbc_insert(
  'r', 'duckdb_orders',
  (SELECT * FROM (VALUES (1, 'US'), (2, 'CA')) AS source(id, country)),
  mode := 'append'
);
SELECT o.id, o.country, c.label
FROM r.public.duckdb_orders o
JOIN (VALUES ('US', 'United States'), ('CA', 'Canada')) c(code, label)
  ON o.country = c.code;
DETACH r;
```

Current community builds also support `INSERT INTO r.public.t` and
`CREATE TABLE r.public.t AS SELECT ...` in autocommit. This was verified with
DuckDB 1.5.6 and the current v1.5 community extension. Older extension builds
reject those writes; upgrade the extension or use `adbc_insert` / `adbc_execute`.
The upstream changes are tracked by
[adbc_scanner #20](https://github.com/Query-farm/adbc_scanner/issues/20) and
[#19](https://github.com/Query-farm/adbc_scanner/issues/19).

The driver still cannot provide multi-statement transactions. A write inside
`BEGIN` fails before changing rows; `ROLLBACK` does not become a no-op successful
transaction. Autocommit statements can partially apply on failure. `READ_ONLY`
rejects writes through the attachment, including the write functions; it is not
a substitute for Redis ACL permissions.

`adbc_scan` sends its SQL to the driver, which uses Redis Search pushdown when
safe. SQL over `r.public.t`, including local joins/aggregates, is planned by
DuckDB. Our three-row smoke query `SELECT country ... WHERE id=1` showed an
`ADBC_SCAN_TABLE` with `Filters: id=1` and projections `id,country` in `EXPLAIN`;
this establishes filter delivery to the scan, not a throughput claim or proof
that every predicate executes in Redis. Use `adbc_scan` with an explicit remote
predicate when remote execution matters, and inspect/measure your own queries.

[Columnar's separate adbc extension](https://github.com/columnar-tech/duckdb-adbc-client)
(`read_adbc`) has not been tested here. Its commands and capabilities are not
interchangeable with these examples.

## Partitioned reads from READ_ONLY attachments

Scanner revision `ec1f2c2c06` (merged upstream on 2026-11-29 as
[adbc_scanner #22](https://github.com/Query-farm/adbc_scanner/pull/22)) and later
read the tables of a `READ_ONLY` attachment through the driver's
[partitioned reads](driver-reference.md#adbc-partitioned-reads) in autocommit.
`SELECT extension_version FROM duckdb_extensions() WHERE extension_name = 'adbc_scanner'`
reports the loaded revision. No scanner option is needed: the earlier candidate's
`scan_threads` option was removed, and the Redis driver now rejects it as an
unknown database option. The driver splits each generated single-table SELECT into up to
`adbc.redis.partition_count` partitions (default 8). DuckDB reads at most the
smaller of that count and its `threads` setting at once, and each active reader
opens another Redis connection with the attachment's options. Extra ATTACH
options are passed to the driver, for example
`"adbc.redis.partition_count" '4'`.

Read-write attachments, explicit transactions, `adbc_scan`, `adbc_scan_table` and
pipelines that can stop early (such as streaming `LIMIT`) keep one stream. A
table or query the driver cannot partition returns `NOT_IMPLEMENTED`, and the
scanner falls back to one stream. Any other refusal fails the query without a
retry: for example, a Search index that is still indexing, or an ACL user without
`FT.INFO` (part of the documented
[read-only command profile](driver-reference.md#acl-users)). Partitioned
results have no order, so use `ORDER BY` where order matters. Each table scan
keeps its own statement snapshot; DuckDB does not get one snapshot across tables.

## Driver loading and credentials

Current scanner builds refuse `ATTACH ... (TYPE adbc)` while DuckDB's
`enable_external_access` is false. The global `adbc_allowed_drivers` setting can
restrict which `driver` values ATTACH loads. Entries must match exactly, so
`redis` and an absolute library path are separate entries. While it is set,
connection profiles and `search_paths` are refused. The scanner masks URI
passwords and credential values such as `password=` and `token=` in secrets,
`duckdb_databases()` and driver error messages.

## Rerun the guide SQL

With DuckDB 2.0 and the native Redis driver installed, set `REDIS_URI` to a
dedicated local Software database, then run from the repository root:

```sh
python python/scripts/check_integration_guide.py duckdb
```

The checker executes both SQL blocks above using a temporary driver manifest and
extension directory. It creates sample `public.orders` rows and checks the
written `public.duckdb_orders` rows, then removes both tables. It refuses to run
if either table already exists. The signed Query.Farm extension is downloaded
on first use. This covers `adbc_scanner`; the standalone `redis_adbc` extension
has its own build and tests. See the [guide results](sdlc/changes/integration-guides-262/validation.md).
