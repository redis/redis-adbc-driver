# Validation

2026-11-30 (UTC). Base: main `19f08665`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result:** the exact aggregate's merge shards did race on the statement cache. With the change, they evaluate `HAVING` without a data race and return the expected groups. On main's code, the new test aborts the test binary with `fatal error: concurrent map writes`, reports data races under `-race`, and once returned wrong groups. #748's evidence was unit-level only (macOS arm64, Go 1.27.4 race detector). A follow-up after it merged reproduced the race with SQL on Redis Software Flex; see [SQL on Software Flex](#sql-on-software-flex-follow-up).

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

## SQL on Software Flex (follow-up)

2026-12-01 (UTC), after #748 merged. Base: main `a3ed3db0`, whose tree is #748's `44310b54`.

**Result:** the race reaches SQL on a Software Flex managed table.
- **On the code before #748:** 6 of 13 plain runs aborted the client process, and every run under `-race` reported data races. Two `-race` runs returned wrong groups with no error.
- **With #748:** every run returned the expected groups, and `-race` reported no races.

**The test:** `TestSQLFlexPartitionedAggregateHavingInLists` (`go/flex_parallel_reads_integration_test.go`), added in this follow-up.
- **Table:** a Flex managed table of 196,608 rows (3 × `aggregatePartitionRows`) in 4,096 groups of 48 rows, with `q = g`. It is large enough for the partitioned aggregate. Driver options: Flex, 4 query workers, worker budget 4.
- **Query:** run 8 times per test run, each time as a new statement with an empty statement cache:

  ```sql
  SELECT g, COUNT(*), SUM(q) FROM it_fpa_having GROUP BY g
  HAVING (COUNT(*) IN (1, 2, 3) OR SUM(q) IN (0, 480, …, 14880)) AND SUM(q) + '1' > 1
  ORDER BY g
  ```

  The OR of IN lists has the shape of TPC-DS Q48's `IN (…)` predicates. The long list (32 values) is answered by a hash set, and `+ '1'` has an untyped literal operand.
- **Checks:** each statement must return the 31 groups `g = 10, 20, …, 310` and use the partitioned aggregate (diagnostics plan kind `partitioned_exact`).

**Fixture:** created for this run by `go/flex-setup.sh`, with its own Compose project, container name and ports (API 19643, database 19600). It was removed afterwards.

| | |
|---|---|
| Redis Software | 8.2.6-58, one node, trial license |
| Database | Redis 8.8.0 on Flex (`bigstore` version 2, Search on Flex). 1024 MB, 256 MB of it in RAM. One shard, TLS, `noeviction`. |
| QPF | Verified through the management API before the runs: active, scaling factor 4, 6 Search workers, `mnp` routing, 32 connections |
| Docker | Docker Desktop 29.9.3, linux/arm64 VM with 16 CPUs and 31.5 GiB |
| Client | macOS 26.7.3 arm64, Go 1.27.4. Reached the database through Docker's published port `127.0.0.1:19600`, not the server's network namespace. |

**Builds:** four test binaries, built in `go/` with `go test -c [-race] -o <name>.test .`. Each ran as `<name>.test -test.run '^TestSQLFlexPartitionedAggregateHavingInLists$' -test.count=1`, with `REDIS_URI` set to the fixture's `REDIS_FLEX_URI`.
- **Pre-fix builds** add `-overlay`, which replaces `go/partitioned_aggregate.go` with main `19f08665`'s, where the shards share one executor. It also leaves out `partitioned_aggregate_merge_race_test.go`, which calls `mergeAggregateShards`.
- **Fixed builds** are this branch's code.

| Build | Runs | Result |
|---|---:|---|
| Pre-fix | 13 | **6 aborted** the process: `concurrent map writes` (5) or `concurrent map read and map write` (1). The faulting frames were `buildInList` (3), `literalOperandType` (2) and `evalInList` (1). The other 7 passed. |
| Pre-fix, `-race` | 3 | **All 3 failed**, with 33, 11 and 24 race reports. Run 1's fourth statement returned 8 of the 31 groups (`g` = 40, 60, 70, 210, 220, 230, 300, 310). Run 2 aborted with `concurrent map read and map write` in `evalInList`. Run 3's second statement returned 3 of the 31 groups (`g` = 10, 190, 240). |
| Fixed | 14 | All passed. |
| Fixed, `-race` | 3 | All passed, with no race reports. |

- **The race stacks** are in the same places as in the unit test: `inSet.build`, `contains` and `eval`; `buildInList`, `evalInList` and `literalInList`; `inList.safeFor`; and `literalOperandType`.
- **No error accompanied the wrong groups.** They match a shard that read the shared hash set while another shard was still building it. They were seen only in `-race` builds, whose scheduling differs. The plain pre-fix runs either aborted or returned the expected groups.
- **Timing:** a whole test run, including loading the table, took 13–16 s in a plain build, except the first two runs on the new fixture (44 and 48 s), and 14–55 s under `-race`.

## Not covered

- **Software RAM tables.** RAM tables share the partitioned aggregate, so the race applied there too, but the SQL-level run used Software Flex only, where analytical validation runs.
- **Integration suites.** Only the new test ran against Redis. The change only affects how the merge shards evaluate expressions in-process.
