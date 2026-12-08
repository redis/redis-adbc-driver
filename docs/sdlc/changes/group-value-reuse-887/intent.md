# Intent

Requested 2026-12-07 America/Los_Angeles (2026-12-08 UTC). Status:
implementation, native/profile/memory validation, independent agent review
and cleanup are complete. Human maintainer review is outstanding.
Requestor: Albert Wong. Issue: [#887](https://github.com/redis/redis-adbc-driver/issues/887).

Reduce repeated group-value slice allocation on the typed partial aggregate path.
The final #882 Q1 profile attributes 812.88 MB / 15.31% of sampled allocation
traffic across three executions to `tupleAggregatePlan.groupValues`. This does
not establish a corresponding wall-time improvement. Keep the existing grouping,
evaluator, transport and snapshot contracts unchanged. See [spec](spec.md) and
[plan](plan.md).

Rerun SSB (13 queries), TPC-H (22) and TPC-DS (99), all SF 0.1, on EC2 against
Redis Software RAM with independently verified active 4x QPF, DuckDB, PostgreSQL
ADBC and ClickHouse Arrow. Validate complete outputs, preserve every regression,
and save scripts/results to GitHub. No SF 1 or SF 10 runs are in scope. Independent
implementation, EC2 preparation and review may run in parallel.

See [validation](validation.md) and [PR #890](https://github.com/redis/redis-adbc-driver/pull/890).
