# Validation

2026-11-30 (UTC). Base: main `19f08665`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result:** the exact aggregate's merge shards did race on the statement cache. With the change, they evaluate `HAVING` without a data race and return the expected groups. On main's code, the new test aborts the test binary with `fatal error: concurrent map writes`, reports data races under `-race`, and once returned wrong groups. The evidence is unit-level only (macOS arm64, Go 1.27.4 race detector). No Redis fixture was used; see [Not covered](#not-covered).

## The regression test

**`TestAggregateMergeShardsHavingCachePerShard`** (`go/partitioned_aggregate_merge_race_test.go`, no Redis).
- It builds a tuple-aggregate plan by hand: `GROUP BY g` with `COUNT(*)` and `SUM(v)`, which `tupleAggregateShape` accepts as partial groups.
- It spills 256 groups from two simulated partition workers, each with one row `v = g`, into the 16 shards by group key (`aggregateSpillShard`).
- It runs `mergeAggregateShards` with one of two `HAVING`s:

| Case | `HAVING` | Cache state it fills |
|---|---|---|
| `IN lists` | `COUNT(*) IN (1, 3, 5) OR SUM(v) IN (0, 4, …, 124)` | `inLists`: a short list (evaluated as written) and a 32-value hash set |
| `untyped literal` | `SUM(v) + '1' > 101` | `literalTypes` |

It checks:
- **Groups:** the even groups below 64, or the groups from 51 to 255. Every group has `COUNT(*) = 2`.
- **Hash set:** the long list was answered by its hash set (`subqueryStats.inLists`).
- **Statement cache:** the executor's own `inLists` and `literalTypes` are still empty after the merge.

## Before and after

**Main's code**, with only the shard loop moved into `mergeAggregateShards` unchanged.

First version of the test, with both `HAVING`s in one: `(… IN … OR … IN …) AND SUM(v) + '1' > 0`.
- Without `-race`: 3 of 3 runs aborted with `fatal error: concurrent map writes`, in `evalInList` or `buildInList`.
- With `-race`: 4 of 4 runs failed, with 4–33 race reports each, and each also hit the same abort.
- The race stacks are in `evalInList`, `buildInList` and `literalInList` (the `inLists` map), `inList.safeFor`, and `inSet.build`, `contains` and `eval`.

The final test, per case (`go test -count=1 -race -run 'TestAggregateMergeShardsHavingCachePerShard/<case>' .`):

| Case | Run | Race reports | Result |
|---|---|---:|---|
| `IN lists` | 1 | 2 | aborted: `concurrent map writes` |
| `IN lists` | 2 | 35 | FAIL: the merge wrote 34 IN lists into the statement cache |
| `IN lists` | 3 | 48 | FAIL: 13 of the 32 expected groups (`[4 8 14 18 24 28 30 32 46 54 56 58 62]`), no error |
| `untyped literal` | 1–3 | 2, 3, 3 | FAIL: the merge wrote 1 literal type into the statement cache. The races are in `literalOperandType`. |

The groups lost in `IN lists` run 3 match a shard that read the shared hash set while another shard was still building it.

**With the change:**
- `go test -count=20 -race -run TestAggregateMergeShardsHavingCachePerShard .` passes.
- `-count=50 -race` passes: 100 subtest passes, no race reports.

## Suites

- **Unit-only suite:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` passes. All packages are ok (4 have no test files); the root package took 30.7 s. Integration tests skip without Redis.
- **Aggregate, spill and IN-list tests with the race detector:** `go test -count=1 -race -run 'Aggregate|Having|Spill|Tuple|InList|Partition|Merge' -v .` passes. 89 passed, 141 skipped (they need Redis), none failed, no race reports.
- **`go vet .`** reports one finding, in `go/live_ingest_creation_integration_test.go:235` (copies `store`, which contains a `sync.Mutex`). That file is unchanged from main. Nothing is reported for the changed files, including the executor copies.
- **`gofmt -l`** reports none of the changed files. `go/infoschema_test.go` is listed, unchanged from main.

## Not covered

- **A SQL-level run against Redis.** No query with such a `HAVING` was run on a Redis Software Flex or RAM fixture, and none is known to have failed. A confirmation would run a 65,536-row or larger `GROUP BY` with `HAVING … IN (…)` repeatedly on Software Flex (managed tables), where analytical validation runs.
- **Integration suites.** No Redis fixture was used. The change only affects how the merge shards evaluate expressions in-process.
