# Validation

2026-12-04; base main `17573a06`. Commits:
- `c18c31ac`: the linear check;
- `360fd078`: the prefetch, the source of the measured library;
- `cc4acb6c`: a fix to the new SQL test's second case, found against Redis
  Flex. The driver code is the same.

See [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Summary

| Build | Q9 run medians (s) | Median of all timed runs |
|---|---|---:|
| main | 29.84, 29.35 | **29.43** |
| `360fd078` (both changes) | 25.33, 25.14 | **25.27** |

Final round, ABBA order, 18:45–18:52Z. Every run validated (175 rows).
`360fd078` is 4.16 s (14 %) faster. Of that, the linear check saved about
1.7 s and the prefetch about 1.9 s more ([each change](#each-change)).

## Environment

- **Host:** one EC2 m7gd.4xlarge (16 Graviton vCPUs, 61 GiB, Ubuntu 24.04.5,
  Docker 29.1.3).
- **Server:** Redis Software (Redis 8.8.0) in Docker on that host, the arm64
  image of the earlier SF1 Flex runs. The benchmark database is Flex with
  Search on disk: one shard, 64 GiB with 8 GiB of RAM, TLS, RESP3,
  `noeviction`, AOF every second. `bin/qpf-verify` checked active 4x QPF
  (6 Search workers, `mnp`, 32 connections) through the management API
  before and after every round, with no failed checks.
- **Fixture:** TPC-H SF1, loaded 16:44–17:23Z with the OLAP harness as
  managed tables, on a newly created database. lineitem's index compacted
  without help (2 disk GC cycles, about 222,000 disk keys on `l_partkey`);
  no rows were rewritten. The harness's compaction gate passed live before
  every query.
- **Client:** the OLAP harness client image, a Linux client in the server's
  network namespace (no published port), limited to 4 CPUs
  (`cpu.max 400000 100000`).
- **Protocol:** the harness's single-query run. Each run had its own fresh
  folder:
  - setup: `run.py tpch --reuse-loaded --load-only`, which recounts every
    table and records the live gate, without loading;
  - then `--query 9`: one warm-up with execution diagnostics and three timed
    runs, each fully fetched and validated against DuckDB, under the 60 s
    deadline.

  Nothing else ran on the host while timing. Rounds were consecutive on one
  fixture.

Libraries, each built on the host with `make build`:

| Label | Source | SHA-256 |
|---|---|---|
| main | `42ef6b47` (fleet build; same driver as `17573a06`) | `d320e095…6ef63e9` |
| final | `360fd078`, this change | `31a2090d…d8f824` |
| lin | `17573a06` + the linear check (`c18c31ac`'s files) | `45c820ae…500011` |
| pf2 | the prefetch + the linear check, before a comment edit | `a1e7d817…9453ef` |
| pf | the prefetch only | `1d80917b…0c12d9` |
| old681 | `681dcd68`, the last pass's driver | `8951188d…dfb1cb` |

## Results

All times in seconds. "Timed" are the three timed runs of one harness run.
Every run validated: 175 rows, equal to DuckDB.

### Main and this change

Final round, ABBA order, 18:45–18:52Z:

| Run | Build | Warm-up | Timed | Median |
|---|---|---:|---|---:|
| 1 | main | 29.50 | 30.15, 29.84, 29.20 | 29.84 |
| 2 | final | 25.04 | 25.33, 25.32, 26.36 | 25.33 |
| 3 | final | 26.85 | 25.21, 25.14, 25.07 | 25.14 |
| 4 | main | 29.23 | 29.35, 29.50, 29.02 | 29.35 |

### Each change

ABCCBA order, 18:30–18:42Z:

| Run | Build | Warm-up | Timed | Median |
|---|---|---:|---|---:|
| 1 | main | 29.20 | 29.06, 29.14, 29.17 | 29.14 |
| 2 | lin | 29.28 | 27.25, 27.50, 27.56 | 27.50 |
| 3 | pf2 | 24.86 | 25.00, 25.37, 25.11 | 25.11 |
| 4 | pf2 | 25.26 | 25.03, 26.31, 26.17 | 26.17 |
| 5 | lin | 27.70 | 27.49, 27.57, 28.04 | 27.57 |
| 6 | main | 29.24 | 29.14, 29.31, 29.24 | 29.24 |

The prefetch alone, without the linear check, saved less: two ABBA rounds
(17:39–17:47Z and 18:14–18:22Z) gave main 29.60, 29.06, 30.50 and 29.23,
and pf 28.67, 27.85, 28.80 and 28.78 (medians of all 12 timed runs: 29.52
and 28.70). Its own check of the predicate blocked the dimension loop
([below](#where-the-time-went)).

### Allocation, heap and commands

From each run's warm-up diagnostics:
- **Allocated during execute:** 8.53 GB with main, lin and old681; 8.55 GB
  with the prefetch builds.
- **Heap at the end:** 1.8–4.4 GB with every build. It depends on when the
  last GC ran, not on the build.
- **Commands:** 2,853,810–2,853,840; 2,829,429 rows processed.

The harness on the host is main's copy, whose plan-key allowlist drops the new
keys. So prefetch use is shown by the timelines below, where
`prefetched_candidates` is true.

### Where the time went

Single executions under a 600 s deadline, sampling the execution
diagnostics and the client cgroup's CPU every 0.25 s (builds with a
profiling hook; same code otherwise):

| Build | Total | Dimension reads | Then until the fact phase | Fact rows, probes, aggregate |
|---|---:|---|---|---|
| main | 31.78 | 0 – 18.0 | 18.0 – 24.0 | 24.0 – 31.8 |
| prefetch only | 27.48 | 0 – 20.0 | 20.0 – 22.0 | 22.0 – 27.5 |
| both | 24.50 | 0 – 19.0 | none | 19.0 – 24.5 |

- **With main,** the 6 s between the dimension reads and the fact phase used
  1.8 s of client CPU: the quadratic predicate check, on one goroutine,
  and then the union read, which waits on Search.
- **With the prefetch only,** the union ran during the dimension reads, but
  the prefetch's own check stopped the dimension loop for about 2 s, and the
  final check still ran before the fact phase.
- **With both,** the fact phase starts as the last dimension is read.

Checked alone on an Apple M-series laptop, the walked check took 9 ms for a
1,000-key demand, 147 ms for 4,096 keys, 1.03 s for 10,664 and 3.67 s for
20,000. The linear check takes milliseconds for 20,000.

### The last pass's timeout

The last EC2 pass (main `681dcd68`, [records](../../../../benchmarks/olap-release/results/sf1-flex-ec2-681dcd68/README.md)) timed Q9 out at
60 s. It does not reproduce here:
- **Its driver:** ABBA against main, 18:04–18:13Z: main 29.20 and 29.49,
  old681 29.48 and 29.86.
- **Its order:** a Q1–Q9 pass on main, 17:49–18:00Z. Q1, Q3 and Q4 timed out,
  as in the last pass; Q9 then validated at 29.65 (29.44–29.73). The shard's
  CPU (host `/proc`, every 2 s) fell to about 5 % as soon as Q9 ended, so no
  Search work outlived a timed-out statement.

In the last pass, the queries that read lineitem through a key demand were
2–3× slower than here; the others were not:

| Query | Last pass | Here (main) |
|---|---:|---:|
| Q2 | 32.50 | 33.17 |
| Q5 | timed out | 18.89 |
| Q6 | 5.84 | 5.33 |
| Q7 | 18.65 | 9.77 |
| Q8 | 22.16 | 8.34 |
| Q9 | timed out | 29.65 |

The Search work behind Q9's key union also differs between fixtures.

**Probe setup:**
- the same script on both hosts;
- the green parts' 10,037 `l_partkey` ranges, sent the way the driver sends
  them: `FT.SEARCH ... NOCONTENT LIMIT 0 1000000`, 6 batches at a time,
  batch sizes 256, 128, 64 and 32;
- two rounds in ABBA order, with all 319,404 keys returned in every trial.

**Here** (19:04Z, `bin/qpf-verify` before and after):
- 2.5–2.9 s wall and 14.5–17.0 s of summed batch time;
- 256 ranges per batch was the fastest, at 2.53 and 2.60 s.

**Another EC2 Flex fixture** (Redis Software 8.8.0, 4x QPF verified,
compacted indexes; measured by another session): 48.5–51.8 s wall and
279–284 s of summed batch time, about 19× the Search work for the same
query. Smaller batches did not reduce it.

The last pass's lineitem index and this fixture's were both compacted with
2 GC cycles, with similar disk keys and RAM/flash splits. The recorded difference is that the
last pass's host rewrote 20,000 lineitem rows by hand five minutes before
the pass (outside the harness protocol). That host was not available to test
whether the rewrite, or GC work it started, slowed lineitem's Search reads.

### #679

Allocation is unchanged by this change (8.53–8.55 GB). From CPU profiles of
the profiled builds:
- **Client CPU:** 35.4 s over the 26.3 s profile with both changes, an
  average of 134 % of the 4 CPUs (41.4 s with the prefetch only).
- **Memory management:** GC background marking 8.3 s (24 %), `mallocgc`
  6.4 s (18 %, including 1.4 s of GC assists).
- **Maps:** inserts 3.1 s (9 %), lookups 3.4 s (10 %).
- **Expression walks:** 1.6 s (5 %), down from 5.1 s (12 %) before the
  linear check.

The dimension reads, 19 of Q9's 24.5 s, run at 90–125 % of the 4 CPUs: the
workers wait for round trips. A smaller row representation would cut CPU and
heap, but could shorten only the fact phase (5.5 s, about 200 % CPU). It is
not part of this change.

## Tests

- **Unit-only pass:** `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`
  passes in every package (integration tests skip without `REDIS_URI`).
  `gofmt -l` and `go vet ./...`: no output.
- **Harness:** `python3 -m unittest test_diagnostics` (31 tests) passes,
  including a new check that the two plan keys are kept.
- **`TestSnowflakeParallelPredicateMatchesWalkedCheck`** (no Redis): 16,945
  expressions, 3,679 admitted, all with the walked check's answer. With a
  `Binary` taken as constant when either operand is, it fails, and so does
  the existing `TestSnowflakeParallelPredicate`.
- **`TestSnowflakeParallelPredicateIsLinearInALongKeyDemand`** (no Redis):
  a 20,000-key demand is checked in 0.01 s. With the walked check, it took
  3.67 s and the test failed.
- **`TestFactPrefetchReady`, `TestFactPrefetchResultMatchesItsQuery`** (no
  Redis): pass, also with `-race`.
- **Against Redis Flex:**
  - **Test database:** a disposable Flex database on the fixture's cluster:
    1 GiB with 256 MiB of RAM, Search on disk, 4x QPF verified at creation,
    deleted after each run. Tests never ran while timing.
  - **The new tests, with `-race`:** all six pass with `cc4acb6c`,
    including `TestSQLFlexSnowflakeFactPrefetch`. At `360fd078`, that test's
    second case failed: it expected a parallel streaming star join plan.
    With orders' small demand, the serial streamed join reads the fact. Both
    the result and the prefetch's non-use were already correct. `cc4acb6c`
    checks the plan that is produced.
  - **The prefetch disabled** (a test-only switch in `startFactPrefetch`):
    `TestSQLFlexSnowflakeFactPrefetch` fails, because the fact read no
    prefetched candidates.
  - **`-run 'Flex|Star|Snowflake|Join|Semi'`** (`360fd078`): 478 PASS lines
    and 68 skips. Ten tests failed: the new test (above), and nine that fail
    with main's source (`17573a06`) on the same database, with the same
    messages:
    - three `TestACLFlex*` tests, which need an owned single-database
      Software fixture and `REDIS_SOFTWARE_API`/`REDIS_SOFTWARE_CONTAINER`;
      this cluster also holds the TPC-H database;
    - six semi-join tests whose plan-count assertions assume RAM mode. In
      one of them, `TestSemiJoinSiblingsShareOneScan/default` opens a
      non-Flex connection on Flex tables.
  - **`-race`, `-run 'TestSQLFlex(Snowflake|Star|KeyUnion)|TestSQLSnowflake'`:**
    12 tests pass, with no data race reported. The 13th was the new test,
    which then failed only on its plan expectation.

## Limitations

- One host and one fixture. A rewritten fixture like the last pass's was not
  tested.
- Q9 only, except for the Q1–Q8 context run on main.
- The integration tests ran on a small Flex test database on the same
  cluster; RAM-mode suites are left to CI (the changes do not run without
  Flex, apart from the predicate check, which gives the same answers).
- Nine semi-join and ACL tests fail on that Flex test database with main
  and with this change alike (see [Tests](#tests)). They are not fixed here.
