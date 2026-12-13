# Cumulative PostgreSQL parity study for native witnesses and grouped range inputs

The preceding run validated all nine results and put seven Redis medians
ahead of PostgreSQL. Only TPC-H Q21 and TPC-DS Q72 still trailed the
same-host reference. [Prior matched study](https://github.com/redis/redis-adbc-driver/tree/ea031eb4129976815d9e8c88f2bf5c05d5d9fc66/benchmarks/olap-release/results/postgresql-cumulative-parity-counts-and-left-pairs-sf01-ec2-2026-12-13)

The Q21 candidate evaluates the two proved witness conditions in the
prepared Arrow join and groups only surviving rows. The Q72 candidate
uses the module to group the retained joins, including exact LEFT JOIN
multiplicity, before reducing the inventory range.

## Benchmark setup

Three fresh dedicated Arm64 m7g.2xlarge hosts each ran one SF 0.1 suite.
Each host used the same SQL, data, and projection configuration in both
phases, including the preceding run's demographic and returns projections.
Redis ran on verified active 4× QPF Software with RESP3 and TLS certificate
verification. PostgreSQL 18.7 was the reference engine. All warm-ups and three measured
full fetches per engine, query, and phase were independently validated.

| Component | Baseline SHA | Candidate SHA |
| --- | --- | --- |
| Driver | `d3a69e6f6a23d494ae903cf3d5f3110849574772` | `7a2b520f7f656b2e8df0695cd05057ef11b35bcc` |
| Arrow module | `3865ecf026264dae853dceb6da5a65997fbfe845` | `ef2636d211719828a0096206f6c2412bbbc9a2cf` |

[Native witness driver](https://github.com/redis/redis-adbc-driver/pull/1007) ·
[Native witness module](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/55) ·
[Grouped retained range inputs](https://github.com/redis/redis-adbc-driver/pull/1008)

## Matched query timings

Suite totals sum query medians. Suite PostgreSQL totals are from the baseline phase. The per-query PostgreSQL reference is from the candidate phase on the same host.

| Suite | Validated pairs | Redis base (ms) | Redis candidate (ms) | Change | PostgreSQL (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 2 | 55.60 | 53.66 | -3.5% | 66.12 |
| TPC-H | 4 | 272.09 | 187.34 | -31.1% | 350.01 |
| TPC-DS | 3 | 284.87 | 175.80 | -38.3% | 305.34 |

| Query | Redis base (ms) | Redis candidate (ms) | PostgreSQL (ms) | Redis ÷ PostgreSQL | Rows |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB 2.1 | 26.75 | 26.67 | 30.19 | 0.88× | 280 |
| SSB 4.1 | 28.85 | 26.99 | 34.76 | 0.78× | 35 |
| TPC-H Q1 | 59.90 | 61.22 | 131.65 | 0.47× | 4 |
| TPC-H Q9 | 81.01 | 80.18 | 146.33 | 0.55× | 175 |
| TPC-H Q21 | 122.96 | 38.04 | 66.75 | 0.57× | 47 |
| TPC-H Q22 | 8.22 | 7.89 | 10.66 | 0.74× | 7 |
| TPC-DS Q42 | 8.11 | 8.13 | 19.36 | 0.42× | 4 |
| TPC-DS Q51 | 89.89 | 88.67 | 160.41 | 0.55× | 100 |
| TPC-DS Q72 | 186.87 | 79.00 | 125.21 | 0.63× | 49 |

Across 9 pairs, the sum of medians went from 0.613 s to 0.417 s (-31.96%).

## Same-build controls

Canonical controls compare fully fetched results under one gate in the same build.

| Control | Pairs | Off (ms) | On (ms) | Change | Counter off → on |
| --- | ---: | ---: | ---: | ---: | --- |
| Pre-group native witnesses on TPC-H Q21 | 8 | 118.433 | 38.445 | -67.54% | 0 → 1 native witness join plans |
| Grouped retained joins on TPC-DS Q72 | 8 | 188.924 | 80.945 | -57.15% | 0 → 1,074 segment range retained groups |

## EC2 teardown

All three instances terminated. No network interfaces remained at verification. AWS was deleting 3 detached root volumes at verification. The elapsed instance usage upper bound was 38.28 instance-minutes. [Raw samples and cleanup receipt](results.json)

## Interpretation

All nine candidate results validated independently, and all nine full-fetch
medians beat the same-phase PostgreSQL 18.7 result. The slowest relative
median was SSB 2.1 at 0.883×. Total Redis median time fell from 612.55 to
416.79 ms in this matched study.

TPC-H Q21 reached 38.04 ms versus 66.75 ms for PostgreSQL. The same-build
native witness control reduced its median from 118.433 to 38.445 ms.
The native command read 89 projected pages and returned 307 partial
groups with a 2.33 MB witness state. It eliminated the separate witness
request and reply, previously 113,797 and 133,974 bytes respectively.

TPC-DS Q72 reached 79.00 ms versus 125.21 ms for PostgreSQL. Its
same-build grouped lookup lowered the median from 188.924 to 80.945 ms.
The driver consumed 1,074 grouped inputs. Decoded Arrow rows fell from
4,122 to 1,831, and scan IPC fell from 1.91 to 0.67 MB.

TPC-DS Q51 retained its earlier lead at 88.67 ms versus 160.41 ms.

The candidate's source checkout was retried before measurement using the
same published commit. The original hosts and exact pins were preserved.
This report records one matched run. A separate fleet is required for
independent confirmation.
