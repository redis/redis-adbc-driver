# Savepoints for managed SQL blocks

Albert Wong requested this extension on 2026-12-23 for [issue #113](https://github.com/redis/redis-adbc-driver/issues/113). Base revision `89310011`.

A user can keep earlier writes in a multi-table block and discard the changes
made after a named savepoint. The block still commits atomically and checks
the remaining managed dependencies for concurrent changes.

See the [specification](spec.md) and [implementation plan](plan.md).
