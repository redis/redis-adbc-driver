# Synchronize partial-group memo with aggregate-state merging

December 13, 2026. Requested by the repository user to fix
[PR #1063](https://github.com/redis/redis-adbc-driver/pull/1063).
Starting PR head: `b65df4b2`. Status: implemented; maintainer review pending.

Resolve conflicts with main's unfinalized aggregate-state merger while preserving
exact tuple matching and the default-off switch. No new performance claim or
benchmark run is part of this repair. See the [spec](spec.md) and [plan](plan.md).
