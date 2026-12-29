# Live HASH tables

Live HASH tables and their Arrow ingestion modes are included in
[v0.0.30](https://github.com/redis/redis-adbc-driver/releases/tag/v0.0.30) and later.

Live MERGE, incremental collection streaming and registration evolution require
a source build containing #553–#555. Check release notes for packaged availability.

Live tables are a third ownership mode: **your application owns the HASHes; the
driver owns the SQL definition and its Search index**. SQL and Redis clients
read and write the same keys. There is no managed data copy and no refresh step.

| | Managed tables and imports | Unmanaged application data | Live HASH tables |
|---|---|---|---|
| Data owner | Driver | Application | Application |
| Index manager | Driver | Application or another tool | Driver |
| Direct Redis edits | Unsupported | Yes | Yes |
| SQL reads and writes | Yes | Yes, with explicit unmanaged registration and a compatible application index | Yes, against original HASHes |
| Consistency | Managed statement snapshots and atomic supported writes | Application's Redis operations | Live reads and per-row writes; concurrent changes can interleave |
| Data duplication | Imports make a private copy | None required | None |

## Register a collection

Start with existing HASHes under an application prefix, for example
`app:users:alice` with fields `name` and `age`. Build the command-line tool with
`make -C go adbc-cli`, and use your configured `REDIS_URI` for the server.

```sh
go/build/redis-adbc live register -prefix app:users: -table users
go/build/redis-adbc live register -prefix app:users: -table users -apply
```

The first command previews the inferred SQL columns. The second registers the
collection and creates its index. Existing HASHes are scanned to establish a
fixed schema; registering an empty collection without inferable fields is not
supported. `-type`, `-rename`, `-encoding` and `-index-columns` provide the same
column shaping controls as HASH adoption. New HASH fields do not automatically
become SQL columns.

Enable `adbc.redis.live_tables=true` as a database or connection option. Registered
tables appear in the `redis_live` schema, or in a [named live schema](#live-schemas-and-sql-ddl)
selected with `-schema`. The `redis_live` name must not already be used by a
[managed schema](#a-managed-schema-named-redis_live), and it is reserved for new
schemas. For the ACL grants, see [Permissions](#permissions). Each live schema holds at most
1,024 registrations, each with at most 1,024 columns and a 1 MiB
definition. Prefixes and column names must be valid UTF-8; row keys may contain
binary suffixes.

```sql
SELECT __key, name, age FROM redis_live.users;

-- Omit __key to generate app:users:<uuid> with GEN_RANDOM_UUID().
INSERT INTO redis_live.users (name, age)
VALUES ('Bob', 40) RETURNING __key;

-- An explicit Redis key is also supported.
INSERT INTO redis_live.users (__key, name, age)
VALUES ('app:users:carol', 'Carol', 42);

UPDATE redis_live.users SET age = 41
WHERE __key = 'app:users:carol';

DELETE FROM redis_live.users WHERE __key = 'app:users:carol';
```

`__key` is the original Redis key. Omitting it, or specifying `DEFAULT`, uses
the SQL default `<registered-prefix> || GEN_RANDOM_UUID()::TEXT`, evaluated
separately for every inserted row. Use `RETURNING __key` to retrieve generated
keys. An explicit key is preserved, explicit NULL is rejected, and an existing
key is refused, including one created concurrently. [Unmanaged SQL INSERTs](unmanaged-tables.md#read-and-write-the-original-keys)
also generate prefixed UUID keys when `__key` is omitted or supplied as `DEFAULT`; unmanaged Arrow
ingestion requires explicit keys. A key
under the prefix with another colon after that prefix belongs to a nested
collection and is excluded. No
internal row ID or version fields are added to the HASHes.

Arrow SQL scans in the fastest profile can read keys with a shared hash tag
in one bounded `ARROW.HMGET.PRESENT` request. Each returned presence bit belongs
to the same HASH image as the requested fields, so an existing row whose
requested fields are all NULL still contributes a row. The path requires the
module command and native `HGETALL` permission for each key. Candidate lookup
and registration validation still surround the source read.

An application can use ordinary `HGETALL`, `HSET`, `HDEL`, `DEL` and expiry on those
same keys. Updates through SQL preserve the key's TTL and unrelated fields.
SQL NULL removes the corresponding field; an UPDATE that would remove the last
field is refused because Redis would delete the entire HASH. DELETE deliberately
deletes the selected source HASHes.

## SQL and Redis client example

Use the Redis fixture and Python environment from the
[README quick start](../README.md#quick-start), with the virtual environment
active and connection environment loaded. Use v0.0.30 or later, or a current
source build. Register the example collection once.
Install the Redis Python client:

```bash
python -m pip install redis
```

This example creates an application HASH, registers its collection, inserts a row
through SQL, and edits that same row through a Redis client. The driver creates
and maintains the Search index.

```python
import os
import subprocess
import redis
from adbc_driver_redis import dbapi

uri = os.environ["REDIS_URI"]
redis_options = {"decode_responses": True}
if uri.startswith("rediss://") and os.environ.get("SSL_CERT_FILE"):
    redis_options["ssl_ca_certs"] = os.environ["SSL_CERT_FILE"]
r = redis.Redis.from_url(uri, **redis_options)
r.hset("demo:users:seed", mapping={"name": "Ada", "age": 37})

# Register once; the application HASHes stay where they are.
subprocess.run(
    ["go/build/redis-adbc", "live", "register",
     "-prefix", "demo:users:", "-table", "users", "-apply"],
    check=True, stdout=subprocess.DEVNULL,
)

with dbapi.connect(uri, db_kwargs={"adbc.redis.live_tables": "true"}) as conn:
    with conn.cursor() as cur:
        cur.execute("""
            INSERT INTO redis_live.users (name, age)
            VALUES ('Grace', 40) RETURNING __key
        """)
        key = cur.fetch_arrow_table()["__key"][0].as_py()
        print(r.hgetall(key))          # Read the SQL-created HASH directly.
        r.hset(key, "age", 41)         # Edit it with a Redis client.
        cur.execute("SELECT name, age FROM redis_live.users WHERE __key = ?", (key,))
        print(cur.fetch_arrow_table()) # SQL reads the updated value.
```

## Consistency and schema

Live tables have no managed statement snapshot. Queries, joins and cursor pages
can observe changes made while they run. Search-based reads follow the index's
visibility; an exact `__key` lookup fetches the current HASH directly. SQL updates
are atomic per row, but a statement affecting many rows can partially apply
before a failure. A lost response can leave a row's outcome uncertain. When Redis
refuses a row's write, or a table creation's registration, with its own ACL check
before running it (`NOPERM`), the error is SQLSTATE 42501 (ADBC `UNAUTHORIZED`)
and says that the row is unchanged or that nothing was registered. A refusal from
inside a running write, or a refusal combined with a lost reply, still reports an
uncertain outcome. Do not automatically retry a failed write unless the
application can resolve its effect.

SQL expressions are evaluated from the matched row. A concurrent writer can
change it before the SQL write, so read-modify-write expressions such as
`age = age + 1` can lose an intervening update. Deleting and recreating a key does
not give it a new identity visible to the driver. An UPDATE does not recreate a
missing HASH; a row that disappears during mutation causes a conflict error,
and earlier row changes can remain applied. These rules differ from managed
statement publication.

Direct writes must keep the registered field encodings and SQL types valid.
They bypass SQL validation. Index failures or an unavailable/rebuilding index
cause queries to fail rather than silently accept that index as complete. Field
names beginning with `__` are reserved. Do not change or delete driver-owned
indexes or control metadata directly.

This mode supports SELECT, INSERT, UPDATE, DELETE, MERGE, RETURNING and TRUNCATE.
SQL writes to live tables may read live, managed and temporary tables, and views
over them. Each managed or temporary source is read once into memory, under one
read snapshot shared by all of the statement's managed sources. One statement may
read at most 100,000 such rows (SQLSTATE 54000 beyond that), and its predicates
are not pushed into that read.

Managed writes may read live tables as sources too: `CREATE TABLE … AS SELECT`,
`INSERT … SELECT`, MERGE sources, `UPDATE … FROM`, `CREATE VIEW` and materialized
views, managed or temporary. Live rows are read as they are when the statement
runs; they are not frozen, but the managed target still publishes atomically. A
managed view over a live table reads current live rows on each query. Live tables
are never targets of managed DDL or DML such as CREATE INDEX or COMMENT ON. Shared
managed read snapshots, retained execution and modifying CTEs are not supported
for live tables. The only SQL DDL for live tables is `CREATE TABLE` (including `AS
SELECT`), `DROP TABLE` (unregister), `ALTER TABLE … RENAME TO` and `TRUNCATE`,
plus schema-level DDL for [live schemas](#live-schemas-and-sql-ddl).
Compatible column and index changes use the explicit [evolution workflow](#evolve-a-live-registration). Ordinary SELECTs may
join live and managed tables; only the managed portion is frozen.

TRUNCATE on a live table deletes every row HASH directly under its registered
prefix. It uses the same type-checked delete as DELETE, in pipelined batches of
128, with a registration identity check before each batch. Nested-collection keys,
non-HASH keys, the registration and the index stay. TRUNCATE is not atomic:
application writes can add rows meanwhile, and a failure can leave earlier batches
deleted. An uncertain reply is never resent. The error reports the acknowledged
deletions as a lower bound. A live table cannot be truncated in one statement with
a table that is not live. `RESTART IDENTITY` has no effect, because live tables
have no row-ID sequence.

MERGE uses the same live-source write paths. It evaluates the join, WHEN clauses,
type checks, duplicate-target checks and RETURNING expressions before mutations,
then applies updates, deletes and inserts in that order. Successful affected-row
counts include all three actions; DO NOTHING contributes zero. RETURNING supports
`merge_action()` and the source/target columns. A failed statement does not return
a complete RETURNING result or a reliable count of earlier source changes;
inspect application data before deciding how to recover. Each source UPDATE or
DELETE checks registration identity before its row mutation. An uncertain reply
stops the statement without replay. Concurrent application edits can still
interleave between those checks and mutations. Managed and temporary MERGE
sources are read into memory as described above. Modifying CTEs remain excluded
from live writes.

## Permissions

Live tables need more than the driver's
[writer profile](driver-reference.md#acl-users). Grant the application's source
key pattern (for example `~app:users:*`) and the commands each operation needs:

| Operation | Also needs |
| --- | --- |
| INSERT, Arrow `append`, `create_append` to an existing table, and UPDATE or DELETE restricted to `__key` | the source key pattern |
| Reads, MERGE, and UPDATE or DELETE without a `__key` restriction | the source key pattern and `+scan` |
| SQL `CREATE TABLE`, Arrow `create` and `create_append` creation | `+scan` and a key pattern covering the new prefix |
| `redis-adbc live register` and `live evolve` | the source key pattern, `+scan` and `+hkeys` |
| `redis-adbc live resume` | the same as the operation it resumes, including a key pattern covering the prefix |
| Arrow `replace` | the source key pattern, `+scan`, `+dump` and `+pexpiretime` |
| `CREATE SCHEMA`, `ALTER SCHEMA … RENAME` and `DROP SCHEMA … CASCADE` of a [live schema](#live-schemas-and-sql-ddl) | nothing beyond the writer profile; tables inside it follow the rows above |
| Flex wide mixed UPDATE or MERGE after a native Lua argument refusal | `+pexpiretime +persist +rename` for the same-slot scratch HASH publication |

- Without the key pattern, Search refuses the live index, and every statement
  on the table fails with `live table index is unavailable: NOPERM`.
- A statement without a key restriction finds its rows by scanning the
  registered prefix (`SCAN … TYPE hash`), not through the index. Creation checks
  that the new prefix is empty the same way. Without `+scan` they fail with
  `SCAN failed: NOPERM`.
- The default prefix of an SQL-created table is `<schema>:<table>-<id>:`, so a
  table in `redis_live` needs a pattern such as `~redis_live:*`, or a
  `WITH (prefix = …)` inside the granted pattern. Without it, creation is
  refused with `bounded Search reads require FT.INFO permission`, and leaves a
  registration in the building state. `redis-adbc live resume` by the same user
  fails with `failed to read the search index: NOPERM`; after the grant it
  completes the table.
- Registration infers columns with `HKEYS`. Without it, registration fails with
  `HKEYS failed: NOPERM`. `redis-adbc live unregister` succeeded with the same
  profile.
- Arrow `replace` checks its commands before reading input. Without `+dump` and
  `+pexpiretime` it stops with `replacement permission preflight failed: NOPERM`
  and changes nothing. See the [replacement guide](unmanaged-arrow-replace.md)
  for the full command list.
- SQL `CREATE TABLE` and Arrow `replace` read every Search index definition
  first. One index whose prefix the user may not read, even on an unrelated
  prefix, makes `CREATE TABLE` fail with `cannot verify that no Search index
  covers prefix …: N index definitions are unreadable` and `replace` fail with
  `replacement with unreadable index definitions is not supported`.
- Cluster API clients also need `+cluster|shards +cluster|slots +command`.

A [read-only user](driver-reference.md#acl-users) provisioned from
`redis-adbc reader-acl -live-tables` reads live tables, in `redis_live` and in
named live schemas, once you add read access to the source pattern (for example
`%R~app:users:*`) and `+scan`. On Flex, this reader scans the source prefix and
evaluates the full SQL predicate from the HASH values with those same grants.
The option adds `%R~adbc:{meta}:live:1:*` for the
live registrations and `%R~adbc:{meta}:snapshot:17:workspace:*:live_schemas` for
the names of live schemas. Both hold table definitions, not row values. The
policy can't know the source pattern, and it leaves out `+scan` because `SCAN`
ignores key patterns: a reader with it listed every key name in the database,
not just its source keys. Without the option, a statement on a table in
`redis_live` fails with `failed to read live registration: NOPERM`, and one on a
table in a named live schema fails with
`snapshot metadata object unavailable: NOPERM`. The read-only user's INSERT, UPDATE, DELETE,
MERGE, Arrow ingestion, `live evolve`, schema changes and table creation are
refused with `NOPERM`, and the source HASHes and indexes stay unchanged. A
refused UPDATE or DELETE reports SQLSTATE 42501 (ADBC `UNAUTHORIZED`) and says
that the row is unchanged. It still says that earlier row changes may have
applied, because a statement writes its rows one at a time. MERGE writes its
updates, then its deletes, then its inserts: a MERGE refused at an update or a
delete reports the same, and one with only insert actions fails with `failed to
insert adopted row: NOPERM`. A refused SQL `CREATE TABLE` or Arrow `create`
reports SQLSTATE 42501 and says that no registration or prefix claim was
written. A refused `live evolve` still says `live evolution transition outcome
uncertain`.

`python -m adbc_driver_redis doctor --mode live` opens a live-table connection
but reads no table, so it passes without these grants. Verified for `redis_live`
on Redis Software 8.8, with and without the OSS Cluster API; named live schemas,
MERGE, `live evolve`, `live resume` and Arrow `create_append` and `replace` were
verified with restricted users on Redis Software 8.8 without the Cluster API.

## A managed schema named redis_live

Driver releases v0.0.23 to v0.0.29 predate live tables. They accepted
`CREATE SCHEMA redis_live` as an ordinary managed schema. Current drivers still
read that schema on connections without live tables. Every live-table
connection, and `redis-adbc live register`, fails instead with
`redis_live already exists as a managed schema`, and
`python -m adbc_driver_redis doctor --mode live` reports it.

To use live tables, copy the schema's tables elsewhere, then drop it on a
connection without `adbc.redis.live_tables`:

```sql
CREATE TABLE public.users AS SELECT * FROM redis_live.users;
DROP SCHEMA redis_live CASCADE;
```

A live-table connection refuses that `DROP SCHEMA` with the same error.
Verified with a schema created by v0.0.29 on Redis Software 8.8, with and
without the OSS Cluster API.

## Evolve a live registration

`redis-adbc live evolve` (Go API: `EvolveLiveHashes`) changes the registered SQL
view and its driver-owned index while preserving every source HASH field, key
and TTL. This source-tree feature is not a claim about an existing wheel release.
Other SQL `ALTER TABLE` actions, `CREATE INDEX` and `DROP INDEX` remain unsupported
for live tables; `ALTER TABLE … RENAME TO` renames only the SQL registration.

Evolution requires source `SCAN` and `HGETALL`, index `FT.CREATE`, `FT.INFO` and
`FT.DROPINDEX`, and live control-metadata permissions. Its full validation scan
reads atomic native HASH images before admitting the definition transition.

Stop **all application and SQL writers, in-flight SQL writes, and other
registration administrators** before starting, and keep them stopped through
success, resume or cancellation. `-exclusive-quiescent` declares this condition;
the driver cannot fence independent application clients. Read the current index
identity from registration output or `information_schema.tables`.

```sh
# Preview the complete desired public column list and new index policy.
redis-adbc live evolve -table users -prefix app:users: \
  -expected-index '<current-driver-index>' -exclusive-quiescent \
  -columns name,age,email -index-columns age,email

# Apply the same operation after checking the preview.
redis-adbc live evolve -table users -prefix app:users: \
  -expected-index '<current-driver-index>' -exclusive-quiescent \
  -columns name,age,email -index-columns age,email -apply
```

`-columns` is the complete ordered set of public columns after any `-rename`
choices; `__key` stays implicit. Existing compatible source fields can be exposed,
SQL columns can be removed or renamed, and `-index-columns` changes which eligible
fields are indexed. A removed SQL column leaves its application HASH field intact.
Retained source fields keep their declared SQL type, native/text encoding and
text format. New fields use the registration inference rules and may use `-type`,
`-encoding` and `-rename`. Every selected field must exist in at least one source
HASH. Empty collections, empty public schemas, type/encoding conversions, source
field renames, data rewrites and destructive DDL are outside this subset.
Unrelated unselected fields do not participate in schema inference.

All supported changes build a fresh shadow index, including SQL-only renames;
there is no metadata-only fast path. The combined transition definition is bounded
to 1 MiB. A complete source scan validates selected
values before any transition. The source scan uses bounded native HASH fetch
pages and retains a key deduplication set proportional to collection size. The
fresh index must finish backfill with its exact expected definition and no
indexing failures before the definition switches. Nested keys remain excluded
from SQL rows, although the prefix index also indexes them under the ordinary
live registration rules.

A durable `evolving` state retains the old definition and candidate index identity;
`retiring` retains the new definition and old index identity until cleanup finishes.
New SQL operations fail explicitly during either state. Existing readers may finish
with the old definition or fail an identity check; this operation does not add a
source snapshot. Existing writers must already have stopped. The old index is
dropped **without DD**, and only then does the registration become ready.

After interruption, keep writers stopped and run:

```sh
redis-adbc live resume -table users -apply
```

Resume observes the recorded candidate and never resends `FT.CREATE`. Before the
definition switches, an observed failed candidate can instead be canceled:

```sh
redis-adbc live cancel-evolution -table users \
  -expected-index '<original-driver-index>' -apply
```

Cancellation restores the old definition and drops only the candidate index.
A direct recorded CREATE permission refusal also permits cancellation when no
candidate exists. If CREATE's outcome is uncertain and its index cannot be
observed, the transition and its identity remain reserved; absence does not
permit replay or forgetting a potentially delayed creation. Once retirement
starts, resume must finish the new definition rather than restore the old one.
Unregister refuses an unfinished evolution; finish resume/cancellation first.
Candidate/retired index cleanup is recoverable after a lost reply. Removing a
live registration still leaves source HASHes intact.

## Live schemas and SQL DDL

Source builds after v0.0.31 add SQL schema DDL for live tables. Check release notes
for packaged availability. Besides the built-in `redis_live`, you can create named
**live schemas**: SQL namespaces that hold only live registrations.

Current source builds default to `adbc.redis.live_tables=true`,
`adbc.redis.schema_ownership=live`, and default schema `redis_live`. SQL
`CREATE SCHEMA` creates live schemas. Existing schemas and tables retain their
ownership. OLAP workloads and benchmarks explicitly select
`adbc.redis.schema_ownership=managed`, `adbc.redis.default_schema=redis_managed`, and
`adbc.redis.live_tables=false`. Retained-result-only connections keep managed
defaults. Older releases retain their original defaults.

A default live destination still requires precreation with SQL before Arrow
append, or an explicit `ingest.live_source` empty prefix for Arrow creation.
Changing the default does not relax replacement consent or ownership checks.

```sql
CREATE SCHEMA IF NOT EXISTS analytics;   -- a live schema
ALTER SCHEMA analytics RENAME TO events;
DROP SCHEMA events CASCADE;              -- unregisters its tables; HASHes stay
```

```sh
go/build/redis-adbc live register -schema analytics -prefix app:users: -table users -apply
```

Python and other ADBC callers can target a live schema with ordinary statements and
`adbc_ingest(..., db_schema_name="analytics")`:

```python
with dbapi.connect(uri, db_kwargs={
    "adbc.redis.live_tables": "true",
    "adbc.redis.schema_ownership": "live",
}) as conn, conn.cursor() as cur:
    cur.execute("CREATE SCHEMA IF NOT EXISTS analytics")
    cur.adbc_statement.set_options(**{
        "adbc.redis.ingest.live_source": json.dumps({"prefix": "app:events:v1:"}),
    })
    cur.adbc_ingest("events", table, mode="create", db_schema_name="analytics")
```

| Statement | Live behavior |
|---|---|
| `CREATE SCHEMA [IF NOT EXISTS] s` | Creates a live schema when `schema_ownership=live`. `IF NOT EXISTS` is a no-op for any existing schema, live or managed, and never changes its ownership; without it an existing name is SQLSTATE 42P06. `CREATE SCHEMA IF NOT EXISTS redis_live` succeeds when live tables are enabled. |
| `DROP SCHEMA [IF EXISTS] s [CASCADE]` | A non-empty schema needs `CASCADE` (otherwise 2BP01). `CASCADE` unregisters every table first, then removes the schema. Source HASHes are never changed. |
| `ALTER SCHEMA s RENAME TO n` | Renames a live schema. Its tables, indexes and in-flight live statements are unaffected. Managed schemas cannot be renamed. |
| `CREATE TABLE [IF NOT EXISTS] t (col TYPE [NOINDEX] [COMMENT '…'], …) [WITH (prefix = '…')]` | Creates an empty live table in `redis_live` or a live schema, with a driver-owned index. Keys default to `<schema>:<table>-<id>:<uuid>`, with a new `<id>` for each table. See [SQL-created live tables](#sql-created-live-tables). |
| `CREATE TABLE t [WITH (prefix = '…')] AS SELECT …` | Runs the query first, then creates the table and inserts the rows as live HASHes. The query may read live, managed and temporary tables, under the [live write rules](#consistency-and-schema). |
| `TRUNCATE t [, …]` | Deletes each live table's row HASHes. Its registration, index, nested-collection keys and non-HASH keys stay. Live and other tables cannot be truncated in one statement. See [consistency](#consistency-and-schema). |
| `DROP TABLE [IF EXISTS] t [, …]` | Unregisters each table after checking all of them: the driver-owned index (without DD) and registration are removed, and source HASHes, TTLs and unknown fields stay. Live and managed tables cannot be dropped in one statement. |
| `ALTER TABLE [IF EXISTS] t RENAME TO u` | Renames the SQL registration within its schema (42P07 if `u` exists). The prefix, keys and index are unchanged; statements still using the old name fail their identity check. Other `ALTER TABLE` actions are 0A000. |

`redis_live` cannot be dropped or renamed. Live schema names are valid UTF-8 without
NUL, at most 1,024 bytes, and cannot be `public`, `redis_live`, `redis_foreign`,
`information_schema`, start with `pg_` (SQLSTATE `42939`, as for managed schemas)
or name a temporary schema. A database
holds at most 1,024 live schemas. Managed and live schemas share one namespace:
a live schema cannot reuse a managed schema's name, and managed tables, views,
sequences and imports cannot be created in a live schema. The error names the
live schema. A view over live tables belongs in a managed schema.

Without `live_tables=true`, a live schema is listed as a schema with no tables
and cannot be dropped or renamed through SQL. Live schema DDL requires the `redis`
catalog.

A replace-by-swap needs care, because `DROP TABLE` keeps data. Truncate a table
before dropping it to delete its rows. A dbt-style rebuild works as:

```sql
CREATE TABLE analytics.t__tmp AS SELECT …;   -- a new default prefix
ALTER TABLE analytics.t RENAME TO t__backup;
ALTER TABLE analytics.t__tmp RENAME TO t;
TRUNCATE analytics.t__backup;
DROP TABLE analytics.t__backup;
```

Each table gets its own default prefix, so a rebuild never mixes its rows with an
earlier table's, and repeated rebuilds leave only the current table's HASHes. An
Arrow-created staging table needs a fresh, empty `live_source` prefix instead.
These statements are separate live operations with the usual per-row,
partial-failure semantics. There is no transaction around the swap: between
statements, readers can see the old table, the new one or no table of that name.

### SQL-created live tables

`CREATE TABLE` in `redis_live` or a live schema creates an empty live collection.
The application owns the HASHes it writes; the driver owns the definition and index.

```sql
CREATE TABLE analytics.users (name TEXT, age BIGINT, bio TEXT NOINDEX);
-- keys: analytics:users-<id>:<uuid>
CREATE TABLE analytics.events (kind TEXT) WITH (prefix = 'app:events:');
CREATE TABLE analytics.adults AS SELECT name, age FROM analytics.users WHERE age >= 18;
```

- **Prefix.** The default is `<schema>:<table>-<id>:`, where `<id>` is eight
  random hexadecimal characters chosen when the table is created. A table
  re-created or rebuilt under the same name therefore never reuses an earlier
  table's prefix, and two default prefixes never cover each other.
  `information_schema.tables.key_prefix` reports a table's prefix. `:` and other
  special characters in the schema and table parts are percent-escaped (a schema
  named `adbc` becomes `%61dbc`). Tables created before this default keep their
  `<schema>:<table>:` prefix. `WITH (prefix = '…')` chooses another. The prefix must hold no keys,
  including nested and non-HASH keys, and no Search index may cover or sit inside
  it. That includes the index of a renamed live table, which keeps its original
  prefix. Inserted rows without `__key` get `<prefix><uuid>`.
- **Columns.** Names, types, `NULL`, `NOINDEX` and `COMMENT` are accepted. Every
  column is nullable, because a HASH field can be missing. `NOT NULL`, `DEFAULT`,
  `SERIAL`/identity, `CHECK`, `PRIMARY KEY`, `UNIQUE` and `REFERENCES` are refused
  (0A000): direct Redis writes would bypass them, and the planner must not rely on
  them. Indexing follows live registration: eligible columns are indexed unless
  marked `NOINDEX`. All values use native encoding.
- **`CREATE TABLE … AS SELECT`.** The query runs before anything is created, under
  the live write rules: it may read live tables, and managed and temporary tables
  through the bounded in-memory read. Rows are then
  written with the ordinary non-replaying live inserts, so a failure can leave the
  new table with some of its rows. A row whose values are all NULL is refused,
  because a HASH needs a field. Parameters are not supported.
- **Concurrent creation** on one new prefix is fenced (#761): of two
  creations whose prefixes are equal or overlap, SQL or Arrow, at most one
  succeeds. A creation claims its prefix together with its registration. While
  another creation's claim overlaps it, creation fails with `55006`
  (object_in_use) and creates nothing; retry once that creation has finished. A
  creation that claims only after another one has finished finds that table's
  index and fails as above, also creating nothing. A claim expires 10 minutes
  after it was made, so an interrupted creation doesn't block its prefix for
  good. If a creation's claim expired and another creation took it before the
  first one finished, the first one fails with `40001` and leaves a building
  registration and its index; `DROP TABLE` removes them.
- Creation is not atomic across registration and index creation; on failure use
  `redis-adbc live resume` or `DROP TABLE` as for Arrow creation. `IF NOT EXISTS`
  is a no-op for an existing live table of that name. Temporary live tables are
  not supported; `CREATE TEMP TABLE` still creates a managed temporary table,
  which live writes may read.
  Managed `CREATE TABLE` refuses `WITH (…)`.

`DROP SCHEMA` fences new registrations while it runs. If it is interrupted, the
schema stays visible but refuses new registrations and renames; run `DROP SCHEMA`
again to finish. A registration that raced with a completed drop withdraws its
reservation before creating an index. Only a lost reply to that withdrawal can
leave an unreachable reservation record; it holds no index or application data.

## Partitioned reads of live HASHes

Current source builds add an explicit deferred partition path for this ownership
mode. On the planning statement, set
`adbc.redis.partition_source_mode=live_hash` and keep the default
`adbc.redis.partition_result_mode=live`. Enable `adbc.redis.live_tables=true`
on the producer and independently authenticated worker databases. Then use
`ExecutePartitions` and `ReadPartition` with the existing restricted row-local
projection/filter SQL subset. Default `partition_source_mode=managed` keeps the
managed-table path unchanged. This new option is source-build functionality;
the v0.0.30 release statement above does not establish packaged support for it.

Each descriptor assigns one deterministic hash bucket of the original Redis key
bytes. Workers SCAN the registered prefix, exclude nested collection keys,
deduplicate their assigned keys, retrieve current complete HASH values and
recheck the full predicate. No numeric row-ID fields or managed data copy is
created. Binary keys are preserved; select `CAST(__key AS BYTEA)` for non-UTF-8
keys. An unindexed or unknown-only HASH remains a collection row with NULLs for
missing projected fields. The driver index must retain its complete registered
definition, no FILTER and a ready, failure-free state; unexpected changes fail
explicitly rather than authorizing an incomplete read.

`partition_count` (1–1024, default 8) controls bucket count, not worker scheduling.
Each worker repeats discovery over the source, so total SCAN work grows with
partition count. Fixed-source rows have exactly one bucket, but skew and empty
buckets are possible and no speedup is promised. The existing 128-live-pin budget also bounds admitted group/reader leases;
returning many descriptors does not admit that many concurrent workers.
Numeric `balanced` strategy is
unsupported; `partition_scan_cap` does not govern these cursor-free source scans.

A worker permits at most 100,000 assigned distinct keys, a 64 MiB logical key
budget (key bytes plus 64 bytes per key), 1 MiB per key, 1,000,000 scanned entries
and 4,096 SCAN pages. HASH requests target at most 128 keys/1 MiB key bytes.
These work and logical-memory limits are not process RSS or RESP decoder ceilings.
Budget exhaustion fails explicitly with SQLSTATE 53200; it never returns a
successful truncated result. Source inventory and SCAN cursors are not persisted. Version-6 descriptors
require a driver with this source path; older workers reject them explicitly.
The managed storage format is unchanged.

Descriptor groups use `partition_result_ttl` and the existing
`partition_snapshot_id` / `DROP PARTITION SNAPSHOT` release API for bounded
admission and cleanup. The legacy snapshot name protects admission metadata,
**not live HASH values**. Producer Close does not revoke descriptor copies.
Expiry/release rejects new readers, while admitted readers retain their own
bounded lease and operation lifetime. Registration/index identity is checked
before and after source pages and before every returned Arrow batch, including
buffered batches. Current permissions remain required.

Application writes, TTL expiry, vanished/retyped rows and Search readiness can
interleave with workers; separate partitions do not share a point-in-time source
view. A whole-partition retry can produce different values or membership.
Reading, cancelling or releasing descriptors never changes source HASHes, TTLs,
unknown fields or ownership. Driver index edits/recreation remain unsupported;
recreation with the exact same name/definition cannot be distinguished as a new
physical index incarnation.

Retained-result capture is still rejected for live registrations and is a
separate unfinished capability. Flex mode supports these partitions too; see
[Redis Flex](redis-flex.md#live-hash-tables).
See the [#550 specification and evidence](sdlc/changes/issue-550-live-partitions/spec.md).

## Write Arrow data to live HASHes

Enable `adbc.redis.live_tables=true` and target `redis_live`. Arrow batches and
streams support all four ingest modes. `append` requires an existing registration;
`create` and creation through `create_append` require an explicit empty application
prefix. `replace` requires an existing dedicated registration and explicit consent.
Append preserves the registered schema and index policy.

```python
import os
import pyarrow as pa
from adbc_driver_redis import dbapi

with dbapi.connect(
    os.environ["REDIS_URI"],
    db_kwargs={"adbc.redis.live_tables": "true"},
) as conn, conn.cursor() as cur:
    # Assumes app:users: is already registered as redis_live.users.
    count = cur.adbc_ingest(
        "users",
        pa.table({"name": ["Dana", "Eli"], "age": [28, 35]}),
        mode="append",
        db_schema_name="redis_live",
    )
```

Column names map to the registered SQL schema, including any source-field
renames. Unknown or duplicate columns are rejected. Omitted public columns are
NULL; registered types and encodings still apply. Include a string `__key`
column for explicit keys, or omit it to evaluate the same prefixed
`GEN_RANDOM_UUID()` default used by SQL INSERT for every row. NULL keys, keys
outside the registered prefix, nested keys, existing keys and duplicate keys
are errors. At least one public field must be non-NULL so a HASH can exist.
The virtual key and internal row fields are never stored in the HASH.
Ingestion returns an affected-row count; use SQL INSERT with `RETURNING __key`
if you need generated keys returned directly.

Writes use bounded conversion slices and non-replaying pipelines of single-key
atomic inserts. They have the same per-row, partial-write semantics as live SQL
writes. Existing HASHes, TTLs, fields outside the schema, registrations and indexes
are preserved. An error can leave earlier rows applied, including later successful
rows in the already submitted pipeline. The error detail
`adbc.redis.ingest.acknowledged_rows` counts positive acknowledgments across that
pipeline and earlier ones. A lost reply can leave additional rows applied, so
the count is a lower bound; do not blindly retry the input after a failure.

In `adbc.redis.arrow_profile=fastest` (the default), native source batches of two
or more rows sharing the same nonempty Redis hash tag use `MULTI`/`EXEC`, within the existing 128-row and 1-MiB bounds. For example,
`orders:{tenant42}:1` and `orders:{tenant42}:2` qualify. Untagged/mixed-tag keys
and singletons retain ordinary pipelines; packed module batches already have a
server execution boundary. The `standard` profile retains ordinary pipelines. This optimization requires
`MULTI` and `EXEC` ACL
permissions and does not add rollback or statement-level transactions. Unknown
transaction outcomes stop without replay. Do not change application keys solely
for this optimization without considering the resulting shard concentration.

Shared snapshots, retained execution, temporary targets and
`adbc.redis.ingest.unmanaged_source` configuration cannot be used for live
ingestion.

### Create a live collection from Arrow

Set `adbc.redis.ingest.live_source` on the statement before ingesting. The option
is JSON and persists until cleared with an empty string. Creation requires an
empty application prefix, including no nested or non-HASH keys, that no other
live table's index covers or sits inside. Concurrent creations on overlapping
prefixes are fenced as for [SQL-created live tables](#sql-created-live-tables). The Arrow schema
must contain at least one public column; `__key` is optional and must be a string
when supplied. The driver creates its own generated Search index and registration
before consuming batches. `create_append` uses this configuration only to create
an absent registration; on an existing registration its prefix/encodings must match.

```python
import json

cur.adbc_statement.set_options(**{
    "adbc.redis.ingest.live_source": json.dumps({"prefix": "app:new_users:"}),
})
cur.adbc_ingest(
    "new_users", pa.table({"name": ["Ada"], "age": [37]}),
    mode="create", db_schema_name="redis_live",
)
```

Optional `encodings` maps column names to `native` or `text` (text is supported
for boolean/date/time columns). `adbc.redis.ingest.index_columns` controls which
public fields the new driver-owned index includes. Empty Arrow input creates an
empty registered collection with the supplied schema. Existing application data
must use ordinary live registration instead. No hidden fields are written.

Creation is not atomic across registration, Search DDL and source rows. A failure
can leave a `building` registration, generated index or partial input. Inspect
these resources before retrying; use live resume/unregister for registration
recovery. Neither recovery command replays Arrow input. Unregister preserves
application HASHes. A competing registration is never refreshed by create.

### Replace a dedicated live collection

Stop all application and driver writers and DDL users first. Set the exact
registered prefix and current driver-owned index, plus every consent below:

```python
cur.adbc_statement.set_options(**{
    "adbc.redis.ingest.live_source": json.dumps({
        "prefix": "app:new_users:",
        "index": current_live_registration_index,
        "replace": {
            "schema": "redis_live",
            "table": "new_users",
            "exclusive_quiescent": True,
            "discard_ttls": True,
            "reset_index": True,
        },
    }),
})
cur.adbc_ingest(
    "new_users", pa.table({"name": ["Grace"]}),
    mode="replace", db_schema_name="redis_live",
)
```

Obtain the index identity from the live registration result. Consent persists
with the option and is refused in other modes. Replacement deletes every old
HASH in the dedicated collection, including unknown fields and TTLs, then resets
the named index **without DD**, stages the new registration/schema, creates its
index and streams new rows.
An omitted `__key` generates fresh UUID keys. Empty input removes all old rows and
retains the supplied schema. The new index uses the supplied schema and optional
`ingest.index_columns`; it remains driver-owned.

Replacement uses the [dedicated source replacement](unmanaged-arrow-replace.md)
inventory, image/expiry-checked deletes, overlap/consumer checks, permission
preflight, 100,000-key / 64 MiB inventory and input-key limits, final source-key
verification and no-replay rules. Live replacement also validates the driver-owned
index definition. Renamed source-field aliases, nested keys, non-HASH keys,
overlapping indexes or another registered consumer are refused. The operator must
keep the collection exclusively quiescent throughout; arbitrary Redis writers
cannot be fenced. Shared snapshots, retained/staged execution and temporary
collections are unsupported.

Readers can observe old, missing and new rows or temporary schema/index mismatch.
There is no whole-call rollback or process resume. On failure, inspect source
HASHes, TTLs, index and registration against trusted input/backup before recovery.
Before index creation, the replacement schema is retained as a `building`
registration. If index creation applied but its reply was lost, ordinary live
resume can publish that schema; it does not restore deleted data or replay input.
Error details include `adbc.redis.ingest.acknowledged_deletes`,
`adbc.redis.ingest.acknowledged_rows`, `adbc.redis.ingest.phase` and
`adbc.redis.ingest.current_outcome`. Counts are lower bounds after lost replies;
uncertain deletes, index commands and input writes are never replayed.

## Remove or resume a registration

```sh
go/build/redis-adbc live unregister -table users -apply
```

```sql
DROP TABLE IF EXISTS redis_live.users;
```

Both remove the driver's index (without DD) and registration, **leaving every
source HASH, TTL and unknown field unchanged**. `DROP TABLE` does not delete
application data; run `DELETE FROM` first if the rows should go too. Active queries
can fail if their registration is removed. Managed compaction and reclamation
never own these application rows. An unfinished evolution must be resumed or
canceled first.

An interrupted registration retains its generated index identity. When the
index exists and is healthy, finish publication without repeating index creation:

```sh
go/build/redis-adbc live resume -table users -apply
```

An existing unfinished index can also be removed with unregister. If a create
outcome is unknown and its index cannot be observed, the recovery identity is
retained; absence alone does not authorize replaying that create. An indexing
failure requires fixing the source encodings, unregistering the failed index,
and registering again. Ordinary Redis writes maintain a healthy index without
manual index updates.

The current live query path scans keys in bounded batches, uses index candidate
checks to avoid unnecessary HASH fetches, and evaluates predicates, ordering and
aggregates against fetched values. It does not promise faster queries than
managed tables. Eligible unordered single-table SELECTs deliver Arrow batches incrementally,
including row-local projections, residual filters, LIMIT and OFFSET.
`stream_required=true` admits this subset and rejects blocking plans before
source scanning. ORDER BY, joins, aggregates, DISTINCT, subqueries and set
operations keep their existing materializing paths or explicit streaming
refusals. A sparse predicate can require scanning the full source before the
first matching batch; there is no ordering or statement-snapshot guarantee.

Discovery retains one SCAN response (COUNT is a hint), plus a deduplication set
that grows with observed source keys. HASH fetches use at most 128 keys and a
1 MiB request target, with a 64 MiB single-key request ceiling. Application HASH
reply sizes remain unbounded by those request limits. Arrow row/byte batch
options control output, with up to one fetched-page overshoot and an oversized
single row allowed. Release or cancel abandoned readers to free their buffers.
Each fetched page and emitted batch checks registration/index identity and
readiness. Concurrent source edits, expiry and Search lag retain the live
semantics above; values already buffered can precede later application edits.
The Search index covers all HASHes under the prefix, including nested keys which
SQL excludes. Indexed fields on those nested HASHes must also have compatible
encodings, or Search can report an indexing failure for the collection.

Go callers use `RegisterLiveHashes`, `ResumeLiveHashes` and
`UnregisterLiveHashes` (set `HashAdoptOptions.Schema` for a named live schema, and
use `ResumeLiveHashesInSchema`, `UnregisterLiveHashesInSchema` and
`CancelLiveHashEvolutionInSchema` for its tables). `AdoptHashes`, `CopyHashes` and foreign-index imports keep
their existing managed-copy behavior. See the [ownership comparison](managed-vs-unmanaged-tables.md)
and [managed statement snapshots](snapshots.md).

### Typed columnar append

With Arrow module 0.11 and the default `fastest` profile, a bound Arrow batch can
use `ARROW.HSET.TYPED.IF` without building Go row/value/string images. The
initial route accepts exact native integer, Boolean, string/binary and temporal
Arrow types, explicit `__key`, complete schemas and no row CHECK work. It retains
registration guards, native indexing/persistence, collision checks and bounded
requests sized from `ARROW.LIMITS` before every batch. Defaults permit up to
4,096 rows, 8 MiB of payload/key/guard bytes and 1,048,576 transported values;
all applicable budgets must fit. NULL omits a field; an empty string remains present.
Unsupported encodings, coercions and replacements use the prior path.
Selected packed/typed module writes require successful dynamic discovery; denied,
missing or malformed metadata stops the operation. Confirmed command or routing refusals may fall back only on rows that have
not been acknowledged; uncertain writes are never replayed. `standard` retains
the previous packed transport and 128-row automatic preference. An explicit
`adbc.redis.arrow_insert_batch_rows` preference is still bounded by the current
module budgets. See [dynamic batching](arrow-dynamic-batching.md) and the [benchmark protocol](../benchmarks/arrow-three-features/README.md).
