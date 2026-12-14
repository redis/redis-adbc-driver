# Intent

Date: 2026-12-13. Requestor: Albert Wong. Status: implemented and unit validated.
Source: PR head `9a89e5db88156f7b6ce0193756663e50b7ea93e1`.

Restore mergeability of [PR #1081](https://github.com/redis/redis-adbc-driver/pull/1081)
after concurrent join optimizations changed the scan metrics structure. Preserve
the opt-in materialized MAX join behavior and main's existing metrics. No new
query behavior or benchmark claims are introduced by this synchronization.

See [specification](spec.md) and [plan and evidence](plan.md).
