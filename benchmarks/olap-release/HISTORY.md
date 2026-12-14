# Performance benchmark history

Earlier README summaries and comparisons retain their actual source revisions, server settings and validation limits. Find the latest completed results in the [project README](../../README.md#performance-benchmarks). Full studies and raw public evidence remain in their original result directories.

## Main including #906: comparison with previous main (2026-12-08)

Against the previous saved merged-main run (`4b924c4d`):

| Suite | Previous main Redis | Main with #906 Redis | Time change | Previous/current |
|---|---:|---:|---:|---:|
| SSB | 2.077727 | 2.028798 | -2.35% | 1.02x |
| TPC-H | 24.554602 | 23.877884 | -2.76% | 1.03x |
| TPC-DS | 80.090052 | 78.220707 | -2.33% | 1.02x |

Negative means faster. This is a fresh-host historical comparison of the merged changes together; it does not isolate each issue's contribution or establish statistical significance. The previous run already included #677, #679 and #899. See [complete results, per-query comparison, validation and replay scripts](results/main906-sf01-ec2-2026-12-08/README.md).

## Merged #677, #679 and #899 (2026-12-08)

Reran **SSB, TPC-H and TPC-DS at SF 0.1** from merged main `4b924c4d` on three dedicated EC2 m7g.2xlarge hosts using **Redis Software RAM with verified active 4x QPF**. All 134 queries passed full fetched-result validation on four products: **2,144 outputs**. Fresh RAM indexes have live-verified integer-key TAG mirrors. Seconds are sums of per-query native medians including full fetch.

| Suite | Queries | DuckDB | Redis | PostgreSQL | ClickHouse |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13 | 0.0727 | 2.0777 | 0.2844 | 0.2478 |
| TPC-H, SF 0.1 | 22 | 0.2169 | 24.5546 | 1.2553 | 0.6771 |
| TPC-DS, SF 0.1 | 99 | 1.0833 | 80.0901 | 35.3169 | 4.1160 |

Against the previous saved #899 run:

| Suite | Saved #899 Redis | Merged main Redis | Time change | Previous/current |
|---|---:|---:|---:|---:|
| SSB | 4.102873 | 2.077727 | -49.36% | 1.97x |
| TPC-H | 28.307571 | 24.554602 | -13.26% | 1.15x |
| TPC-DS | 91.231810 | 80.090052 | -12.21% | 1.14x |

Negative means faster. This is a fresh-host historical comparison of the merged changes together; it does not isolate each issue's contribution or establish statistical significance. The previous run already included #899. See [complete merged-main results, validation and replay scripts](results/merged-main-sf01-ec2-2026-12-08/README.md).

## Exact decimal expression scratch (#899, 2026-12-08)

All three **SF 0.1** suites completed on dedicated EC2 m7g.2xlarge hosts using **Redis Software RAM with verified active 4x QPF** and canonical go-redis. All 134 queries passed complete fetched-result validation on four products: **4,288 outputs** across fresh baseline/changed passes. Seconds are sums of per-query medians including full fetch.

| Suite | Queries | DuckDB | Redis | PostgreSQL | ClickHouse |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13 | 0.0744 | 4.1029 | 0.2756 | 0.2482 |
| TPC-H, SF 0.1 | 22 | 0.2043 | 28.3076 | 1.1452 | 0.5996 |
| TPC-DS, SF 0.1 | 99 | 1.0787 | 91.2318 | 35.2351 | 3.9991 |

Fresh same-host Redis comparison:

| Suite | Fresh baseline seconds | Changed seconds | Time change |
|---|---:|---:|---:|
| SSB | 4.109028 | 4.102873 | -0.15% |
| TPC-H | 28.595371 | 28.307571 | -1.01% |
| TPC-DS | 91.273244 | 91.231810 | -0.05% |

The balanced TPC-H Q1 native control measured **5.04% lower full-fetch latency**; separate profiles measured **36.86% fewer allocated bytes** and **44.98% fewer allocations**. Other selected controls and memory results vary; allocation savings do not imply the same query speedup or a universal peak-memory reduction. #679 join work is unchanged. See the [complete #899 study](results/issue899-sf01-ec2-2026-12-08/README.md) for all per-query results, previous-run comparisons, controls, limitations and replay scripts.

## Managed aggregate inputs (#898, 2026-12-08)

All three suites completed at **SF 0.1** on three EC2 m7g.2xlarge hosts using **Redis Software RAM with verified active 4x QPF** and canonical go-redis. All 134 queries passed complete fetched-result validation on all four products: **4,288 validated outputs** across baseline and changed passes. Seconds are sums of per-query medians including full fetch.

| Suite, SF 0.1 | Queries | DuckDB | Redis | PostgreSQL | ClickHouse |
|---|---:|---:|---:|---:|---:|
| SSB | 13 | 0.0729 | 4.1034 | 0.2734 | 0.2420 |
| TPC-H | 22 | 0.2034 | 28.1702 | 1.1258 | 0.5817 |
| TPC-DS | 99 | 1.0880 | 91.9024 | 35.2804 | 4.0397 |

Against the fresh same-host baseline, Redis suite times changed **+0.21% SSB, -0.94% TPC-H and -0.003% TPC-DS**. Broader suite latency is effectively unchanged. A balanced native TPC-H Q1 control measured **3.71% lower latency**; separate profiles measured **24.73% fewer allocated bytes**. Peak-memory results were mixed and instrumented PING p99 worsened; these are targeted allocation gains, with no broad latency or peak-memory claim. #679 join work was left unchanged.

See the [complete #898 study](results/issue898-sf01-ec2-2026-12-08/README.md) for per-query results, historical comparison, validation, limitations, cleanup and reproducible scripts.

## Previous canonical dependency run

On **2026-12-08**, **SSB, TPC-H and TPC-DS at SF 0.1** completed on three
EC2 m7g.2xlarge hosts using merged driver `dd3fbd25` and canonical go-redis
`v9.24.2-0.20261208160805-fb01e370b508`, with **no replacement**. Redis used
**Software 8.8 RAM with verified active 4x QPF**, managed snapshots, four workers
and authenticated TLS/RESP3; HASH batching stayed disabled.

All **134 queries passed on all four products** with one warm-up and three timed
complete fetches: **2,144 validated outputs**, zero failed query records.
Values below are sums of per-query medians in seconds, including full fetch.

| Benchmark | Queries per engine | DuckDB | Redis ADBC | PostgreSQL ADBC | ClickHouse Arrow |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13/13 | 0.0704 | 4.0976 | 0.2812 | 0.2429 |
| TPC-H, SF 0.1 | 22/22 | 0.2040 | 28.5550 | 1.1520 | 0.6266 |
| TPC-DS, SF 0.1 | 99/99 | 1.0996 | 92.0636 | 35.2609 | 4.2496 |

Versus the previous #888 candidate run, Redis time changed **-0.16% (SSB),
-0.38% (TPC-H), and +0.99% (TPC-DS)**: essentially flat, with no material
improvement established. All 134 queries have a matching complete DuckDB
reference result artifact across runs. Fresh hosts, three timed samples and
other intervening merged driver/upstream changes prevent attributing these
small differences to the canonical dependency alone.

See the [canonical run and comparison](results/canonical-sf01-ec2-2026-12-08/README.md)
for all product/query timings, validation limits, compiled dependency proofs,
source/environment differences, replay scripts and verified cleanup. No SF 1 or
SF 10 suites were run. All three owned instances and their root volumes were
removed, along with the task-owned security group.

## Earlier #887 study

On **2026-12-08 UTC**, **SSB (Star Schema Benchmark), TPC-H, and TPC-DS**
completed at **SF 0.1** on dedicated EC2 m7g.2xlarge hosts. Redis used
**Software 8.8 RAM with verified active 4× QPF**, managed snapshot tables,
TLS/RESP3 and driver source `cdef5bd8` for [#887](https://github.com/redis/redis-adbc-driver/issues/887).
HASH batching remains disabled. Comparators were DuckDB 2.0.1, PostgreSQL 18.7
through ADBC, and ClickHouse 26.11.13.2 via Arrow.

All **134 queries passed on every engine**, with one warm-up and three timed
complete fetches: **2,144 validated outputs** per pass, **4,288** across baseline
and changed. Values are **sums of per-query medians in seconds**, including
result consumption.

| Benchmark | Queries validated per engine | DuckDB | Redis ADBC | PostgreSQL ADBC | ClickHouse Arrow |
|---|---:|---:|---:|---:|---:|
| SSB, SF 0.1 | 13/13 | 0.0716 | 4.1025 | 0.2705 | 0.2447 |
| TPC-H, SF 0.1 | 22/22 | 0.1972 | 29.4322 | 1.1092 | 0.5813 |
| TPC-DS, SF 0.1 | 99/99 | 1.0867 | 98.3929 | 35.2004 | 4.1143 |

Combiner-local group-value storage reuse reduced repeated TPC-H Q1 profile
allocation from **1.853 GB to 1.569 GB**, about **15.35% fewer bytes**, with the
same 591,973 commands. Redis timing sums fell from **4.1116 to 4.1025 seconds**
(SSB), **30.3288 to 29.4322** (TPC-H), and **99.3473 to 98.3929** (TPC-DS).
Other products' timings also moved. These baseline-first passes with three timed
samples do not isolate every timing change or establish statistical significance,
a universal speedup or lower peak memory. Every query regression is retained in
the [full study](results/issue887-sf01-ec2-2026-12-07/README.md).
Its 24 Go attribution-profile executions are separate from native timings;
24 supplemental fresh-process memory controls also passed exact typed-result
checks. Their mixed memory results are recorded in the study.

These are informal comparisons, not official TPC scores or suite wall times.
Embedded DuckDB and the other products have different transport/resource
profiles. Multiset validation preserves duplicates/NULLs with relative numeric
tolerance 1e-7 and absolute 1e-6; it does not assert ordering or exact Arrow types.
No SF 1 or SF 10 suites were run for this comparison.

See [#887 per-query timings](results/issue887-sf01-ec2-2026-12-07/changed/RESULTS.md),
[saved EC2 scripts](ec2/README.md), and
[Redis/go-redis capability opportunities](../../docs/redis-feature-opportunities.md).
The [raw RESP study](results/managed-raw-sf01-ec2-2026-12-07/README.md),
[#871 study](results/issue871-sf01-ec2-2026-12-07/README.md),
[#870 study](results/issue870-sf01-ec2-2026-12-07/README.md),
[original comparison](results/sf01-ec2-four-databases-2026-12-07/README.md)
and [earlier incomplete SF1 report](../../PERFORMANCE.md) retain their actual historical
builds, server settings and coverage.

## Experimental #888 upstream candidate

A separate [#888 study](results/issue888-sf01-ec2-2026-12-07/README.md)
reran all three **SF 0.1** suites on EC2 using **Redis Software RAM with verified
active 4× QPF**, DuckDB, PostgreSQL ADBC and ClickHouse Arrow. All 134 queries
passed on every product in three distinct phases: **6,432 fully validated
outputs**. The primary comparison isolates the streaming patch from a released
go-redis v9.24.1-only control; the older v9.24.0 pass stays separate.

| Benchmark | Redis pre-upgrade seconds | Redis control seconds | Experimental Redis seconds | Time change vs control |
|---|---:|---:|---:|---:|
| SSB, SF 0.1 | 4.1076 | 4.0879 | 4.1043 | +0.40% |
| TPC-H, SF 0.1 | 28.7748 | 28.5575 | 28.6653 | +0.38% |
| TPC-DS, SF 0.1 | 91.0504 | 91.2319 | 91.1623 | -0.08% |

These native timing sums are essentially flat: **no SQL latency gain is
demonstrated**. Q1 allocation profiles use about **5.92% fewer bytes**, and the
unprofiled synthetic TCP benchmarks improve. Memory remains mixed: OLAP Q1/Q4
peaks increase, and wide-value TCP retained/peak heap plus instrumented 20 MiB
bulk elapsed/system CPU regressions remain recorded.
Ordered phases with three timed samples do not establish statistical significance
or universal latency/memory improvements.

These measurements used the historical upstream-PR candidate `45c90d96` and
its explicitly recorded temporary replacement. [go-redis #4512](https://github.com/redis/go-redis/pull/4512)
merged on 2026-12-08; [driver #892](https://github.com/redis/redis-adbc-driver/pull/892)
now pins canonical `v9.24.2-0.20261208160805-fb01e370b508` with no replacement.
The [canonical integration record](../../docs/sdlc/changes/raw-streaming-888/canonical-integration.md)
tracks fresh tests and CI. The benchmark tables and their original dependency
identities remain unchanged; they are not new measurements of this canonical pin.
The #887 table above also retains its actual historical source/settings. See the
study for all four products, every query, controls, source/module hashes, scripts and
[verified cleanup](results/issue888-sf01-ec2-2026-12-07/cleanup.json)
of all three owned benchmark instances.
