# Validation

2026-12-02; base main `143e7a12`. See [intent](intent.md), [spec](spec.md),
[plan](plan.md).

## Environment

- **Server:** one local Redis Software 8.2.6-58 cluster (Redis 8.8.0) hosts
  three databases:
  - the SF1 Flex benchmark database: one shard, 64 GiB with an 8 GiB RAM tier;
  - a dedicated Flex test database;
  - a dedicated RAM test database.

  Settings: TLS, RESP3 and `noeviction`. Active 4x QPF is verified through the
  management API (6 Search workers, `mnp`, 32 connections) before and after
  each SF1 run, with no failed checks.
- **Client:** Linux containers in the server's network namespace:
  - Go tests ran in `golang:1.27.4-bookworm`, with the host module cache
    read-only and `GOPROXY=off`;
  - SF1 queries ran through the OLAP harness client image, with 4 CPUs and
    8 GB of memory.
- **Host:** macOS Docker Desktop, which compressed memory throughout (8.7–14.8
  GiB in the compressor during the SF1 runs).

## Tests

**`TestFlexUnionBatchesSplitsOnlyExactKeyUnions`** (unit test, no Redis).
- **Splitting.**
  - A 600-key sparse union splits into 3 batches. Every batch keeps the text
    before and after the union, including a TAG term with an escaped `)`, a
    negation and a quoted `|`.
  - Every key appears exactly once across the batches.
  - Duplicated and unsorted terms and disjoint ranges also split. With two
    unions, the larger one is split.
- **Refusals.** It checks 19 forms, which aren't split: too few terms,
  top-level OR, negated, optional or field-scoped groups, an optional term,
  unseparated text, a widened union, two fields, an overlap, decimal,
  infinite, exclusive, inexact and reversed bounds, unbalanced and
  mismatched brackets, an unclosed quote, and a TAG union.
- **Mutation check.** With the disjointness check removed, the overlap case
  is split and the test fails.

**`TestCompleteSnapshotSearchBatchesMatchOneQuery`** (unit test, no Redis). A
fake index answers `FT.INFO` and evaluates each `FT.SEARCH` literally.
- **Same reply.** For `@a:[0 2]` and a 1,200-key union, the batched read
  returns the single query's count and keys. It took 5 `FT.SEARCH` calls of at
  most 256 terms, with 2–6 running at once.
- **Counts and limits.**
  - The count probe (`n = 0`) gives the same count and no keys.
  - A fetch whose count exceeds `n` gives no keys, and
    `completeSnapshotIDsWithin` rejects it.
- **Failures.**
  - A warning in one batch is returned as the reply.
  - A lost reply in one batch fails the read, even though another batch
    refused its LIMIT.
  - When every batch refuses its LIMIT, the read returns
    `errCompleteSnapshotLimit`.
- **Mutation check.** With batching disabled, the call-count, batch-size and
  over-`n` checks fail.

**`TestSQLFlexKeyUnionBatches`** (SQL, against Redis).
- **What it runs.** A Flex join of 3,000 dimension rows and 9,000 fact rows,
  whose filter selects 1,000 keys with no two consecutive.
- **What it checks.**
  - The exact count and sum.
  - A `parallel_streaming_star_join` plan reading shared complete Flex
    candidates.
  - No `FT.SEARCH` of more than 256 terms, and at least 4 batches.
- **Failing-first.** With batching disabled, it sent one 1,000-term search and
  failed.
- **Where it passes:** the RAM test database and the Flex test database.

**Flex candidate, star-join and snowflake suites.** The run selected
`TestCompleteSnapshotSearchBatches`, `TestFlexUnionBatches`,
`TestSQLFlexKeyUnionBatches`, `TestFlexComplete`, `TestParallelStar`,
`TestSQLFlex`, `TestFlexLargeFactDemand` and `TestSnapshotFlex`.
- **On the RAM test database:**
  - 54 top-level tests pass.
  - `TestSnapshotFlexMetadataCount` skips: it needs a dedicated snapshot Flex
    database (`REDIS_SNAPSHOT_URI`).
- **On the Flex test database:**
  - 48 pass, including the three new tests.
  - Six `TestSnapshotFlex*` suites skip for the same reason.
  - `TestSQLFlexPartitionedAggregateCandidates` fails in its setup. It
    creates a RAM comparison table, and the Flex database refuses its SORTABLE
    fields (`Disk index does not support SORTABLE fields`) before any query
    runs. It passes on the RAM database.

**Under `-race`,** the new tests and the `TestFlexComplete`,
`TestParallelStar`, `TestSQLFlexSnowflake` and
`TestSQLFlexPartitionedAggregate` suites pass on the RAM test database, with
no race reports.

