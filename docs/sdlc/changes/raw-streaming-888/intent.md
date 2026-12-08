# Intent

Requested 2026-12-07 America/Los_Angeles (2026-12-08 UTC). Status: experimental
implementation, benchmarking, validation, data review, publication checks and
cleanup complete. Human review, upstream acceptance and temporary replacement
removal remain outstanding; driver #892 stays draft.
Requestor: Albert Wong. Issue: [#888](https://github.com/redis/redis-adbc-driver/issues/888).
See [specification](spec.md) and [plan](plan.md).

Reduce per-bulk helper allocations while reading managed raw RESP cursor replies.
The preceding study attributes substantial sampled allocation traffic to
`io.LimitReader` inside go-redis streaming reads; this does not establish a
corresponding wall-time or peak-memory opportunity. Preserve the existing owned
frame, SQL/result semantics, command hooks and non-replaying cursor lifecycle.

Check current upstream first. Evaluate supported released interfaces, reproduce
any remaining upstream issue before contributing a fix, and avoid a permanent
dependency fork or unsafe borrowed-value path. Keep group storage (#887), join
representation, HASH batching and SQL planning outside this experiment.

Run SSB 13, TPC-H 22 and TPC-DS 99 at SF 0.1 on EC2 against Redis Software RAM
with independently verified active 4x QPF, DuckDB, PostgreSQL ADBC and ClickHouse
Arrow. Validate complete results and publish reusable scripts and all outcomes,
including regressions and rejected experiments. No SF 1 or SF 10 runs.

See [validation](validation.md), [driver PR #892](https://github.com/redis/redis-adbc-driver/pull/892),
and [upstream PR #4512](https://github.com/redis/go-redis/pull/4512).
