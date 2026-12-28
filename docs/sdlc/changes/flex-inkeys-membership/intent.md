# Verify Flex INKEYS misses against the application index

2026-12-28 · Baseline `e2aba525` · Requested by Albert Wong

A singleton `FT.SEARCH … INKEYS` count can be zero for an indexed HASH below
8 MiB. The driver used the HASH's size to decide it was absent and omitted the
row. Recover membership from Search itself and fail the operation when the
driver cannot verify membership.

See the [specification](spec.md), [plan](plan.md), [MOD-21916](https://redislabs.atlassian.net/browse/MOD-21916), and [PR #1224](https://github.com/redis/redis-adbc-driver/pull/1224).
