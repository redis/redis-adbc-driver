# Plan

2026-11-30 (base main `d27e6859`); see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Read the stack of Q48's abort:
   - `evalInList` and `buildInList` (`go/inlist.go`);
   - `starResidualPasses`, `starRowProbe.emitChecked` and `ownedRow`;
   - `parallelStarJoinChunksMode`;
   - the parallel fact readers' per-worker executor copies.
2. Extract the residual evaluator factory into `residualEnvs`, unchanged.
3. Add `TestParallelSnowflakeResidualInListsPerWorker` (no Redis). It runs a parallel snowflake residual, in both probe modes:
   - a short, Q48-style list;
   - a list long enough for a hash set;
   - a coordinator that plans a scope and evaluates on the statement executor while the workers probe.

   Run it with `-race` on main's code and record the failure.
4. Give each evaluator its own executor copy and statement cache, and make the probes before the workers start. Rerun the test with `-race`, and once with the copy made inside the workers.
5. Audit which `execCache` fields a residual (`snowflakeGuardedPredicate`) can reach.
6. Run the unit-only suite, the streamed-join tests with `-race`, and `gofmt`.
