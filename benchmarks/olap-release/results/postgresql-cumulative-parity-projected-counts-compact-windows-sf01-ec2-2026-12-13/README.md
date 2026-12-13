# Cumulative PostgreSQL parity study for projected counts and compact windows

The preceding dedicated run put six of nine Redis medians ahead of PostgreSQL.
Three queries still trailed. This round targets their remaining work with
reusable witness indexes for TPC-H Q21, typed grouped window inputs for TPC-DS
Q51, and module-side range join counts for TPC-DS Q72. [Prior measured round](https://github.com/redis/redis-adbc-driver/tree/50caf2c09b26fe4e5c1eda6149bfa30589661b2e/benchmarks/olap-release/results/postgresql-cumulative-parity-ordered-and-bounded-joins-sf01-ec2-2026-12-13)

## Benchmark setup

Three newly provisioned dedicated Arm64 m7g.2xlarge instances each ran one
SF 0.1 suite. For each instance, both phases used the same SQL, data and
projection definition. Both phases used Redis Software with verified active
4× QPF, RESP3, TLS certificate verification, and a Linux client in the Redis
network namespace. Each query's full result was independently validated after
its warm-up and after each of three measured executions. Individual gates
were also tested within the same candidate build.

| Component | Baseline SHA | Candidate SHA |
| --- | --- | --- |
| Driver | `a7938d4f869a045dcb4a01e72e40dcb2637ab34f` | `28368f9eef354239b87a68bb7010b49c6f3b3919` |
| Arrow module | `57b9124f6c995252a98b672842d04f2134d2e251` | `e116124da0b15b6158fa505cfbd7976c1331098f` |

[Range-count driver](https://github.com/redis/redis-adbc-driver/pull/999) ·
[Range-count module](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/52) ·
[Compact window partials](https://github.com/redis/redis-adbc-driver/pull/1000) ·
[Reusable witness postings](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/53)

## Matched query timings

Suite totals sum query medians. Suite PostgreSQL totals are from the baseline phase. The per-query PostgreSQL reference is from the candidate phase on the same host.

| Suite | Validated pairs | Redis base (ms) | Redis candidate (ms) | Change | PostgreSQL (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 2 | 54.71 | 55.24 | +1.0% | 66.25 |
| TPC-H | 4 | 305.16 | 302.68 | -0.8% | 382.78 |
| TPC-DS | 3 | 1145.80 | 643.95 | -43.8% | 316.32 |

| Query | Redis base (ms) | Redis candidate (ms) | PostgreSQL (ms) | Redis ÷ PostgreSQL | Rows |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB 2.1 | 27.30 | 27.23 | 29.65 | 0.92× | 280 |
| SSB 4.1 | 27.41 | 28.01 | 34.52 | 0.81× | 35 |
| TPC-H Q1 | 62.91 | 62.38 | 159.14 | 0.39× | 4 |
| TPC-H Q9 | 88.39 | 87.43 | 157.25 | 0.56× | 175 |
| TPC-H Q21 | 144.67 | 143.49 | 79.44 | 1.81× | 47 |
| TPC-H Q22 | 9.19 | 9.38 | 11.33 | 0.83× | 7 |
| TPC-DS Q42 | 7.67 | 9.12 | 19.38 | 0.47× | 4 |
| TPC-DS Q51 | 444.27 | 205.18 | 162.18 | 1.27× | 100 |
| TPC-DS Q72 | 693.85 | 429.65 | 132.72 | 3.24× | 49 |

Across 9 pairs, the sum of medians went from 1.506 s to 1.002 s (-33.46%).

## Same-build controls

Canonical controls compare fully fetched results under one gate in the same build. Direct witness fixture rows report operator timings for multiple fixed cohorts.

| Control | Pairs | Off (ms) | On (ms) | Change | Counter off → on |
| --- | ---: | ---: | ---: | ---: | --- |
| Projected range counts on TPC-DS Q72 | 8 | 700.963 | 436.831 | -37.68% | 0 → 4 segment range count pages |
| Compact grouped window partials on TPC-DS Q51 | 8 | 450.627 | 202.719 | -55.01% | 0 → 63,840 compact fixed window rows |
| Ordered witness reuse on TPC-H Q21 | 8 | 145.143 | 139.427 | -3.94% | 0 → 88 witness ordered hot pages |
| Direct witness fixture (cold) | 6 | 2.904 | 2.863 | -1.41% | 0 → 8 cold pages |
| Direct witness fixture (build) | 3 | 2.878 | 3.955 | +37.42% | 0 → 8 built pages |
| Direct witness fixture (hot) | 18 | 2.919 | 1.732 | -40.66% | 0 → 8 hot pages |
| Direct witness fixture (full slots) | 8 | 1.969 | 1.929 | -2.02% | 0 → 4 refused pages |
| Direct witness fixture (broad) | 8 | 1.502 | 1.593 | +6.04% | 0 → 0 hot pages |

## EC2 teardown

All three instances terminated. No network interfaces remained at verification. AWS was deleting 1 detached root volume at verification. The elapsed instance usage upper bound was 42.81 instance-minutes. [Raw samples and cleanup receipt](results.json)

## Interpretation

All nine query pairs matched independently validated results. The sum of
Redis medians fell 33.46%, and six candidate medians beat same-phase
PostgreSQL. The remaining ratios were 1.81× for TPC-H Q21, 1.27× for
TPC-DS Q51, and 3.24× for TPC-DS Q72.

The Q51 compact path consumed 63,840 grouped inputs across three batches.
The same-build control reduced the full-fetch median from 450.627 to
202.719 ms. It combined exact fixed-width partial sums and preserved the
existing widening path.

The Q72 range path sent 1,074 different probes and read four immutable
inventory pages representing 32,768 rows. The module returned 49 retained
matches in 1,000 response bytes. The gate reduced the full-fetch median
from 700.963 to 436.831 ms. The instrumented plan still spent about 156 ms
in the large filtered dimension build before the remaining joins.

Warm Q21 used ordered postings on 88 pages per execution and visited
40,266 posting rows. The direct fixture showed a 40.7% hot reduction, with
a slower one-time promotion. The isolated canonical full-fetch median
fell 3.94%.

Three diagnostic repetitions per focus query captured CPU and allocation
profiles after the primary runs. On Q21, fixed-group merging accounted for
68.9% of sampled allocation space, including its accumulator and result
construction. The Q51 samples concentrated in value materialization and
compact window input processing. Q72 samples concentrated in Redis reply
decoding and dimension row merging. Profile timings include instrumentation
and are separate from the matched medians above.
