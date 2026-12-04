# Validation

2026-12-04 (UTC); base main `17573a06`. See [intent](intent.md), [spec](spec.md),
[plan](plan.md).

## Environment

- **Host:** one EC2 `m7gd.4xlarge` of the TPC-H SF1 Flex dev fleet (16 vCPUs,
  Graviton3, 61 GiB, NVMe instance store), Ubuntu 24.04, Docker 29.
- **Server:** Redis Software 8.8.0 Flex (bigstore v2, Search on disk) in one
  container: the SF1 benchmark database, one shard, 64 GiB with an 8 GiB RAM
  tier, `noeviction`, TLS, AOF every second, Search disk settings 8% / 2% /
  3 MiB. `bin/qpf-verify` checked active 4x QPF (6 Search workers, `mnp`, 32
  connections) through the management API before and after the timings.
- **Data:** TPC-H SF1 (8,661,245 rows) loaded that day by the fleet's
  harness, as managed tables with `adbc.redis.flex=auto` (Flex mode). The
  harness's compaction gate passed on its first poll before each timed run.
  The fleet's lineitem rewrite (#809) did **not** run on this host.
- **Client:** the harness's client container (4 CPUs, 8 GiB, DuckDB 2.0.1),
  Linux ARM64 in the server's network namespace.
- **Libraries,** each built natively on the host with `make build`:
  - main: `d320e09570d6579d…`, main `42ef6b47`, the fleet's `builds/main`
    (no change under `go/` from there to `17573a06`);
  - this change: `d2702b763ad9c788…` (`v0.0.32-137-g91baba3e`), built from a
    pre-squash commit of this branch on main `17573a06`. The PR's commit
    differs from it only in comments, a test message and documentation. The
    first profiled build (`v0.0.32-136-g93ecebe0`) differed in where the
    diagnostics phase is restored, one counter, and comments.

## Where Q21's time went

**Profile.** Q21 ran once per library through the harness's client with a
900 s statement deadline, fully fetched and compared with DuckDB. The
execution diagnostics were sampled every second.

| Library (UTC 2026-12-04) | Q21 | Phases (s from start) | Rows processed | Redis commands | Allocated |
|---|---:|---|---:|---:|---:|
| main, 17:34 | 299.5 s | joins to 15; shared build 16–299 | 6,978,180 | 6,993,343 | 22.7 GB |
| this change, first build (`v0.0.32-136-g93ecebe0`), 17:40 | 37.1 s | joins to 14; keyed build 15–36 | 1,333,759 | 1,352,057 | 4.7 GB |

- **Both results are equal** to DuckDB's 100 rows.
- **main's build** read all 6,001,215 lineitem rows serially, about 21,000
  rows/s, after the outer join's 976,965.
- **The keyed build** read 356,794 inner rows: exactly the lineitem rows of
  Q21's 72,110 outer order keys (DuckDB's count). Its 282 batches ran on 8
  workers. In CPU samples every 2 s, Search's six worker threads were at
  96–100% from the build's third second to its last, and the shard's main
  thread at 10–37%: Search is the limit.

**Search point terms.** A read-only probe (`FT.SEARCH … NOCONTENT`, the
count and then the fetch of each union, from the same client) timed unions of
random valid `@l_orderkey:[k k]` terms:

| Terms | Count | Fetch | Per term |
|---:|---:|---:|---:|
| 16 | 0.031–0.045 s | 0.019–0.036 s | 2.0–2.8 ms |
| 256 | 0.60 s | 0.53–0.57 s | 2.3–2.4 ms |
| 1,024 | 2.01–2.09 s | 1.96–2.07 s | 2.0 ms |
| 4,096 | 7.70–8.00 s | 7.55–7.74 s | 1.9–2.0 ms |