**Full package on the RAM test database** (`go test -count=1 -p 1 ./...`):
- Every package passes except the root package, where one test fails:
  `TestManagedCandidatePagesBoundedAndComplete` (`redundant candidate queries:
  4, maximum 3`).
- It fails the same way on main and is tracked in
  [#753](https://github.com/redis/redis-adbc-driver/issues/753). The root
  package took 529 s.
- Without `-v`, skips weren't counted. Suites that need `REDIS_FLEX_URI` or
  other endpoints skip in this environment.

**Unit-only pass and static checks.** `env -u REDIS_URI go test -count=1 -p 1
./...` passes in all 7 packages with tests. `gofmt -l` is clean, and `go vet
./...` passes.

## SF1 Flex: TPC-H

Method:
- Each library ran each query once with `probe/profile_query.py` (a 900 s
  statement timeout), fully fetched.
- Results were compared with DuckDB through the harness's `equal()`.
- All runs read the same loaded and compacted SF1 managed tables. The
  lineitem index holds 6,001,215 documents.
- **Libraries:**
  - **Parent:** `0ad0117fb52ac08a…`, the build that validated #781. Its driver
    diff from `801e8858` matches main `143e7a12`'s, file for file and line for
    line.
  - **This change:** `9a0b4a6f210ffd43…`, built from this tree on `143e7a12`.
    Its sources were `flex_union_batches.go` `a58983c1…` and
    `snapshot_flex_candidates.go` `17f39a97…`. Only comments in
    `flex_union_batches.go` changed after the build.
- **Order:** the parent ran ligreen and Q9 from 18:29 UTC. This change ran
  all its queries from 18:35. The parent ran the other queries from 18:38.
- **ligreen** is Q9's part ⋈ lineitem join on its own:
  `count(*)` and `sum(l_extendedprice)` over the green parts.

| Query | Parent | This change | Both equal |
|---|---:|---:|---|
| ligreen | 129.1 s | 31.7 s | yes |
| **Q9** | **151.0 s** | **46.6 s** | yes |
| Q8 | 27.8 s | 16.6 s | yes |
| Q2 | 16.4 s | 16.9 s | yes |
| Q16 | 9.2 s | 7.5 s | yes |
| Q17 | 8.2 s | 7.8 s | yes |
| Q20 | 27.9 s | 30.2 s | yes |

- **Q9 and Q8.** Both read lineitem's complete Flex candidates through a part
  key union of over 512 terms:
  - Q9: 10,664 green parts.
  - Q8: about 1,300 `ECONOMY ANODIZED STEEL` parts.

  Both plans are unchanged, and their rows processed match the parent's.
- **Batching changes only Search calls.**
  - ligreen sent 120 more Redis commands than the parent build, out of
    525,577; Q9 sent 117 more and Q8 15 more. Those are the batches' extra
    `FT.INFO` and `FT.SEARCH` calls.
  - The other queries differed by 18 commands or fewer.
- **The other queries** have no qualifying union. They stayed within
  single-run noise.
- **Earlier build.** A build from before the final bracket-matching change
  (`b1daf906b84f3d76…`) ran ligreen in 33.7 s and Q9 in 57.0 s, both equal,
  at 18:28 UTC.
- **Approximate times.** These were single runs on a shared, memory-pressed
  host, so treat the absolute times as approximate.

**Direct union timings.** These were read-only `FT.SEARCH … NOCONTENT LIMIT 0
n` calls on the SF1 lineitem index. The unions used synthetic
`@l_partkey:[k k]` point terms. Sparse keys are every 18th or 19th part, like
Q9's green parts; the 10,664-key union is every 18th.

| Union | Run as | Time |
|---|---|---:|
| 2,000 sparse terms | one query | 7.25 s |
| 4,000 sparse terms | one query | 18.42 s |
| 10,664 sparse terms | one query | 122.21 s |
| 10,664 sparse terms | 42 × 256, serially | 104.81 s |
| 10,664 sparse terms | 42 × 256, 6 at a time | 25.85 s |
| 10,664 sparse terms | 42 × 256, 16 at a time | 27.37 s |
| 10,664 sparse terms | 11 × 1,024, 6 at a time | 33.95 s |

- **Contiguous keys** cost less, but still grow with the term count: 1,000
  terms took 2.21 s and 4,000 terms 9.26 s. One `[1 4000]` range took 0.2 s.
- **Per-term cost grows with the union's size,** so smaller batches cost less
  in total even serially. Past the shard's 6 Search workers, more concurrency
  didn't help.
