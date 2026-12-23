# ADBC-managed transactions

Albert Wong requested ADBC manual transactions for managed tables as part of
[issue #113](https://github.com/redis/redis-adbc-driver/issues/113) on 2026-12-23.
Base revision `9a6e7ae9`.

ADBC clients should stage writes to multiple permanent managed tables and
finish them using connection methods. Live and unmanaged modes keep their
autocommit behavior.

See the [specification](spec.md) and [implementation plan](plan.md).
