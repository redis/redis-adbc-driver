# PostgreSQL-inspired window and join execution on dedicated Arm64 EC2

PostgreSQL uses statistics and plan costs to reduce the rows that reach expensive operators. PostgreSQL 18 added asynchronous I/O and expanded the use of multicolumn indexes via skip scans. PostgreSQL 19 moved eligible aggregation ahead of joins, improved semijoin planning, and added radix sort paths. PostgreSQL's `WindowAgg` executor also advances an existing transition state as a frame grows and shares partition and frame state among functions in a window specification. [PostgreSQL 18 release notes](https://www.postgresql.org/docs/18/release-18.html), [PostgreSQL 19 release notes](https://www.postgresql.org/docs/19/release-19.html), [PostgreSQL WindowAgg source](https://github.com/postgres/postgres/blob/REL_19_STABLE/src/backend/executor/nodeWindowAgg.c)

## Changes under test

1. Advance growing `ROWS` frames directly in the driver. The existing generic path already maintained running state. The specialized path skips frame arrays and generic moving-bound loops for `SUM`, `AVG`, and `COUNT`, including filtered `COUNT(*)`.
2. Keep exact prefix `SUM` transition state in a fixed-width accumulator when inputs prove a uniform scale and signed 64-bit coefficients. Signed 128-bit accumulation covers every prefix, and results retain exact decimal scale or the existing BIGINT overflow error.
3. Share computed offset-free window frame boundaries when functions use the same partition and ordering. This saves two position arrays and repeated boundary work on each cache hit.
4. Read already-known integer Arrow join keys directly from the batch. The driver's typed serial probe can skip intermediate value conversion and generic key encoding on supported one- and two-column equality joins.
5. Apply selective numeric fact predicates before dimension checks on eligible unindexed module join pages. Bounded samples guard against broad filters and cases where the first membership lookup is more selective.

## Benchmark setup

Dedicated Arm64 EC2 hosts ran the selected SSB, TPC-H and TPC-DS queries at SF 0.1. Each suite used the same host for baseline and candidate. Redis Software used TLS with certificate verification, RESP3, and active 4× Query Performance Factor. The matched workload compares unchanged SQL and data against independent DuckDB results. Query medians use three timed executions after one warm-up. A/B controls switch one path at a time on the same candidate build and report selection counters alongside timings. These selected warm queries and targeted controls describe the measured workload at this scale.

| Component | Baseline SHA | Benchmarked SHA |
| --- | --- | --- |
| Driver | `7a9ce423b8a1a954e3a2a5037f75378bfd58cf3c` | `857a84b0f3f33062f995d6a01ad41b7db35efda9` |
| Arrow module | `e9e9c0828153ee8b718a4a0cd77c44d66c124cd4` | `76760d80b88c0369a6049b0cbcefc530b6c64428` |

The combined driver uses window source `55eb686531461a767c12972e0f0f2af847aeb038` and typed probe production source `02a70c1cd77e978f781de5b6d01f0f35b0c57760`. [Typed join probe](https://github.com/redis/redis-adbc-driver/pull/987), [Window execution](https://github.com/redis/redis-adbc-driver/pull/988), [Early fact filters](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/46)

## Matched query timings

Suite totals sum query medians. PostgreSQL is the baseline-phase reference.

| Suite | Validated pairs | Redis base (ms) | Redis candidate (ms) | Change | PostgreSQL (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 2 | 53.20 | 54.50 | +2.4% | 64.66 |
| TPC-H | 4 | 1190.09 | 1190.93 | +0.1% | 374.92 |
| TPC-DS | 3 | 2738.81 | 2745.09 | +0.2% | 307.01 |

| Query | Redis base (ms) | Redis candidate (ms) | PostgreSQL (ms) | Rows |
| --- | ---: | ---: | ---: | ---: |
| SSB 2.1 | 25.70 | 26.51 | 30.20 | 280 |
| SSB 4.1 | 27.50 | 27.98 | 34.46 | 35 |
| TPC-H Q1 | 61.67 | 62.63 | 134.92 | 4 |
| TPC-H Q9 | 82.68 | 83.89 | 156.76 | 175 |
| TPC-H Q21 | 880.61 | 876.82 | 73.34 | 47 |
| TPC-H Q22 | 165.13 | 167.60 | 9.91 | 7 |
| TPC-DS Q42 | 8.00 | 7.64 | 18.85 | 4 |
| TPC-DS Q51 | 817.21 | 812.01 | 161.37 | 100 |
| TPC-DS Q72 | 1913.60 | 1925.44 | 126.78 | 49 |

Across 9 pairs, the sum of medians went from 3.982 s to 3.991 s (+0.21%).

## Same-build controls

Each SQL or module mode has eight measured executions and matching result digests. Window outputs also match independently computed checksums.

| Control | Off (ms) | On (ms) | Change | Work verified |
| --- | ---: | ---: | ---: | --- |
| Direct running window | 173.219 | 172.893 | -0.19% | 0 → 32,768 window prefix aggregate rows |
| Fixed-width exact decimal window | 203.066 | 201.142 | -0.95% | 0 → 32,768 window compact sum rows |
| Shared window bounds | 135.997 | 136.423 | +0.31% | 0 → 32,768 window shared frame rows |
| Combined running window paths on canonical TPC-DS Q51 | 839.495 | 829.797 | -1.16% | 0 → 63,840 window prefix aggregate rows |
| Typed join keys on canonical TPC-DS Q72 | 1978.792 | 1971.171 | -0.39% | 0 → 61,656 columnar typed join key lookups |
| Selective module fact filter | 2.561 | 1.412 | -44.87% | 0 → 29,754 join fact filter rows pruned |
| Broad module fact filter fallback | 6.823 | 6.827 | +0.05% | 0 → 0 join fact filter rows pruned |

The isolated Arm64 integer join probe took 416.12 µs → 227.97 µs per 1,024 probe rows (45.2% less time). Allocations were 5 → 5 per operation.

## Candidate receipts on canonical SQL

| Query | Direct prefix rows | Fixed-width sum rows | Shared frame rows | Typed lookups |
| --- | ---: | ---: | ---: | ---: |
| TPC-DS Q51 | 63,840 | 63,840 | 0 | 0 |
| TPC-DS Q72 | 0 | 0 | 0 | 61,656 |
| TPC-H Q21 | 0 | 0 | 0 | 0 |
| TPC-H Q22 | 0 | 0 | 0 | 0 |

## Interpretation

The selected workload was effectively flat overall. The isolated controls place the largest gains in the typed join probe and the selective module request. The module cut dimension probes from 62,518 to 5,756 after pruning 29,754 of 32,768 fact rows. Its broad case preserved the same 62,518 probes in both settings. The window controls verified the execution changes and showed small timing differences. Q51 exercised both running aggregate paths on 63,840 rows. Q72 performed 61,656 typed lookups in its paired control. Their isolated wall-clock changes were about 1.2% and 0.4%, respectively.

## Verification

The full driver Go suite, targeted Redis Software SQL controls with verified active 4× QPF, and the locked Arm64 module suite passed. The module suite ran 65 tests with three opt-in timing tests skipped. The Arm64 module release package and Go ingestion tests passed. A transport fix includes the module's packaging tests whenever the pinned source provides them, so current module pins can be built by the EC2 runner. The transport change leaves the benchmark's driver and module execution pins intact.

All three EC2 instances terminated, and the final network check found no residual interfaces. AWS still reported 2 detached root volumes in its asynchronous deletion state when the report was published. The run's upper bound was 44.33 EC2 instance-minutes. [Raw samples and cleanup receipt](results.json)
