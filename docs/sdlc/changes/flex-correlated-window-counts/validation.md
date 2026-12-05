# Validation

2026-12-05; branch from main `44424e9d`. See [intent](intent.md),
[spec](spec.md), [plan](plan.md).

**Result.**
- **[#833](https://github.com/redis/redis-adbc-driver/pull/833) (merge
  `b0c48b09`) made TPC-H SF1 Q2 5 s slower on Flex.** It is the first main
  merge after `ad721b72` whose Q2 sends 5,470 more commands, spends 25 more
  worker-seconds in Redis round trips and reports `flex_window_counts`
  2,764. That held on two hosts, one with the rewritten `lineitem` index and
  one with a clean load. The merges after it (#834, #836, #837, #838) change
  nothing more.
- **Cause.** #833's join-reader windows run in every correlated run of Q2's
  subquery: 460 runs × 6 counted windows, plus the outer `part` read's 4.
- **Fix.** Correlated runs skip them. With the harness's single-query
  protocol in ABBA order, Q2's median went from 46.23 / 46.20 s on main
  `44424e9d` to 41.06 / 41.19 s on the rewritten-index host, and from
  37.25 / 37.26 s to 32.61 / 32.35 s on the clean-load host. That is where
  `ad721b72` was. Every run validated against DuckDB, with the same plan and
  rows.
- **TPC-DS SF1 Q32 and Q92**, measured after the merge, had the same cost on
  a smaller scale: 6 window counts in each of their 2 and 11 correlated runs.
  The fix removes them. Q32's median went from 0.146–0.147 s to
  0.108–0.109 s and Q92's from 0.629–0.679 s to 0.439–0.454 s, on a
  four-table load outside the harness ([below](#tpc-ds-q32-and-q92-after-the-merge)).

## Bisect: Q2's execution diagnostics per main merge

One build per first-parent main merge from `ad721b72` to `5984f285`, built on
each host with `make build` and the version linker flag. The libraries'
SHA-256 were the same on both hosts, and those of `ad721b72` and `5984f285`
match the ones #835's record measured.

Each build ran Q2 twice in a fresh client container, on one connection: a
warm-up, then one more run. The probe recorded the driver's whole execution
diagnostics sidecar (`adbc.redis.execution_diagnostics_file`), which keeps
`flex_window_counts` (the harness's copy, from main `42ef6b47`, does not), and
the database's `INFO commandstats` before and after each run. Every run
validated against DuckDB in order. Builds ran in merge order, one host at a
time, and active 4x QPF was verified before and after each pass.

Each cell is run 1 / run 2: seconds; Redis commands; worker-seconds of Redis
round trips. `flex_window_counts` is the same in both runs.

| Merge | Build | tpch-q5 host (rewritten `lineitem`) | tpch-q9 host (clean load) | Windows |
|---|---|---|---|---|
| `ad721b72` (base) | `915c63a6…` | 41.09 / 40.98 s; 959,052 / 958,961; 38.8 / 38.4 | 32.09 / 32.03 s; 959,052 / 958,964; 29.9 / 29.6 | – |
| `97828fa7` (#832) | `9600be0e…` | 41.15 / 41.20 s; 959,052 / 958,964; 38.8 / 38.6 | 32.16 / 32.05 s; 959,052 / 958,964; 29.9 / 29.6 | – |
| **`b0c48b09` (#833)** | `41b805c0…` | **46.32 / 46.17 s; 964,529 / 964,415; 63.8 / 63.5** | **37.20 / 37.36 s; 964,519 / 964,440; 54.6 / 54.7** | **2,764** |
| `ffb6f1e2` (#834) | `1b44f3a7…` | 46.31 / 46.34 s; 964,511 / 964,433; 63.7 / 63.8 | 37.26 / 37.30 s; 964,516 / 964,440; 54.7 / 54.6 | 2,764 |
| `1887cb83` (#836) | `ad910b9d…` | 46.27 / 46.22 s; 964,526 / 964,439; 63.8 / 63.6 | 37.23 / 37.32 s; 964,530 / 964,438; 55.0 / 54.8 | 2,764 |
| `5984f285` (#838) | `66a0a17f…` | 46.15 / 46.16 s; 964,518 / 964,429; 63.7 / 63.5 | 37.28 / 37.26 s; 964,538 / 964,412; 54.8 / 54.5 | 2,764 |

- #827 (`cab5b315`, before `97828fa7`) changes only tests and records, and
  #837 (`240be678`, between `1887cb83` and `5984f285`) only records, so
  neither has its own build here.
- **Plan and rows are unchanged throughout:** `streaming_snowflake_join`, one
  1,987-row dimension, 925,162 rows processed and 922,002 matched.
- **The extra commands are FT.SEARCH calls.** In the database's command
  statistics, FT.SEARCH rose from 5,851–6,154 per run to 10,686–11,363, while
  FT.INFO stayed at 8,061–8,587. Both include the cluster's own calls (FT.INFO
  above all), so only their difference is read here.
- **Timing:** 5.1–5.2 s more on both hosts. Q2 is about 9 s faster on the
  clean-load host with every build; that difference was not investigated.

## Cause

- **Correlated runs.** Q2's `ps_supplycost = (SELECT min(ps_supplycost) …
  WHERE p_partkey = ps_partkey …)` is a streamed join run once for each
  distinct outer part (`subqueryRows`). In DuckDB's reference data, 747 parts
  pass the part filter, and 460 of them have a EUROPE supplier, so 460 runs
  reach the subquery.
- **Each run's reader counts windows.** The run's `partsupp` filter is the
  part's key, `@ps_partkey:[p p]`. Its 1,987-supplier demand is over a
  correlated run's 1,000-key limit (`demandTermLimit`), so the filter has no
  union, and `flexWindowUnion` lets it be windowed. `partsupp`'s 800,000 row
  IDs span 13 windows of 65,536. The first wave of 6 counts about 4 rows in
  all, so the set "may fit" and the fetch follows: 6 counted windows per run.
  Counts that were already sent when the wave stopped finish too, but are not
  counted.
- **Arithmetic.** 460 × 6 + 4 = 2,764 `flex_window_counts`, the 4 being the
  outer `part` read's windows (200,000 row IDs). The 5,472 more commands are
  about 11.9 per run: the row sequence, the 6 counted windows and about 5 more
  in flight. They cost about 4.6 ms of round trip each (25 worker-seconds in
  all) and add about 11 ms to each run's wall time: 5.1 s in all.

## Q2 with the fix: harness protocol, ABBA

Main `44424e9d` (`v0.0.32-229-g44424e9d`, library `909e72d2…`) against the fix
(`08053ad4`, `v0.0.32-231-g08053ad4`, library `af89c896…`), both built on each
host. Later commits change only comments and records. The harness's
single-query protocol (`run.py --query 2 --reuse-loaded`)
ran in a fresh folder each time, after a `--load-only` prep per build: the
compaction gate, then a warm-up and three timed runs, each fully fetched and
validated against DuckDB. Redis commands and round trips are the warm-up's
diagnostics.

| Host | Run | Build | Warm-up | Timed runs | Median | Commands | Round trips (worker-s) |
|---|---|---|---|---|---|---|---|
| tpch-q5 (rewritten `lineitem`) | 1 | main | 46.27 s | 46.12 / 46.23 / 46.29 s | 46.23 s | 964,517 | 63.9 |
| | 2 | fix | 41.08 s | 41.04 / 41.06 / 41.11 s | **41.06 s** | 959,062 | 38.6 |
| | 3 | fix | 41.22 s | 41.19 / 41.05 / 41.20 s | **41.19 s** | 959,059 | 38.8 |
| | 4 | main | 46.25 s | 46.32 / 46.19 / 46.20 s | 46.20 s | 964,536 | 63.8 |
| tpch-q9 (clean load) | 1 | main | 37.24 s | 37.25 / 37.26 / 37.16 s | 37.25 s | 964,531 | 54.6 |
| | 2 | fix | 32.48 s | 32.65 / 32.52 / 32.61 s | **32.61 s** | 959,065 | 30.1 |
| | 3 | fix | 32.18 s | 32.41 / 32.35 / 32.14 s | **32.35 s** | 959,065 | 29.8 |
| | 4 | main | 37.32 s | 37.25 / 37.26 / 37.27 s | 37.26 s | 964,527 | 54.7 |

- **Q2 is 5.0–5.2 s faster with the fix on tpch-q5 and 4.6–4.9 s on
  tpch-q9,** with 5,455–5,477 fewer commands and 24.5–25.3 fewer
  worker-seconds of round trips. All 16
  runs validated, and every warm-up's plan was `streaming_snowflake_join`,
  with 925,162 rows processed.
- **Back to `ad721b72`.** The fix sends 7–16 commands more than `ad721b72`
  (959,052), mostly the outer `part` read's row sequence and 4 windows. On tpch-q5,
  #835's harness runs of `ad721b72` had medians of 41.88 / 41.48 s, and this
  record's probe 41.09 / 40.98 s.
- **QPF.** Active 4x QPF (6 Search workers, `mnp`, 32 connections) was
  verified through the management API before and after each series: tpch-q5
  at 02:43:21Z and 02:55:08Z, tpch-q9 at 02:44:45Z and 02:54:10Z.

## Other correlated TPC-H queries

The same probe (one run per build, in ABBA order) ran Q2, Q17 and Q20 with
main `44424e9d` and the fix on a third fleet host (tpch-load), for Redis
commands and window counts only: that host's indexes had #809's GC
experiments, so its timings are not compared.

| Query | main: commands; `flex_window_counts` | fix: commands; `flex_window_counts` |
|---|---|---|
| Q2 | 964,516–964,524; 2,764 | 959,068; 4 |
| Q17 | 12,742–12,745; 4 | 12,745–12,748; 4 |
| Q20 | 1,014,368–1,014,374; 0 | 1,014,371; 0 |

- All 12 runs validated. Q17's correlated `avg(l_quantity)` and Q20's
  correlated `sum(l_quantity)` count no windows per run with either build
  (Q17's 4 are counted once), so the fix leaves them as they were. Of the
  three, only Q2's correlated runs count windows.
- Q2's times there: 38.6–38.7 s on main, 33.4–33.5 s with the fix.

## TPC-DS Q32 and Q92 (after the merge)

Measured on 2026-12-05 after #846 merged, with the same builds on the
tpch-load host: main `44424e9d` (`v0.0.32-229`, library SHA-256 `909e72d2…`)
and the fix `08053ad4` (`v0.0.32-231`, `af89c896…`). Since `08053ad4`, only
comments have changed in `go/`, so the fix build runs the merged code.

Each query keeps a sale only if its discount exceeds 1.3 times its item's
average, a correlated subquery over a two-table join (`catalog_sales` or
`web_sales` with `date_dim`). In DuckDB on the same data, Q32's outer
join (`i_manufact_id = 977`) has 12 rows over 2 items. Q92's
(`i_manufact_id = 350`) has 29 rows over 11 items.

Each cell is the median of 10 timed runs after one warm-up, and each column
is a fresh client process, in ABBA order:

| Query | main | fix | fix | main |
|---|---|---|---|---|
| Q32 | 0.147 s | **0.108 s** | **0.109 s** | 0.146 s |
| Q92 | 0.629 s | **0.439 s** | **0.454 s** | 0.679 s |

- **Windows.** With main, every Q32 run counts 12 windows and every Q92 run
  66: 6 in each of 2 and 11 correlated runs. With the fix they count none.
  `flex_window_refusals` is 0 with both builds.
- **Redis work per timed run.**
  - Q32: commands 527 → 497–501; worker-seconds of Redis round trips
    0.28–0.29 → 0.10.
  - Q92: commands 1,914 → 1,771; worker-seconds 1.25–1.32 → 0.41–0.43.

  Each correlated run sends about 13–15 fewer commands.
- **Results.** All 88 runs returned DuckDB's result within the harness's
  tolerance: 28038.14 for Q32, 39529.71 for Q92.
- **Size of the effect.** With so few correlated runs, the cost was 0.04 s
  for Q32 and about 0.2 s for Q92. Q2's was 5 s, over 460 runs.

**The protocol and data differ from the harness's:**
- **Why not the harness.** The fleet's databases hold TPC-H SF1. The harness
  loads all of TPC-DS into the default schema, and TPC-H's `customer` would
  clash. A full TPC-DS load would also not finish before the fleet's
  teardown.
- **Data.** TPC-DS SF1 was generated with DuckDB 2.0.1 (`dsdgen(sf=1)`). Only
  the four tables the queries read were loaded: `item` (18,000 rows),
  `date_dim` (73,049), `web_sales` (719,384) and `catalog_sales` (1,441,548).
  - They went into schema `tpcds` of tpch-load's database, beside its TPC-H
    SF1, as managed tables with main `44424e9d`.
  - The load used the harness's ingest: `adbc_ingest` mode `create`,
    4,096-row Arrow batches, the profile's options.
- **Queries.** DuckDB's `tpcds_queries()` text, with the table names
  schema-qualified.
- **Probe.** Each build ran in its own client process: one warm-up and 10
  timed runs on one connection, with a 60 s statement deadline.
  - Every run was fully fetched and validated against DuckDB on the same
    data, with the harness's tolerance.
  - The driver's whole diagnostics sidecar was recorded for every run.
  - The database's INFO commandstats was sampled too. At these durations its
    deltas lag, so they are not used.
- **Indexes,** read with the harness gate's rule at 03:30:51Z, 03:31:00Z and
  03:31:28Z, unchanged across the runs:
  - `web_sales` and `catalog_sales` compacted after their first disk GC
    cycle;
  - `item` and `date_dim` uncompacted after theirs (#809).

  No rewrite was applied to these tables.
- **Host.** tpch-load, with the profile under [Deployment](#deployment). Its
  TPC-H indexes had #809's GC experiments, but the four TPC-DS tables were
  loaded fresh.
  - Active 4x QPF was verified through the management API before the load
    (03:14:47Z) and before and after each query's series (03:30:51Z,
    03:31:00Z, 03:31:28Z), with no failed check.
  - Nothing else ran on the host during the timings.

## Tests

- **Fail-first.** `TestSQLFlexCorrelatedJoinKeepsDemandLimit`, extended
  ([spec](spec.md#tests)), was run on a tree with the new test and main's
  `go/join_star_candidates.go` and `go/join_fact_prefetch.go`. It fails:
  "326 row-ID window counts for 30 correlated runs", about 11 per run, as at
  SF1. With the fix it passes (4.9 s).
- **Flex SQL integration suite** at the fix (`08053ad4`):
  `go test -count=1 -p 1 -timeout 30m -v -run 'TestSQLFlex|TestFlex' .`
  passes: 89 tests in 188.7 s, 0 failures. 14 tests skip, the same as in
  [#835's runs](../flex-union-batch-size/validation.md#after-merging-main-again),
  because they need fixtures this run did not set:
  - a disposable snapshot database (`REDIS_SNAPSHOT_URI`, a RAM one for
    `TestFlexAutoDetectOnRAM`): 9 tests;
  - caller-owned restart or failover containers: 2;
  - `REDIS_FLEX_BENCH_DIR`, `REDIS_FLEX_COLD_PROFILE_DIR` or
    `REDIS_FLEX_EXPECT_SEARCH_CAP`: 1 each.
- **Fixture for both runs:** a separate, newly created test database
  (`adbc-flex-it`) on a third fleet host's cluster (tpch-q4q18), never a
  benchmark database. Redis Software 8.8.0, Flex v2 with Search on disk
  (bigstore v2, `search_on_bigstore`), 1 shard, 1 GiB with 256 MiB in RAM,
  `noeviction`, TLS, active 4x QPF set and verified through the management API
  before the tests (02:43:47Z). Tests ran from a Linux container in the
  server's network namespace. It was deleted at 02:49:35Z. No timing ran on
  that host.
- **Unit-only suite** on macOS: `cd go && env -u REDIS_URI -u REDIS_FLEX_URI
  -u REDIS_SNAPSHOT_URI go test -count=1 -p 1 ./...` passes; `gofmt -l` and
  `go vet ./...` report nothing.

## Deployment

The EC2 TPC-H SF1 Flex fleet's hosts, one database each, all with the same
profile:
- **Server:** Redis Software 8.8.0 Flex (bigstore v2, Search on disk), one
  database holding only TPC-H SF1. 1 shard, 64 GiB with an 8 GiB RAM tier,
  `noeviction`, TLS, AOF every second, Search disk settings 8% / 2% / 3 MiB.
  Active 4x QPF verified through the management API (6 Search workers, `mnp`,
  32 connections) before and after every series.
- **Host:** EC2 `m7gd.4xlarge` (16 vCPUs, Graviton3), Ubuntu 24.04, Docker 29.
- **Client:** a 4-CPU / 8 GiB Linux container in the server's network
  namespace (Linux host, no published port; TLS to localhost), DuckDB 2.0.1,
  60 s statement deadline. `adbc.redis.flex` at `auto` (Flex mode), Flex
  default workers, managed tables.
- **Data:** TPC-H SF1 (8,661,245 rows), loaded by the fleet's coordinator with
  the harness at main `42ef6b47` (no TAG key mirrors).
  - **tpch-q5 host:** `lineitem`'s index had the operator-approved 20,000-row
    rewrite of #809 (one field, `l_orderkey`, rewritten with its own bytes) at
    2026-12-04 17:24Z, after its first disk GC cycle compacted nothing; see
    [ec2-flex-suites](../ec2-flex-suites/validation.md#rewrite-before-pass-3).
  - **tpch-q9 host:** no rewrite; `lineitem` compacted on its own.
- **Nothing else ran on a host during its timings.** The integration tests
  ran on a third host (tpch-q4q18), and the Q17 / Q20 probe on a fourth
  (tpch-load), whose indexes pass the compaction gate but had #809's GC
  experiments.
- **Records** are on the hosts until the fleet is torn down, and in this
  checkout's git-ignored `go/build/q2-window-regression/`.

## Not covered

- **SSB and the rest of TPC-DS** were not run. Only TPC-DS Q32 and Q92 were
  measured, after the merge, on a four-table load outside the harness
  ([above](#tpc-ds-q32-and-q92-after-the-merge)).
- **TAG key mirror loads** (#834) were not timed with the fix. The
  coordinating session's full TPC-H pass at main `240be678`, on a fresh load
  with TAG key mirrors and no rewrite (tpch-q21 host), shows the same cost:
  Q2's warm-up reported 2,764 window counts and 964,453 commands, with a
  38.8 s median. Its correlated filter is a single key equality, not a key
  demand union, so the fix skips its windows there too.
- **The partitioned aggregate's windows** in a correlated run did not show in
  Q17 or Q20, and are unchanged.
- **The wave itself:** when a wave stops, its in-flight counts (about 5 for
  Q2's runs) still finish. Uncorrelated readers still pay that once per read.
