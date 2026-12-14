# Intent

2026-12-04; base: `main` (`17573a06`). Fixes
[#813](https://github.com/redis/redis-adbc-driver/issues/813) and
[#814](https://github.com/redis/redis-adbc-driver/issues/814). See
[spec](spec.md), [plan](plan.md), [validation](validation.md).

## Problem

Both issues were reported from the Redis Airbyte source's shared-snapshot mode,
which acquires a [shared read snapshot](../../../shared-read-snapshots.md) and
then discovers every table with GetObjects and GetTableSchema.

- **#813.** With `adbc.redis.live_tables=true`, GetObjects failed inside a bound
  view with `live tables do not participate in shared read snapshots`, even
  for depth `tables` and when only managed tables were wanted. Discovery listed
  the `redis_live` schema, read the current live registry and then described
  each live table, which the view refuses. When a listed table declares a
  foreign key, the constraint-target lookup of default-depth GetObjects
  enumerates every schema and reached the same refusal.
- **#814.** GetTableSchema on an unmanaged registration (and GetObjects at
  depth `all`, which loads columns the same way) failed inside a bound view
  with `shared read snapshots is not supported for unmanaged tables`. The
  refusal sat in the shared descriptor-loading path, so it applied to metadata
  calls as well as row reads. Unmanaged `redis_foreign` registrations failed the
  same way.

So one connection could not keep live tables enabled, or have an unmanaged
registration in a discovered schema, and still take a consistent view of its
managed tables.

## Desired behavior

- Inside a bound view, GetObjects returns the pinned managed catalog at every
  depth and filter, whether or not live tables are enabled.
- Live registrations are outside the pinned generation, so the view lists no
  live tables. GetTableSchema and SELECT on a live table are still refused.
- An unmanaged registration's descriptor is catalog metadata in the pinned
  generation, so GetObjects columns and GetTableSchema describe it from the
  view. Statements that plan or read its source rows (SELECT, ExecuteSchema)
  are still refused.

## Exclusions

- Reading live or unmanaged rows in a shared view. Their sources are not
  versioned by the managed catalog.
- Marking unreadable tables in GetObjects. ADBC has no standard field for it;
  clients read live and unmanaged tables on an unbound connection.
- The Airbyte connector change that relies on this.
