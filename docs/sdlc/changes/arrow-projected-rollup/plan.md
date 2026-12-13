# Projected rollup verification

Check empty results, NULL detail groups, subtotal masks, and exact sum merging through the production query path. Compare TPC-DS Q67 on dedicated Arm64 EC2 with identical projections, then rerun both complete suites on the cumulative driver and module.

The independent targeted run validated all four Q67 executions and reduced the Redis median from 950.405 ms to 403.749 ms. The same-phase PostgreSQL 18.7 median was 233.443 ms. The integrated full-suite run remains pending.

See the [intent](intent.md) and [contract](spec.md).
