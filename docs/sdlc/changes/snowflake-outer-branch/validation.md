# Validation

2026-11-30 (UTC). Base: main `d9d9df0f`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **TPC-DS SF1 Q72 on Software Flex now completes with 100 rows, equal to DuckDB's**: 205.7 s, and 426.7 s in a colder run. In-use Go heap peaked at 364 MB, and stayed under 100 MB while the fact streamed. Main's eager join was OOM-killed at the client's 8 GiB limit.
- **Time:** it still reads every `inventory` row (11.7M from flash), so it is over the 60 s deadline.
- **TPC-DS SF 0.1:** 98 of 99 queries validated, and Q48 failed. Its worker aborted on a race that main's driver also has (below).
  - **Rows read:** only Q72's changed, from 61,980 to 182,730.
  - **Q72:** 2.2× faster in a same-fixture A/B, 1.46 s against 3.30 s and 3.10 s.
  - **Other queries:** those the suite showed slower match main within noise in the A/B.

## Unit and integration tests

The unit tests run without Redis, over in-memory tables, comparing the streamed join with the eager join.

- **`TestSnowflakeOuterBranchLeafMatchesEagerJoin`:** each case runs with the branch streamed as its own snowflake and also joined eagerly:
  - a leaf;
  - Q72's shape: two outer leaves, one deeper in the branch, residuals inside the branch and between the fact and the branch, and `CASE` over the outer columns;
  - an anti-join;
  - a cross-branch residual on the outer member;
  - a later inner join's ON on the outer member and its partner;
  - a composite ON with an outer-side filter.
- **`TestSnowflakeOuterBranchLeafRejectsUnsafeShapes`:**
  - an outer partner;
  - an ON that joins two tables, or the fact and a branch;
  - a preserved-side ON filter;
  - a non-equality ON.
