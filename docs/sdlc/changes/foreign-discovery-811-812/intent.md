# Intent

Date: 2026-12-04. Source base: `ad721b72`. Requestor: Albert Wong (issues
[#811](https://github.com/redis/redis-adbc-driver/issues/811) and
[#812](https://github.com/redis/redis-adbc-driver/issues/812)). Author: Claude.
Status: implemented and validated; PR review pending. See [spec](spec.md),
[plan](plan.md) and [validation](validation.md).

## Problem

With `adbc.redis.foreign_indexes=true`, every connection open runs foreign-index
discovery (`refreshSnapshotForeign`): it lists every Search index, then
registers (unmanaged mode) or imports (managed mode) each application HASH
index that has no `redis_foreign` registration yet.

- **#811.** A caller that reads one foreign index writes metadata for every new
  application index, and in managed mode copies each new index's HASHes before
  its first query. The only way to avoid this was an ACL user that cannot write
  the snapshot catalog. One registration in the other ownership mode anywhere
  in the database failed every open with `foreign table ownership mode differs`,
  even when no statement named that table.
- **#812.** Since Flex detection on connect (#776), every connection creates and
  drops an `adbc:flex-probe:<uuid>` index. Discovery treated another
  connection's probe as an application index: it registered the probe (and the
  registration outlived the probe), or, when the probe disappeared between
  listing and registration, failed the open with `42P01 table
  "redis_foreign"."adbc:flex-probe:<uuid>" does not exist`.

Affected consumers: callers that read foreign indexes, in particular the DuckDB
extension (`redis_adbc_scan(..., foreign_indexes := 'unmanaged')`), which opens
two connections per scan and never wants a read to copy data.

## Desired behavior

- Discovery never registers the driver's own indexes, including Flex probes.
- An index dropped between listing and registration is skipped; the open does
  not fail. Explicit refresh removes such an index's old registration.
- A registration in the other ownership mode does not fail the open; only
  statements that name it fail.
- Callers can choose when discovery registers new indexes: at open (the default,
  unchanged), only for the `redis_foreign` tables a statement names, or never.

## Exclusions and decisions

- The default stays `open`, so BI tools that browse `information_schema` keep
  seeing every application index after the first open. With `reference` or
  `existing`, metadata lists registered tables only.
- Reference discovery covers SQL statements (execution, `ExecuteSchema`,
  parameter schemas, partition planning), `GetTableSchema` and Arrow append
  targets. Substrait plans do not read `redis_foreign` and are unchanged.
- `DROP` statements and `WITH` query names never register anything.
- Explicit refresh (`foreign_indexes_refresh`, `RefreshForeignIndexes`) keeps its
  behavior in every discovery mode, including failing on an other-mode
  registration it would replace.
- Removing a managed foreign copy still has no SQL `DROP` (it is read-only);
  that pre-existing limitation is not changed here.
- Leftover probe registrations from earlier drivers are not migrated; explicit
  refresh removes them, because their indexes no longer exist.

Unresolved: whether the DuckDB extension switches to
`adbc.redis.foreign_indexes_discovery=reference` is that project's decision.
