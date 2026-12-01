# Intent

Requested 2026-11-30 (UTC) by the development session that validated [#746](https://github.com/redis/redis-adbc-driver/pull/746) (TPC-DS Q72 on Software Flex). Base: main `d27e6859`. See [spec](spec.md), [plan](plan.md), [validation](validation.md).

In #746's TPC-DS SF 0.1 suite on Software Flex, one query failed: **Q48, with harness worker exit code -6**.
- A harness copy that kept the worker's stderr showed the Go runtime abort `fatal error: concurrent map read and map write` in `(*evalEnv).evalInList` (`go/inlist.go`).
- It came from a streamed snowflake join's residual, checked by `parallelStarJoinChunksMode`'s probing workers.
- Main's build (the library of [#745](https://github.com/redis/redis-adbc-driver/pull/745)) reproduced it in about 1 in 14 harness runs of Q48, so it predates #746.

**Cause:**
- Each parallel worker's probe makes its residual evaluator with `shape.newEnv`, which was `e.newEnv(…)` on the statement's one executor. So every worker used the executor's `execCache`.
- `evalInList` fills `execCache.inLists` on the first evaluation of each OR chain, including lists it then evaluates as written.
- Q48's residual has short lists such as `ca_state IN ('CO','OH','TX')`, so the workers' first rows wrote the map at once.
- A list of 16 or more constants also shares its lazily built hash set (`inSet`) and its per-type checks (`inList.safe`). A worker can then see a half-built set and drop rows without an error.

Outcome wanted:
- Parallel probing workers never share mutable statement-cache state.
- Query results and evaluation errors stay as before.

Scope:
- Residual evaluators of streamed star and snowflake joins.
- Other parallel evaluation paths are audited only where a residual reaches them. One possible instance elsewhere is recorded as a follow-up in the [spec](spec.md#not-covered).
