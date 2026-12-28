# Managed DDL on Redis Software Flex

2026-12-28 · Baseline `81b86fb7` · Implemented

Managed tables on Flex currently reject general ALTER TABLE and named CREATE
INDEX. The application needs to evolve a table without exporting and recreating
its data. Cover the existing managed ALTER forms and named indexes on Redis
Software Flex v2. Keep the ownership boundaries for live and unmanaged sources
and the existing restrictions on unsupported SQL and materialized views.

See [ALTER TABLE #325](https://github.com/redis/redis-adbc-driver/issues/325),
[CREATE INDEX #326](https://github.com/redis/redis-adbc-driver/issues/326),
the [specification](spec.md) and the [plan](plan.md).
