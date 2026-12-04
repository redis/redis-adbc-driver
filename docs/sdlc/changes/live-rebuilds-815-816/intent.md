# Intent

Date: 2026-12-04. Source base: `17573a06`. Requestor: Albert Wong (issues
[#815](https://github.com/redis/redis-adbc-driver/issues/815) and
[#816](https://github.com/redis/redis-adbc-driver/issues/816)). Author: Claude.
Status: implemented and validated; PR review pending. See [spec](spec.md),
[plan](plan.md) and [validation](validation.md).

## Problem

Tools that build tables and views from sources, dbt among them, cannot use live
HASH tables:

- **#815.** Every managed write that reads a live table fails with
  `managed writes cannot access live tables`: `CREATE TABLE … AS SELECT`,
  `CREATE VIEW`, `CREATE TEMPORARY TABLE … AS`, `INSERT … SELECT` and MERGE.
  dbt view, table, incremental and snapshot models over a live source all fail.
  Managed writes already read unmanaged registrations, which are also
  application-owned HASHes without row snapshots.
- **#816.** dbt's rebuild (create `t__dbt_tmp`, rename `t` to `t__dbt_backup`,
  rename `t__dbt_tmp` to `t`, drop the backup) works once in a live schema and
  then fails. A renamed live table keeps its creation-time default prefix
  `<schema>:<table>:`, so the next `CREATE TABLE t__dbt_tmp` finds keys there.
  `DROP TABLE` only unregisters, so every rebuild would also leave the old rows.
  `CREATE VIEW` in `redis_live` says the schema is read-only, `TRUNCATE` of a live
  table reports a misleading managed-write error, and live writes cannot read the
  temporary tables that incremental models stage rows in.

Affected consumers: SQL clients and pipeline adapters (dbt and others) that use
live tables as sources or targets.

## Desired behavior

- Managed writes read live tables as sources, with the semantics of unmanaged
  sources: live rows are read as they are, and the managed target still
  publishes atomically. Views over live tables work (in managed schemas).
- Each SQL-created live table gets a default prefix no other table can hold, so
  repeated rebuilds succeed.
- An opt-in way to delete a live table's rows: `TRUNCATE` on live tables, run
  before `DROP TABLE`.
- Live writes read temporary (and managed) tables.
- `CREATE VIEW` in a live schema fails with an error that names the restriction.

## Exclusions and decisions

- Live tables stay out of shared read snapshots (#813/#814 are a separate
  change), retained execution and modifying CTEs, and are never targets of
  managed DDL or DML (CREATE INDEX, COMMENT ON, ALTER).
- No `DROP TABLE … WITH DATA` form: `TRUNCATE` then `DROP TABLE` is the opt-in
  path. TRUNCATE is batched and faster than `DELETE FROM`, but not atomic.
- No temporary live tables and no views stored in live schemas.
- Managed and temporary sources of a live write are read into memory, bounded at
  100,000 rows per statement; there is no streaming or predicate pushdown into
  them in this change.
- Existing registrations keep their prefixes; there is no migration.
- This replaces the "mixed managed/live SQL writes" exclusion of the
  [live HASH tables](../live-hash-tables/spec.md) change for reads as sources.

Unresolved: whether adapters (for example the dbt adapter) should issue
`TRUNCATE` before dropping a rebuild backup is a decision for those adapters.
