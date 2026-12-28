# Redis Software Flex native validation follow-up

2026-12-28 · Baseline `de0efc63`

The [Flex DDL validation](../flex-managed-ddl/validation.md) left four
native ADBC failures: three cases requiring materialized views and one
where balanced partitions returned empty ranges despite live rows.
Restore those behaviors for managed Flex tables. Preserve the existing
live and unmanaged ownership boundaries.

See the [specification](spec.md), [plan](plan.md), and the [preceding PR](https://github.com/redis/redis-adbc-driver/pull/1221).
