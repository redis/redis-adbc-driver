# Atomic SQL blocks across managed tables

Albert Wong requested this change on 2026-12-23 in [issue #1203](https://github.com/redis/redis-adbc-driver/issues/1203). Base revision `5ad9d8a7`.

A SQL block should let a user update a balance and insert a ledger entry in one
atomic commit. A concurrent change to either table makes the commit fail, and
the application can retry the whole block.

See the [specification](spec.md) and [implementation plan](plan.md).
