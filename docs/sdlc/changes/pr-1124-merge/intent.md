# Intent: restore PR #1124 mergeability

Date: 2026-12-14. Status: implemented. Requestor: alberttwong.
Sources: PR head `d1bbcf2f` and main `0aa53d53`.

[PR #1124](https://github.com/redis/redis-adbc-driver/pull/1124) conflicts
with main in the benchmark metric export list. Merge main while retaining the
PR's deferred UNION route counter and every current main metric. Query behavior
and historical benchmark evidence remain outside this merge repair.

See [specification](spec.md) and [plan and validation](plan.md).
