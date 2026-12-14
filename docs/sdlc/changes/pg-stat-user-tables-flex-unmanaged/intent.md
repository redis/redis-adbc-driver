# Intent

2026-12-04 (US Pacific). Base: `main` `c50b50a8` (#856 merged). Requestor:
Albert Wong. Author: Claude. Status: implemented and validated on local
Redis Software fixtures; human review pending. See [spec](spec.md),
[plan](plan.md) and [validation](validation.md).

## Problem

[#856](https://github.com/redis/redis-adbc-driver/pull/856) made
`pg_stat_user_tables` count a managed table's `n_live_tup` from its pinned
snapshot directories, in both modes
([change record](../pg-stat-user-tables-snapshots/intent.md)). Every other table
kept `FT.AGGREGATE <index> * GROUPBY 0 REDUCE COUNT 0`. Flex mode refuses that
grouped aggregate (`openRangeReader` in `go/flex.go`), so in Flex mode the whole
view failed with `Not Implemented: Flex mode does not support unbounded server
pipelines or adopted indexes` whenever the catalog listed:

- an unmanaged registration (HASH adoption or unmanaged foreign discovery),
  which #856 left as a follow-up;
- a temporary table, found while checking which other table kinds reach that
  aggregate in Flex mode.

## Desired outcome

- In Flex mode an unmanaged table's `n_live_tup` equals its `SELECT count(*)`,
  counted the same exact way: SCAN candidates under the registered prefixes,
  singleton FT.SEARCH INKEYS membership, and a read of each member HASH.
- In Flex mode no `pg_stat_user_tables` query sends FT.AGGREGATE.
- A temporary table in Flex mode is counted the same way as its `count(*)`.
- RAM keeps its existing counts.
- Focused regressions fail before the fix and pass after it on Redis Software
  Flex with verified 4x QPF; RAM still passes on a verified 4x QPF fixture.

## Live tables

Live registrations can't appear in a Flex-mode catalog. Flex mode refuses
`adbc.redis.live_tables=true` when the database opens (`flexRefusals` in
`go/database.go`) and when it is set on a connection (`go/connection.go`).
Without that option `liveRefFor` resolves no live schema, so `listTables` lists
no live table, and `listSchemas` adds `redis_live` only with the option. No
live-specific handling is needed; the code comment and the docs say so.

## Exclusions

- On RAM a temporary table's `n_live_tup` is still its index's document count,
  which can differ from `count(*)`: after two INSERTs and a DELETE leaving
  3 rows it reported 1, before and after this change. That is a separate
  follow-up; the new temporary-table regression runs in Flex mode only.
- No change to RAM's unmanaged or live counts, or to managed snapshot tables.
- No membership-only count: the Flex unmanaged `count(*)` reads each member
  HASH, and so does the view.
- No timing or performance claims.
