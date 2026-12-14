# Validation

2026-11-30 (UTC). Base: main `d27e6859`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result:** with the change, parallel probing workers evaluate a snowflake residual's IN lists without a data race, and the rows are as expected. On main's code, the new test reports dozens of races per run and has lost rows. Evidence is unit-level (macOS, Go race detector). No Redis fixture was used. The TPC-DS Q48 harness rerun on Software Flex was not part of this change; see [Not covered](#not-covered).

## The regression test

**`TestParallelSnowflakeResidualInListsPerWorker`** (`go/join_star_residual_race_test.go`, no Redis). It runs `parallelStarJoinChunksMode` with 8 workers over 64 chunks, in both probe modes (`row` and `ownedRow`). Its residual uses the evaluator factory the streamed join uses (`residualEnvs`), and is:
- a short, Q48-style list on the dimension (evaluated as written);
- AND a list of 16 even values on the fact (a hash set).

It checks:
- **Rows:** the joined rows in chunk order.
- **Coordinator:** meanwhile, it plans a scope on the statement executor and evaluates the short list on its cache.
- **Hash set:** the long list was answered by its hash set (`subqueryStats.inLists`).
- **Separate caches:** two evaluators from the factory share neither each other's nor the statement's cache.

## Before and after

**Main's code**, with only the factory extracted unchanged (commands: `cd go && env -u REDIS_URI go test -count=1 -race -run TestParallelSnowflakeResidualInListsPerWorker .`):

| Run | Race reports | Test result |
|---|---:|---|
| 1 (first version of the test) | 42 | FAIL: rows `[0 2 4 16 18 24 26 28 30]`, want the 16 even values 0–30 |
| 2 | 37 | FAIL: evaluators share the statement cache (both modes) |
| 3 | 36 | FAIL: same |
| 4 | 41 | FAIL: same |

The reports' stacks include:
- `evalInList` and `buildInList` (the `inLists` map);
- `inList.safeFor`;
- `inSet.build`, `contains` and `eval`;
- all under `starRowProbe.emitChecked` from `row`, `walk` and `ownedRow`.

The rows lost in run 1 match a worker reading a half-built shared hash set.

**With the fix:**
- `-race -count=20` passes; later `-race -count=50` passes.
- **Copy inside the workers** (fresh caches, but probes made inside the worker goroutines): `-race -count=5` fails with 3 reports. Each pairs the executor copy in `residualEnvs` with the coordinator's `pushScope`/`popScope`. That is why the probes are made before the workers start.
- **First test version:** the copy-inside variant passed. The coordinator then evaluated the long list, whose atomic counter ordered the workers' accesses for the race detector. The test now has the coordinator evaluate only the short list.

## Suites

- **Unit-only suite:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` passes. All packages are ok (4 have no test files); the root package took 33.0 s. Integration tests skip without Redis.
- **Streamed joins with the race detector:** `go test -count=1 -race -run 'Star|Snowflake|Stream|OwnedFact|InList|Residual' .` passes. 125 passed, 35 skipped (they need Redis), none failed.
- **`gofmt -l`** reports none of the changed files. `go/infoschema_test.go` is listed, unchanged from main.

## Not covered

- **The TPC-DS SF 0.1 Q48 harness run** on the Software Flex fixture. The failure there was intermittent: about 1 in 4 to 1 in 14 harness runs, and about 1 in 14 on main's build. A confirmation would run Q48 repeatedly with this build. It was not done here.
- **Integration suites.** No Redis Software fixture was used. The change only affects in-process evaluation of streamed join residuals.
- **The exact aggregate's merge shards** (`HAVING` across goroutines; see the [spec](spec.md#not-covered)) are not tested.