Six concurrent 1,024-term counts took 2.40 s in all (0.39 ms per term), and
twelve 4.28 s (0.35 ms per term). The probe ran at 17:25Z, after the load but
before the compaction gate first passed (17:33Z). The keyed build itself, after
the gate passed, ran 72,110 terms in about 22 s on 8 workers (0.30 ms per
term), consistent with the concurrent probe.

## SF1 Flex: TPC-H Q21 timings

**Method.** The harness's single-query protocol: the compaction gate
(rechecked; first poll each time), one warm-up and three timed runs under the
60 s statement deadline, each fully fetched and validated against DuckDB.
Each library was prepared once (`run.py --load-only --reuse-loaded`, which
recounts every table and records the gate) and each run used a new output
folder seeded from that preparation, as `bin/run-query` cannot do it alone on
these hosts. Order: main, this change, this change, main, with
`bin/qpf-verify` passing (no failed checks) at 17:45:29 and 17:52:32. Nothing
else ran on the host.

| Run (UTC) | Library | Warm-up | Timed runs | Median | Rows processed |
|---|---|---:|---|---:|---:|
| 17:45:29 | main | timed out at 60.0 s | — | — | 4,618,309 at the deadline |
| 17:46:31 | this change | 36.69 s | 36.89 s, 37.06 s, 38.41 s | **37.06 s** | 1,333,759 |
| 17:49:02 | this change | 38.07 s | 36.55 s, 36.34 s, 36.02 s | **36.34 s** | 1,333,759 |
| 17:51:30 | main | timed out at 60.0 s | — | — | 4,798,533 at the deadline |

- **Every run of this change validated** (status `ok`, 100 rows); main
  timed out in each warm-up (`57014`), so the harness timed none of its runs.
- **main's lineitem read was faster here** than in its profile: about 3.6–3.8M
  build rows in the 45 s after the join (about 80,000 rows/s), against 21,000
  rows/s at 17:34. Even at that rate its build needs about 75 s.
- **Memory.** The warm-ups of this change allocated 4.69 GB, and main's 15.0
  and 15.6 GB in their 60 s.

## Tests

Go tests ran on the same host, as Linux clients in the server container's
network namespace, against two temporary databases created on the same
cluster through the management API for these checks and deleted afterwards:
a Flex database (1 GiB, 256 MiB in RAM, bigstore v2, Search on disk) and a
RAM database (384 MiB). Both had verified active 4x QPF (6 Search workers,
`mnp`, 32 connections), `noeviction` and TLS. No query was timed while tests
ran.

**`TestSemiBuilderMergeLikeOneBuild`** (unit). Random rows, with NULL keys
and NULL residual values, are added to one builder and split among three
that are merged, 100 times for each of EXISTS, EXISTS with `<>`, `<`, `>=`,
`<>` and `>`, and IN. Row counts, groups and distinct keys match; for every
group, every outer value gets the same residual decision and the same
three-valued IN / NOT IN result. **Mutation checks** (temporary edits to
`semiBuilder.merge`, reverted): skipping the residual merge, or the IN value
merge, fails the test.

**`TestSQLFlexKeyedSemiJoins`** (Flex mode, `adbc.redis.flex=true`).
- **Fixture.** An inner table of 12,288 rows (three 4,096-row pages) with
  3,000 keys, NULL keys, NULL residual and predicate values; 1,200 outer
  rows with 400 inner keys, keys without inner rows and NULL keys.
