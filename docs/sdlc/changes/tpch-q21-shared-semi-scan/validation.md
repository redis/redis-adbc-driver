# Validation

2026-12-02 (UTC); base main `eb8db398`. See [intent](intent.md), [spec](spec.md),
[plan](plan.md).

## Environment

- **Server:** one local Redis Software 8.2.6-58 cluster (Redis 8.8.0) hosts
  three databases:
  - the SF1 Flex benchmark database: one shard, 64 GiB with an 8 GiB RAM tier;
  - a dedicated Flex test database;
  - a dedicated RAM test database.

  Settings: TLS, RESP3 and `noeviction`. Active 4x QPF is verified through the
  management API (6 Search workers, `mnp`, 32 connections) before and after
  each SF1 run.
- **Client:** Linux containers in the server's network namespace:
  - Go tests ran in `golang:1.27.4-bookworm`, with the host module cache
    read-only and `GOPROXY=off`;
  - SF1 queries ran through the OLAP harness client image, with 4 CPUs and
    8 GB of memory.
- **Host:** macOS Docker Desktop, which compressed memory throughout (8.1–13.4
  GiB in the compressor during the SF1 runs).

## Tests

**`TestSemiJoinSiblingsShareOneScan`** (default and Flex subtests).
- **Fixture.** An inner table of 960 rows (default; small enough to be built
  before the outer rows) or 12,288 rows (Flex: three 4,096-row pages), with
  NULL keys, residual and predicate columns; 1,200 outer rows.
- **What it checks.** For an EXISTS and a NOT EXISTS over the inner table:
  - in both orders;
  - with an EXISTS predicate (`l2.a <= l2.b`) disjoint from the NOT EXISTS
    one (`l3.a > l3.b`);
  - as a filter on one input of a self-join (Q21's shape),

  the count matches a Go evaluation in three-valued logic. Both bodies are
  built whole, the inner table's rows are read once (row HMGET/HGETALL count
  equals N), and one body is built from its sibling's scan.
  - **Isolation:** a NOT EXISTS whose condition divides by zero on rows that
    its per-row runs never reach fails alone. The EXISTS is still built from
    the shared scan, and the count is right.
  - **Different tables** aren't shared.
- **Failing first.** On main's code the test read 1,920 inner rows for 960
  (default) and 24,576 for 12,288 (Flex). Its counts and the isolation check
  already passed there.
- **Mutation checks** (temporary edits to `semijoin_shared.go`, reverted):
  - Failing every body when one fails makes the isolation check fail in both
    subtests.
  - Keeping the trigger's predicate on the shared scan
    (`req.where.residual = nil` instead of a fresh `wherePlan`) makes the
    disjoint-predicate counts wrong in both subtests: 936 rows instead of
    582, and 1,115 instead of 820.
- **Where it passes:**
  - both subtests on the RAM test database;
  - the Flex subtest on the Flex test database.

  The default subtest can't run on the Flex test database: Flex refuses
  SORTABLE without the Flex option, as for `TestVisitSelectRowsStreamsPlainScans`.

**Related suites, on the RAM test database under `-race`.** 23 top-level tests
pass with no skips and no race reports:
- semi-join: `TestSQLSemiJoins`, `TestSQLSemiJoinResiduals`,
  `TestSQLSemiJoinWholeBuildByCost`, `TestSQLSemiJoinParallelProbes`,
  `TestSQLSemiJoinJoinedBodies`, `TestSQLFlexSemiJoinBuildsInnerOnce`,
  `TestSemiResidualKeptRowsDecideLikeAllRows` and the new test;
- `TestVisitSelectRowsStreamsPlainScans`;
- subquery: `TestSQLSubqueries`, `TestSQLSubqueryDML`,
  `TestSQLSubqueryOuterOnlyCondition`, `TestSQLScalarSubqueryRows`, the five
  `TestSQLGroupedSubquery*` tests, `TestSQLInSubqueryHashSet`,
  `TestSQLDistinctOnInCorrelatedSubquery`, `TestSQLEmptySetOpsAndSubqueries`
  and `TestSQLAliasScopeSubqueryPaths`;
- `TestSQLScalarProbeMatchesPerRowRuns`.

**On the Flex test database,** the Flex subtests of the new test and
`TestVisitSelectRowsStreamsPlainScans`, `TestSQLFlexSemiJoinBuildsInnerOnce`
and `TestSemiResidualKeptRowsDecideLikeAllRows` pass.

**Full package on the RAM test database** (`go test -count=1 -p 1 ./...`): all
7 packages with tests pass; the root package took 534 s. Without `-v`, skips
weren't counted. Suites that need `REDIS_FLEX_URI` or other endpoints skip in
this environment.

**Unit-only pass and static checks.** `env -u REDIS_URI go test -count=1 -p 1
./...` passes in all 7 packages with tests. `gofmt -l` is clean, and `go vet
./...` passes.

## SF1 Flex: TPC-H Q21 and Q4

**Method.**
- Each run executed Q21 and then Q4 once with `probe/profile_query.py` (a 900 s
  statement timeout), fully fetched.
- Results were compared with DuckDB through the harness's `equal()`.
- The libraries alternated main, this change, this change, main, on the same
  loaded and compacted SF1 managed tables.
- Libraries:
  - main: `9a0b4a6f210ffd43…`, built from `143e7a12` plus #782's driver
    change, the same driver code as main `eb8db398`;
  - this change: `8c40b8b5c39dd3fb…`, built from this tree on `eb8db398`.

| Run (UTC 2026-12-02) | Library | Q21 | Q21 rows processed | Q21 Redis commands | Q4 |
|---|---|---:|---:|---:|---:|
| 20:51 | main | 101.6 s | 12,979,395 | 13,017,995 | 39.5 s |
| 20:54 | this change | 56.0 s | 6,978,180 | 6,993,337 | 39.8 s |
| 20:55 | this change | 56.0 s | 6,978,180 | 6,993,331 | 39.9 s |
| 20:57 | main | 107.4 s | 12,979,395 | 13,017,992 | 41.4 s |

- **Every result is equal:** Q21's 100 rows and Q4's 5.
- **Rows processed** fall from two lineitem builds plus the outer join
  (2 × 6,001,215 + 976,965) to one build plus the join (6,001,215 + 976,965).
- **Memory.** Allocation during Q21's execution fell from 33.4 GB to 22.6 GB.
  The Go heap at return was 2.18 and 2.61 GB with main, and 2.37 and 2.23 GB
  with this change.
- **Q4,** with a single EXISTS, is the control. It is unchanged.
- **Caveat.** These are single runs on a shared, memory-pressed host. The
  ordering and the repeat agree, but treat the absolute times as approximate.
