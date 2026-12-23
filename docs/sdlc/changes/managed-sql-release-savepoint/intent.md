# Release savepoints in managed SQL blocks

Albert Wong requested this follow-up to [issue #113](https://github.com/redis/redis-adbc-driver/issues/113) on 2026-12-23. Base revision `9a6e7ae9` includes managed SQL savepoints.

A user can release a named savepoint and keep all staged writes, including
writes made after the checkpoint. Commit still checks the same dependencies.

See the [specification](spec.md) and [implementation plan](plan.md).