- **Keyed.** On one input of a self-join of the outer table (Q21's shape),
  for EXISTS + NOT EXISTS (both orders), IN and NOT IN, the count matches a
  Go evaluation in three-valued logic; the keyed bodies are 2, 2, 1 and 1;
  the inner rows read (row HMGET/HGETALL calls on the table's prefixes) are
  exactly those of the outer keys (182), once for both siblings; and every
  state is probed rather than built whole.
- **Whole build kept** for the same conditions over a scan's pages and when
  every inner key is an outer key: no keyed body, 12,288 rows read.
- **Through the connection,** with its worker budget (about 470 keys, two
  batches): the counts match and the keyed bodies are 2 and 1.
- **Failing first.** With the `scanMem` hook removed, on the Flex database,
  the test fails: no keyed bodies, 12,288 inner rows read instead of 182, and
  states built whole. Its counts already matched.

**Related suites on the Flex database:** `TestSQLFlexKeyedSemiJoins`,
`TestSemiBuilderMergeLikeOneBuild`, `TestSQLFlexSemiJoinBuildsInnerOnce`,
`TestSemiResidualKeptRowsDecideLikeAllRows` and the `flex` subtests of
`TestSemiJoinSiblingsShareOneScan` and `TestVisitSelectRowsStreamsPlainScans`
pass. Their `default` subtests fail there at setup ("plain-index tables
require adbc.redis.flex=true"), with base main's code as well: the known
Flex-database limit, as in the [shared scan](../tpch-q21-shared-semi-scan/validation.md)
record. They pass on the RAM database.

**On the RAM database under `-race`,** 25 top-level tests pass with no skips
and no race reports:
- semi-join: the two new tests, `TestSQLSemiJoins`, `TestSQLSemiJoinResiduals`,
  `TestSQLSemiJoinWholeBuildByCost`, `TestSQLSemiJoinParallelProbes`,
  `TestSQLSemiJoinJoinedBodies`, `TestSQLFlexSemiJoinBuildsInnerOnce`,
  `TestSemiResidualKeptRowsDecideLikeAllRows`,
  `TestSemiJoinSiblingsShareOneScan` and `TestVisitSelectRowsStreamsPlainScans`
  (both subtests each);
- subquery: `TestSQLSubqueries`, `TestSQLSubqueryDML`,
  `TestSQLSubqueryOuterOnlyCondition`, `TestSQLScalarSubqueryRows`, the five
  `TestSQLGroupedSubquery*` tests, `TestSQLInSubqueryHashSet`,
  `TestSQLDistinctOnInCorrelatedSubquery`, `TestSQLEmptySetOpsAndSubqueries`
  and `TestSQLAliasScopeSubqueryPaths`;
- `TestSQLScalarProbeMatchesPerRowRuns`.

**Full package on the RAM database** (`go test -count=1 -p 1 ./...`, 30 min
timeout): the four other packages with tests pass; the root package took
555 s and 30 tests failed. Each failure was rerun with this branch and with
base main `17573a06` on the same database:
- **10 retained-partition and storage tests** failed only for want of the
  retained-control declaration (`REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed`),
  which `make test-software` passes after verifying the policy. After
  `noeviction` and 4x QPF were verified through the management API, they
  pass.
- **20 ACL and permission tests** fail with both this branch and base main:
  they manage users through the management API and need an owned,
  single-database Software fixture (the proxy refuses `ACL SETUSER`). This
  shared cluster can't provide one; CI's fixtures cover them.

**Unit-only pass and static checks** (macOS, this commit's tree): `env -u
REDIS_URI go test -count=1 -p 1 ./...` passes in all packages with tests.
`gofmt -l` is clean and `go vet ./...` passes.

## Limitations

- **One host and one data load,** single sets of runs; the order and the
  repeat agree, but treat absolute times as approximate. The outer join's
  14–15 s is unchanged and is now most of the remaining time with the keyed
  build's 22 s.
- **The cost model** uses this host's Search point-term cost (2.1 ms per term,
  six Search workers) and a row cost (16 µs) inside the range main's whole
  builds showed (12–47 µs). Other deployments may differ; Q21's ratio of keys
  to inner rows (0.012) is well below the model's switch (0.046 with six or
  more workers).
- **Search's per-term cost bounds this approach.** On this Flex v2
  database with Search on disk, a numeric point term costs about 2 ms to
  evaluate, with no gain on an immediate repeat, as the
  [Flex union cost](../flex-search-union-cost/validation.md) record found for
  `l_partkey` (RAM: about 45 µs). Six Search workers then cap a keyed build
  at about 3,000 keys a second.