- **`TestSnowflakeDateArithmeticResidual`:** date arithmetic inside a branch (Q72's form), the `-` and literal-first forms, Q72 whole with a LEFT JOIN, and across branches. Each streams.
- **`TestSnowflakeDateGuardFallsBack`:** over a date 2147483646 days after the epoch, a date32 beyond PostgreSQL's DATE range that date arithmetic reaches.
  - Each case falls back before any fact page (`date_arithmetic_range`).
  - Each returns the eager outcome: `date out of range` where the eager join evaluates that date, and the eager rows where it does not (an `OR` decided by its other side, or a date no row joins).
  - A pushed filter that excludes the date keeps the streamed join.
- **`TestSnowflakeDateGuardRefusesFactOperand`.**
- **`TestSnowflakeCrossKeysReduceDimensions`:** Q72's weeks with NULL weeks, TPC-H Q5 (NULL nation keys on both sides), a LEFT JOIN reduced to an inner join, and a branch read sideways. Each checks the sideways filters and dropped rows the plan reports.
- **`TestSnowflakeCrossKeysOnlyBetweenInnerBranches`:** an equality inside one branch, one with the fact, and an inequality.
- **Failures recorded first:**
  - **With main's planner:** all six outer-branch cases were refused (eager plan).
  - **Mutations:** each of the following made a test fail:
    - outer members joined as INNER: wrong rows in every case;
    - conditions on them inside the branch's join: wrong rows for the later inner ON, with the eager branch;
    - date arithmetic refused as before: the four residual cases were refused;
    - no guard check: each fallback case streamed, one with its error raised while preparing;
    - no fact refusal: the fact operand was admitted;
    - the reduction disabled: no row dropped;
    - the reduction inverted: wrong rows, including in a branch's own streamed snowflake;
    - a sideways filter that admits nothing: wrong rows;
    - no sideways reads: the expected sideways filters were missing.
  - **One mutation that passed:** keeping NULL rows in the reduction only drops fewer rows.
- **Unit-only suite:** `cd go && env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` passes.
- **Integration:** `go test -count=1 -p 1 -run 'Snowflake|Star|Join|Cross|Outer|Flex|CTE|Aggregate|Date|Left|Demand|Semi|Exists' .` passes (78 s) through `software-setup.sh --exec`. The fixture was a disposable 3-shard Software RAM database (`adbc-or-ci`) with verified 4x QPF, torn down afterwards.
  - **Its first run failed** `TestSQLSnowflakeJoinsManaged/q5`, which asserted the parallel fact reader for its TPC-H Q5 fixture.
    - Before: about 2,000 order keys, by the fixture's definition, exceeded the 1,000-term key demand, so the fact had no demand and was read whole in parallel.
    - Now: `c_nationkey = s_nationkey` drops the orders of customers outside the ASIA suppliers' nations. The rest fit the demand, so `lineitem` is read through Search for those keys, too few for the broad parallel reader.
  - **The test now asserts** that plan: the streamed join with dimension rows dropped. Q3 and `dims` still assert the parallel fact reader, and every case still compares rows with the eager join.
  - An earlier run with the first part alone also passed (91 s).

## Deployment

The TPC-DS fixture of [#729](https://github.com/redis/redis-adbc-driver/pull/729) through [#745](https://github.com/redis/redis-adbc-driver/pull/745):
- Redis 8.8.0 Flex, 1 shard, 8 GiB RAM tier of 64 GiB, verified 4x QPF, TLS.
- TPC-DS SF1 in `tpcds` and SF 0.1 in `tpcds01`, managed tables.
- A 4-CPU / 8 GiB Linux client in the server's network namespace (macOS Docker Desktop host).

Libraries (`go/build-linux.sh arm64`):
- **with this change:** `43299c86…`;
- **the same tree** with stage recording and a Go heap profile every 10 s: `89e3bbb6…`;
- **its first part only,** the outer leaves and date guards: `3f1ee626…`;
- **without it** (main's driver code, the build of #745): `471e47ca…`.

## TPC-DS SF1 Q72 on Flex

**Main** (`66d37419`, a heap-profiling build, 240 s): it timed out with 1.7 GB of heap in use, rising from 70 MB at 50 s through 826 MB at 150 s. 91% of it was decoded rows under the eager join (`runJoin`, `scanJoinItem`). In the suite, the client was OOM-killed at 8 GiB ([#712](https://github.com/redis/redis-adbc-driver/issues/712)).

**With the change:**
- **Plan:** `catalog_sales` is a branch of the `inventory` fact. It joined as its own streamed snowflake with seven dimensions:
  - item, customer_demographics (384,160 rows), household_demographics, d1 and d3;
  - the outer promotion and catalog_returns.

  It kept 8,700 rows. `d2` was then read sideways through their weeks: 371 rows instead of 73,049. `warehouse` has 5 rows.
- **Runs:**
  - **Colder:** completed in 426.7 s with 100 rows. Client memory, sampled every 10 s, peaked at 848 MiB.
  - **Validation run:** 205.7 s, its 100 rows equal to DuckDB's, by the harness's comparison (`run.equal`) over `tpcds-sf1.duckdb`.
- **Reads:** 12,413,294 rows, matching 2,138,514. The fact's key demand (`d2`'s dates and the branch's items) still matches about 2M `inventory` rows, more than the shared Flex candidate budget. So the join reads every `inventory` row in exact directory ranges (45,879 chunks of 256) and checks the demand on each.
- **Heap:** with heap profiles every 10 s, it completed in 351.1 s.
  - In-use heap rose to 364 MB while the branch read its dimensions, and stayed there until about 150 s.
  - It then stayed between 79 MB and 99 MB while `inventory` streamed.
  - The Go heap was 179 MB at the end.

**The first part only** (outer leaves and date guards, `3f1ee626…`):
- **900 s run:** it streamed and timed out at 900 s, having read 8,492,396 rows. Client memory peaked at 1.25 GiB.
- **240 s heap profile:** in-use heap was 447 MB while the branch read its dimensions, and then 77 MB.

## TPC-DS SF 0.1 on Flex

**The first part only:** 99 of 99 validated. Q72 read 442,608 rows, 7× the eager join's 61,980, because at SF 0.1 `catalog_sales` is the fact and the whole `inventory` branch was read. In a same-fixture A/B, Q72 took 4.79 s and 3.70 s against main's 3.55 s and 3.05 s.

**With the whole change,** `run.py tpcds --reuse-loaded`:
- **98 of 99 validated.** Rows read are unchanged except Q72's (182,730). At SF 0.1, the `inventory` branch is read sideways: 47,700 rows instead of 234,900.
- **Q48 failed** (`worker exited with code -6`). Its worker's stderr, kept by a local copy of the harness, shows `fatal error: concurrent map read and map write` in `evalInList`, under the parallel star join's residual (`starResidualPasses`).
  - Parallel workers evaluate their residual through one shared executor's IN-list cache.
  - Main's driver build fails the same way. Q48 failed once in 14 harness runs with it, and 3 times in 12 with this change. 20 runs through the single-statement probe did not fail.
  - It is fixed separately.
- **A/B against main** (`471e47ca…`), alternating, same fixture:

| Query | main | with | main | with |
|---|---:|---:|---:|---:|
| Q72 | 3.30 s | **1.46 s** | 3.10 s | **1.46 s** |
| Q14 | 4.74 s | 5.00 s | 4.85 s | 4.42 s |
| Q23 | 4.40 s | 4.23 s | 4.47 s | 4.52 s |
| Q64 | 3.46 s | 3.60 s | 3.50 s | 3.38 s |
| Q35 | 1.77 s | 1.47 s | 1.59 s | 1.65 s |
| Q59 | 1.60 s | 1.83 s | 1.67 s | 1.50 s |
| Q38 | 1.13 s | 1.01 s | 1.06 s | 0.92 s |

Rows read were equal for every query but Q72. The suite run followed the SF1 Q72 runs, which had displaced SF 0.1 data from the RAM tier, so the suite's slower medians (Q14 8.01 s, for example) are not the change.

## Not covered

- **The time:** Q72 at SF1 still reads `inventory` whole, as its key demand exceeds the shared Flex candidate budget.
- **Other shapes:** an outer item under another outer item, and other arithmetic, still use the eager join.
- **Other suites:** TPC-H and SSB were not rerun. TPC-H Q5's cross-branch equality is covered by unit tests only.
- **The PostgreSQL differential corpus** was not run locally; see the PR's CI.
- **Review:** human review is pending.
