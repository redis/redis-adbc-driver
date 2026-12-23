# Undo committed managed SQL blocks

Albert Wong requested a single undo handle for a multi-table managed SQL
commit on 2026-12-23. Base revision `ba172042` implements multi-table staging and
publication for [issue #1203](https://github.com/redis/redis-adbc-driver/issues/1203).

A saved handle should restore every table changed by the block in one
publication. A later write to any member should make the full restore fail.

See the [specification](spec.md) and [implementation plan](plan.md).
