# Intent

2026-12-07. Requested in a Claude Code session: "work on github issues 758+". This record covers [#761](https://github.com/redis/redis-adbc-driver/issues/761), on `main` `4a641e2f`. See [spec](spec.md) and [validation](validation.md).

## Problem

Live creation (SQL `CREATE TABLE` and `CREATE TABLE … AS SELECT`, and Arrow `create`/`create_append` with `live_source`) checks that the application prefix is empty, then reserves a building registration, creates the driver-owned index and publishes. SQL creation also checks that no Search index covers the prefix. Two creators that both pass those checks before either one reserves both succeed, and both tables and both indexes show every row under the prefix. [Live tables](../../../live-hash-tables.md) recorded this as a limitation ("not fenced … give concurrent creators distinct prefixes").

## Desired outcome

- Two concurrent live creations on the same new prefix, or on overlapping prefixes, can't both succeed. SQL and Arrow creation are covered, in any live schema.
- A creation refused this way creates nothing: no registration, no index, no rows. It gets a clear error with a SQLSTATE.
- An interrupted creation doesn't block its prefix forever.
- The documented limitation is replaced with the fence's behavior.

## Exclusions

- Registering an existing collection (`redis-adbc live register`) takes no claim. It doesn't require an empty prefix, and two registrations of one collection are still allowed.
- No change to the existing ownership rules: application HASHes and indexes are never deleted on failure. A creation that fails after creating its index still leaves a building registration for `DROP TABLE` or `live unregister`, as before.
- No storage protocol change. The claims are a new control-namespace HASH that older drivers ignore. An older driver creating concurrently with a newer one is not fenced.
