# Spec

2026-11-30; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## One statement cache per residual evaluator

**`residualEnvs`** (`go/join_stream.go`) is the evaluator factory of a streamed shape's residual (`starShape.newEnv`).
- Each evaluator it returns has a shallow copy of the executor with a new `execCache`. This is the copy the parallel fact readers already give each worker (`locals`, `source_cache_per_worker` in the plan diagnostics).
- Everything else the copy holds is shared as before: the store, session, diagnostics, retained budget and outer scope.

**`parallelStarJoinChunksMode`** (`go/join_star_chunks.go`) makes every worker's probe, and so its evaluator, before it starts the workers.
- The copy reads the executor's fields.
- The coordinating goroutine keeps using the executor while workers run, for example a consumer that plans a scope or evaluates on the statement cache.
- A worker that copied it after starting would race with those writes.

**The serial streamed join** also gets one evaluator from `residualEnvs`, so one new cache per statement.

**Cost:** a residual's IN-list hash sets are built once per worker (at most 32) instead of once per statement. They are built from constants.

**Results:** unchanged. A worker evaluates the residual with the same expressions and parameters, and only the cache entries are its own.

**Why not a mutex on `inLists`:**
- Each cached `inList` holds lazily written state of its own: `safe`, and its `inSet`'s `built`, `keys` and `numAsFloat`. A lock on the map alone would leave those shared.
- Locking every lookup would also add synchronization to every OR evaluation of every statement.

## What a residual can reach in the cache

A snowflake residual is an AND of conditions that each pass `snowflakeGuardedPredicate`, or are column equalities (non-tree edges). Their evaluation can use only these:
- AND, OR and NOT;
- a column's `IS [NOT] NULL`;
- comparisons of columns, NULL, boolean and typed literals, and untyped string literals compared with strings;
- since #746, a date column plus or minus a typed integer literal.

| `execCache` field | Reached by a residual? |
|---|---|
| `inLists` (with each list's `safe` map and `inSet`) | **Yes:** every OR evaluation (`evalInList`). Now per evaluator. |
| `sub`, `scalarCohorts`, `inSets`, `rowSets`, `memo`, `semi`, `extremes` | No: no subqueries. |
| `ctes`, `inlineFacts`, `setOnly`, `derived`, `materializing`, `working`, `catalog`, `loaded`, `colReads` | No: no relations or name resolution. |
| `branchTypes` | No: no `CASE` or `IIF`. |
| `literalTypes` | No. The date offset's literal is a typed integer, so `operatorLiteral` returns false, and comparisons are not arithmetic operators. |
| `prefixes`, `paramHints`, `usedTemp`, `viewDepth` | No: planning and describe only, and parameters are not admitted. |

The executor's other shared state that a residual reads is read-only or atomic: the session zone and the retained budget. Streamed joins are not used in retained executions anyway.

## Not covered

- **Other parallel evaluation paths.** The parallel top-K, aggregate and dimension readers already copy the executor with a new cache per worker. The exact aggregate's merge shards (`reduceTupleRuns` in `go/partitioned_aggregate.go`) evaluate `HAVING` from several goroutines on the one executor. A `HAVING` with an OR chain may race the same way. That is unverified here and left as a follow-up.
- **A harness rerun of TPC-DS Q48** on the SF 0.1 Flex fixture is optional. See [validation](validation.md).
