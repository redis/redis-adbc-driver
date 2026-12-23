# Isolation and access modes for managed transactions

Albert Wong requested isolation levels and read-only mode for
[issue #113](https://github.com/redis/redis-adbc-driver/issues/113) on 2026-12-23.
Base revision `dd38cd80` includes ADBC manual transactions.

Managed transactions should honor isolation and access settings while live
and unmanaged writes keep their autocommit behavior.

See the [specification](spec.md) and [implementation plan](plan.md).
