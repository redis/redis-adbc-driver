# Validation

2026-12-02; base main `801e8858`. See [intent](intent.md), [spec](spec.md),
[plan](plan.md).

## Environment

- **Server:** one local Redis Software 8.2.6-58 cluster (Redis 8.8.0) hosts
  three databases:
  - the SF1 Flex benchmark database: one shard, 64 GiB with an 8 GiB RAM tier;
  - a dedicated Flex test database;
  - a dedicated RAM test database.

  Settings: TLS, RESP3 and `noeviction`. Active 4x QPF is verified through the
  management API (6 Search workers, `mnp`, 32 connections) before and after
  the SF1 run.
- **Client:** Linux containers in the server's network namespace:
  - Go tests ran in `golang:1.27.4-bookworm`, with the host module cache
    read-only and `GOPROXY=off`;
  - SF1 queries ran through the OLAP harness client image, with 4 CPUs and
    8 GB of memory.
- **Host:** macOS Docker Desktop, which compressed memory throughout (12–14
  GiB in the compressor during the SF1 run).

## Tests

**`TestSemiResidualKeptRowsDecideLikeAllRows`** (unit test, no Redis).
- **What it runs.** 200 random groups of up to 6 rows each, for every pairing
  of:
  - **4 domains:** bigint; decimal with 1.0 and 1.00; double with NaN, −0, 0,
    1.5 and −∞; text. Each domain includes NULL.
  - **10 residual shapes:** `<>`, and each ordering operator in both
    orientations, plus two multi-conjunct shapes.
- **What it checks.** The kept entries answer every combination of outer
  values as all the rows do. One-conjunct groups stay within their bound: 2
  for `<>`, 1 for an ordering operator.
- **Mutation check.** With the `>`/`>=` flip removed from `keepResidualRow`,
  the test fails.

**`TestVisitSelectRowsStreamsPlainScans`** (12,288 rows, three 4,096-row
pages).
- **What it checks.**
  - `visitSelectRows` returns exactly `runSelect`'s rows, in order, for 8
    plans: plain, `<>` filter, residual expression, `IS NULL`, empty, ORDER BY,
    LIMIT and DISTINCT. The last three keep `runSelect`'s path.
  - Stopping after one row sent 4,098 Redis commands. A full read sent 12,293.
- **Failing-first.** With `visitSelectRows` forced onto `runSelect`, the
  early stop sent 12,293 commands. The test then fails in both the default and
  Flex subtests.
- **Where it passes:**
  - both subtests on the RAM test database;
  - the Flex subtest on the Flex test database.

**Related suites, on the RAM test database.** These pass:
- semi-join: `TestSQLSemiJoins`, `TestSQLSemiJoinResiduals`,
  `TestSQLSemiJoinWholeBuildByCost`, `TestSQLSemiJoinParallelProbes`,
  `TestSQLSemiJoinJoinedBodies` and `TestSQLFlexSemiJoinBuildsInnerOnce`;
- subquery: `TestSQLSubquer*`, `TestSQLScalarSubqueryRows`,
  `TestSQLGroupedSubquery*`, `TestSQLInSubqueryHashSet`,
  `TestSQLDistinctOnInCorrelatedSubquery`, `TestSQLEmptySetOpsAndSubqueries`
  and `TestSQLAliasScopeSubqueryPaths`;
- `TestSQLScalarProbeMatchesPerRowRuns`.

Under `-race`, the new tests and the semi-join suites pass with no race
reports.

**On the Flex test database,** `TestSQLFlexSemiJoinBuildsInnerOnce` also
passes. `TestSQLSemiJoinResiduals` has no Flex subtest, so it can't run there:
Flex refuses SORTABLE without the Flex option.

**Full package on the RAM test database** (`go test -count=1 -p 1 ./...`):
- Every package passes except the root package, where one test fails:
  `TestManagedCandidatePagesBoundedAndComplete` (`redundant candidate queries:
  4, maximum 3`).
- It fails the same way on main and is tracked in
  [#753](https://github.com/redis/redis-adbc-driver/issues/753). The root
  package took 520 s.
- Without `-v`, skips weren't counted. Suites that need `REDIS_FLEX_URI` or
  other endpoints skip in this environment.

**Unit-only pass and static checks.** `env -u REDIS_URI go test -count=1 -p 1
./...` passes in all 7 packages with tests. `gofmt -l` is clean, and `go vet
./...` passes.

## SF1 Flex: TPC-H Q21

Method:
- Each library ran Q21 once with `probe/profile_query.py` (a 900 s statement
  timeout), fully fetched.
- Results were compared with DuckDB through the harness's `equal()`.
- Both runs read the same loaded and compacted SF1 managed tables. The
  lineitem index holds 6,001,215 documents.

| | main208 (main `208a7c63`) | this change |
|---|---:|---:|
| Library SHA-256 | `7bd3d1d88c0676c1…` | `0ad0117fb52ac08a…` |
| Run (UTC) | 2026-12-02 03:00 | 2026-12-02 17:32 |
| Result | killed in `select_scan`, no result | 100 rows, equal |
| Execute time | over 203 s (last sample) | 98.1 s |
| Go heap | 5.34 GB at the last sample | 2.10 GB at return |
| Allocated during execute | 15.4 GB by the last sample | 33.4 GB |
| Redis commands | 6,993,328 by the last sample | 13,017,995 |
| Rows processed | 6,978,180 by the last sample | 12,979,395 |

- **Main's numbers are from its last progress sample.** By then it had
  processed 6,978,180 rows: exactly one lineitem build (6,001,215) plus the
  outer join's 976,965. Its client container was then killed, so main208's
  column stops there.
- **Rows processed is the expected work.** It is the two lineitem builds
  (2 × 6,001,215) plus the outer join's 976,965 rows.
- **No driver code changed** between `208a7c63` and the base `801e8858`
  except Q20's scalar probes (#779), which Q21 doesn't use.
- **Q21 still exceeds 60 s.** This was a single run on a shared,
  memory-pressed host, so treat the absolute time as approximate.

**Measured pieces.** Q21's pieces were profiled with the build used to validate
#779 (`0f26ce0ef6acf6b9…`):
- The outer join, without the subqueries, took 29.9 s and validated.
- The l2 body as a plain select read all 6,001,215 rows in 56.0 s, at an 8.03
  GB heap. It was killed before returning.
