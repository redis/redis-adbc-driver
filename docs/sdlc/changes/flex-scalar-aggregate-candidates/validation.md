# Validation

2026-12-09 (UTC). Base: main `177990fe`; change commit `1dfd31d2`. See
[intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **The ungrouped aggregate now takes Q8's row source for Q2's filter.** At
  test scale, with Q2's ratio of set to a worker's budget, it reads the
  6,667 complete candidates of `adv <> 0` with two Search queries, where
  main's four workers each counted the filter and read all 40,000 rows.
- **Over the shared budget it reads exact directory ranges**, with one
  Search query instead of one per worker.
- **Results are unchanged**: every plan's integer results equal a count of
  the generated data, and every result equals a RAM table's.
- **The full Flex URI suite** has exactly its listed known failure.
- **At production budgets Q2's shape is about 6× faster here:** on a
  500,000-row table whose filter keeps 166,666 rows (over a worker's own
  budget, inside the shared one, as Q2's 202,134 of 10M are), main fetched
  all 500,000 rows in a median 8.63 s and the change fetched the 166,666
  candidates in 1.47 s, with identical results
  ([A/B](#production-budgets-ab-of-main-and-the-change)).
- **Not measured: Q2 at 10M rows.** ClickBench was not rerun. Q8, which has
  Q2's filter and reads the same 202,134 candidates, took 3.4 s hot in the
  pilot; Q2 reads them the same way now, but its time is not claimed.

## Environment

- **Fixture:** a dedicated `flex-setup.sh` fixture of this worktree (its own
  Compose project, container and ports) on the developer's macOS host
  (Apple silicon, Docker Desktop; the Software node reports 16 cores and 23.4 GiB).
  Redis Software 8.2.6-58, Redis 8.8.0, Search 8.8.8, Flex v2
  (`bigstore_version` 2) with `search_on_bigstore`, 1 shard, 2 GiB with
  512 MiB of RAM, `noeviction`, TLS. Active 4x QPF (6 Search workers, `mnp`,
  32 connections), verified through the management API by `flex-setup.sh`
  and by `flex-uri-suite.sh` before the suite.
- **Route:** Go tests on the macOS host over the Docker published port
  (TLS, RESP3).

## The focused test, before and after

`TestSQLFlexScalarAggregateCandidates`
(`go/flex_scalar_aggregate_candidates_integration_test.go`) on the fixture
in Flex mode:

| Phase | main `177990fe` | change |
|---|---|---|
| Four workers, set over a worker's budget | **fails**: `exact_directory_ranges`, 40,000 rows fetched, 4 Search queries (one count per worker) | complete candidates, 2 chunks, 2 workers, 6,667 rows fetched, 2 Search queries |
| One worker | not reached | complete candidates, 6,667 rows fetched, 2 Search queries |
| Unpushed `a = id` | not reached | the same 6,667 candidates; the predicate keeps the 5,715 with a non-NULL `a` |
| Over the shared budget | not reached | exact directory ranges, 40,000 rows, 1 Search query |
| Broad range in 10 windows | not reached | windows prove the refusal in one wave (at most 6 Search queries), exact directory ranges |
| After UPDATE and DELETE (overlay) | not reached | exact directory ranges, 39,429 rows, oracle's results |

Main's failure was recorded with a test binary built from `177990fe` plus
the new test file.

## Production budgets: A/B of main and the change

The focused test lowers a worker's budget to reach the plan at test scale.
This A/B keeps every budget at its default, on the same fixture, route and
Flex mode (`adbc.redis.flex=true`, the Flex defaults of 32 query workers and
a fixed budget of 32).

- **Table:** `ab_q2 (id BIGINT, adv SMALLINT, v DECIMAL(7,2), a INTEGER)`,
  500,000 rows from one `INSERT ... SELECT` over `generate_series(1,500000)`:
  `adv = i % 30 + 1` when `i % 3 = 0` and 0 otherwise,
  `v = (i % 1000) * 0.01 - 3`, `a = i`. One published segment.
- **Budgets:** `adv <> 0` keeps 166,666 rows: more than a worker's own
  131,072-row budget, less than the shared budget (`flexSharedFor`: 524,288
  rows at this size). Q2's 202,134 of 10M stand the same way: over 131,072,
  under that table's 1,000,000.
- **Queries:** Q2's shape, `SELECT COUNT(*) FROM ab_q2 WHERE adv <> 0`, and
  `SELECT COUNT(*), SUM(a), MIN(v), MAX(v) FROM ab_q2 WHERE adv <> 0`.
- **Method:** two test binaries, built from `git archive` trees of
  `177990fe` (main) and `1dfd31d2` (change) plus one uncommitted scratch
  test that runs each query three times on one new connection. Four processes
  alternated main, change, main, change (18:58:16–19:00:25Z); the table was
  loaded once before them. Times are each statement's client wall time
  around `flexPlan`: execution, the fetched Arrow result and its diagnostics.
- **Host memory:** steady through all four processes. The compressor held
  about 15 GiB before and after; decompression ran at 1–3 MiB/s,
  compression at 0, and swapouts did not change. The shard did not restart.

| Query | main: median (range), 6 runs | change: median (range), 6 runs | Rows fetched (HMGET) main / change |
|---|---|---|---|
| `COUNT(*) WHERE adv <> 0` | 8.63 s (7.76–8.81) | 1.47 s (1.38–2.19) | 500,004 / 166,670 |
| `COUNT(*), SUM(a), MIN(v), MAX(v)` | 9.50 s (9.26–10.06) | 1.56 s (1.51–1.61) | 500,004 / 166,670 |

- **Results** were identical in all 24 statements, `166666` and
  `166666 | 41666583333 | -3.00 | 6.99`, equal to the generated data's
  count, sum (3 × 166,666 × 166,667 / 2), minimum and maximum.
- **Plans:** the change read complete candidates (`complete_flex_candidates`
  true, 41 chunks of at most 4,096 rows, a grant of 32) every time; main read
  all 500,000 rows from directory ranges every time. Main's recorded plan
  kind is a worker's `typed_aggregate_inputs`, because its workers' plans
  replace the coordinator's; the change records the coordinator's plan again
  after its workers finish.
- **With the change, each process's first Q2** (2.19 s and 2.00 s) was
  slower than its later runs (1.38–1.47 s); main's first runs were not.
- **Scope:** one host, one table shape and one selectivity (a third of the
  rows). The speedup is the shape of the gain, not a ClickBench time; at
  Q2's 2% the candidates are a smaller share of the table than here.

## Checks

- **`make -C go test-flex-uri`** (`flex-uri-suite.sh`) on the fixture,
  commit `1dfd31d2`, 18:20–18:49Z: 1,728 top-level tests passed, 598
  skipped, 1 failed; with subtests 3,907 passed, 1,102 skipped, 1 failed.
  The one failure is the listed `TestSQLTagLongValues`, so the check
  passed. `TestSQLFlexScalarAggregateCandidates`,
  `TestSQLFlexPartitionedAggregate`,
  `TestSQLFlexPartitionedAggregateCandidates`,
  `TestSQLFlexPartitionedAggregateHavingInLists`,
  `TestSQLCheckedParallelInputs` and `TestExecutionDiagnosticsLive` passed
  in it. `TestSQLParallelAggregates` skips there, as before.
- **Snapshot directory aggregates on Flex:** `-run
  'TestSnapshotDirectoryAggregate|TestDirectoryAggregate'` with
  `REDIS_SNAPSHOT_URI` on the same fixture and `REDIS_SNAPSHOT_FLEX=true`:
  7 passed. `TestSnapshotDirectoryAggregateHighRowIDs` skips on Flex (the
  2^53 allocator ceiling) and `TestSnapshotDirectoryAggregateProfile` is
  opt-in.
- **Race detector:** `TestSQLFlexScalarAggregateCandidates`,
  `TestSQLFlexPartitionedAggregateCandidates` and
  `TestSQLCheckedParallelInputs` pass under `-race` on the fixture.
- **Unit-only pass:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI -u
  REDIS_SNAPSHOT_URI -u REDIS_SNAPSHOT_CLUSTER_URI go test -count=1 -p 1
  ./...` passes. `gofmt -l` is empty and `go vet ./...` is clean. No server
  function changed, so `genfunctions -check` was not needed.

## Not covered

- **ClickBench at 10M rows.** Q2 was not rerun on the pilot's host or
  backup.
- **The Software RAM fixture** (`make -C go test-software`) and the OSS
  suites were not run: the change applies only with Flex
  (`flexSnapshotTable`); RAM plans and their diagnostics are unchanged.
- **Multi-segment candidates.** With Flex, an overlay's filter is not pushed
  to Search, so the candidate path here applies to single-segment published
  tables, as the grouped aggregate's does; after DML the test reads
  directories.
- **The PostgreSQL differential corpus** was not run.
- **Review:** human review is pending.
