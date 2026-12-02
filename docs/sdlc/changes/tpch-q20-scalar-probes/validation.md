# Validation

2026-12-02; base main `94248c23`. See [intent](intent.md), [spec](spec.md),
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
  - SF1 queries ran through the OLAP harness client image.
- **Host:** macOS Docker Desktop, which compressed memory throughout. Two
  other sessions' Redis containers shared the host.

## Tests

**New test: `TestSQLScalarProbeMatchesPerRowRuns`.** Each shape runs twice:
once probing, and once with `AND RANDOM() >= 0` in the body, which forces
per-row runs and serves as the oracle. Both runs must return the same rows.
- **Probing shapes.** In the default subtest on the RAM test database:

  | Shape | Rows | Probing work | Per-row oracle |
  |---|---:|---|---|
  | Q20 (IN domain) | 344 | 1 run, 2 batches | 602 runs |
  | COUNT, NULL keys | 485 | 3 batches | 1,203 runs |
  | MAX in COALESCE | 263 | 3 batches | 601 runs |
  | AVG, outer on the left | 240 | 3 batches | 1,203 runs |

  In the Q20 shape, the 1 run is the IN body. The Flex subtest gives the same
  rows, with 5 batches for the two 1,203-row shapes, because its pages hold
  256 rows.
- **Refused shapes run per row** with identical results: a float SUM or MAX,
  LIMIT, `l.pk + 0 = ps.pk`, and `l.sk < p.pk`.
- **A key beyond exact doubles.** 2^53 + 1 stops probing and matches only
  itself.
- **Failing-first.** With `planScalarProbe` disabled, the four probing shapes
  fail on their work counts (602, 1,203, 601 and 1,203 per-row runs).
- **Where it passes:**
  - both subtests on the RAM test database;
  - the Flex subtest on the Flex test database.

  The default subtest can't run on a Flex database: Flex refuses SORTABLE
  without the Flex option (`Disk index does not support SORTABLE fields`).
  Ordinary suites have the same limit.

**Related suites, on the RAM test database:**
- These pass: semi-join (`TestSQLSemiJoin*`, `TestSQLFlexSemiJoinBuildsInnerOnce`),
  subquery (`TestSQLSubquer*`, `TestSQLScalarSubqueryRows`, `TestSQLGroupedSubquery*`,
  `TestSQLInSubqueryHashSet`, `TestSQLDistinctOnInCorrelatedSubquery`,
  `TestSQLEmptySetOpsAndSubqueries`, `TestSQLAliasScopeSubqueryPaths`),
  `TestScalarCohort*`, `TestDeferredCompositeDemand*`,
  `TestSQLScalarAggregateScanEquivalent` and `TestBugIssueScalarRegressions`.
- Under `-race`, the probe, semi-join and subquery suites pass with no race
  reports.

**Full package on the RAM test database** (`go test -count=1 -p 1 ./...`):
- Every package passes except the root package, where one test fails:
  `TestManagedCandidatePagesBoundedAndComplete` (`redundant candidate queries:
  4, maximum 3`).
- That test fails the same way on an untouched copy of main `94248c23`. It is
  tracked in [#753](https://github.com/redis/redis-adbc-driver/issues/753),
  where the rerun is recorded.
- The first full run preceded the final MIN/MAX restriction. A rerun on the
  committed tree gave the same result: only that test failed, and the root
  package took 540 s.
- Without `-v`, skips weren't counted. Suites that need `REDIS_FLEX_URI` or
  other endpoints skip in this environment.

**Unit-only pass and static checks:** `env -u REDIS_URI go test -count=1 -p 1
./...` exits 0. `gofmt -l` is clean and `go vet .` passes.

## SF1 Flex: TPC-H Q20

Method:
- Each library ran once with `probe/profile_query.py` (a 900 s statement
  timeout), fully fetched.
- Results were compared with DuckDB through the harness's `equal()`.
- Both runs read the same loaded and compacted SF1 managed tables. The
  lineitem index holds 6,001,215 documents.

| | main208 (main `208a7c63`) | this change |
|---|---:|---:|
| Library SHA-256 | `7bd3d1d88c0676c1…` | `0f26ce0ef6acf6b9…` |
| Run (UTC) | 2026-12-02 02:47 | 2026-12-02 16:59 |
| Result | 186 rows, equal | 186 rows, equal |
| Execute time | 434.6 s | 38.9 s |
| Redis commands | 1,194,372 | 1,014,371 |
| Redis round-trip worker time | 431.5 s | 119.2 s |
| Bytes read | 499.5 MB | 83.4 MB |
| Allocated during execute | 5.67 GB | 2.25 GB |
| Host compressor | 8–15 GiB | 15.9 GiB |

- **Same driver code apart from this change.** No driver source changed
  between `208a7c63` and the base `94248c23`.
- **The speedup isn't from a quieter host.** The new run had at least as
  much memory pressure.
- **`processed_rows` is the same** (1,010,154) because it counts the
  statement's own scans: part and partsupp. The 180,001 fewer commands are
  the 8,508 per-row lineitem runs replaced by 9 grouped batches.
- **Q20 is now under 60 s.** These are single runs on a shared, memory-pressed
  host, so treat absolute times as approximate. The 11× ratio is far beyond
  that noise.
- **What remains** is the statement's own reads of part and partsupp. Those
  pieces took about 40 s when profiled separately.
