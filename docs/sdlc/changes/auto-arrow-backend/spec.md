# Backend selection contract

2026-12-17 · Base commit `4393f40c` · Implemented

Default to `adbc.redis.backend=auto`. Reuse the registered `ARROW.HMGET` and
`ARROW.HGETALL` commands as the minimum capability check. On Flex v2 with
Search on disk, require `ARROW.FLEX.INFO` and use the module for eligible
HASH reads. Use go-redis on ineligible endpoints, when the commands are absent, or when the server directly
refuses discovery. Keep transport and cancellation errors visible. Select the
backend before catalog initialization so the connection and its execution pools
share the same backend.

See the [database backend reference](../arrow-backed-scans/spec.md#database-backend)
for endpoint eligibility, explicit modes and how to inspect the selection.

[Intent](intent.md) · [Plan and verification](plan.md)
