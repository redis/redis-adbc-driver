# Cumulative PostgreSQL parity study for fewer witness groups and LEFT JOIN rows

The preceding dedicated run validated all nine queries and put seven Redis
medians ahead of PostgreSQL. This round targets the remaining Q21 and Q72
gaps and rechecks Q51. [Prior matched study](https://github.com/redis/redis-adbc-driver/tree/0e1d8cc4aaf7fdbe5a0019c0a0b2a06d99f00fe5/benchmarks/olap-release/results/postgresql-cumulative-parity-compact-wire-join-view-sf01-ec2-2026-12-13)

TPC-H Q21 merges Arrow partial counts into typed tuples before evaluating
projected witnesses. TPC-DS Q72 reads exact multiplicities for a terminal
two-key LEFT JOIN from a pinned projection. TPC-DS Q51 computes exact
prefix sums in the arm partitions the ordered output actually visits.

## Benchmark setup

Three fresh dedicated Arm64 m7g.2xlarge hosts each ran one SF 0.1 suite.
Both phases on each host used identical canonical SQL and data. Both
TPC-DS phases included the `catalog_returns(cr_item_sk,cr_order_number)`
projection and retained the preceding study's two demographic projections.

The measured path used Redis Software with verified active 4× QPF,
RESP3 and TLS certificate verification. Each query used one warm-up and three
measured full fetches per engine and phase with independent result checks.

| Component | Baseline SHA | Candidate SHA |
| --- | --- | --- |
| Driver | `f1caaa521233f7c4c5dbd92ee99fc64cc63c312e` | `d3a69e6f6a23d494ae903cf3d5f3110849574772` |
| Arrow module | `3865ecf026264dae853dceb6da5a65997fbfe845` | `3865ecf026264dae853dceb6da5a65997fbfe845` |

[Compact witness count groups](https://github.com/redis/redis-adbc-driver/pull/1006) ·
[LEFT pair counts](https://github.com/redis/redis-adbc-driver/pull/1005) ·
[Lazy prefix sums](https://github.com/redis/redis-adbc-driver/pull/1004)

## Matched query timings

Suite totals sum query medians. Suite PostgreSQL totals are from the baseline phase. The per-query PostgreSQL reference is from the candidate phase on the same host.

| Suite | Validated pairs | Redis base (ms) | Redis candidate (ms) | Change | PostgreSQL (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 2 | 57.64 | 58.28 | +1.1% | 66.90 |
| TPC-H | 4 | 304.09 | 289.89 | -4.7% | 389.99 |
| TPC-DS | 3 | 427.25 | 285.12 | -33.3% | 321.88 |

| Query | Redis base (ms) | Redis candidate (ms) | PostgreSQL (ms) | Redis ÷ PostgreSQL | Rows |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB 2.1 | 27.90 | 28.12 | 30.32 | 0.93× | 280 |
| SSB 4.1 | 29.74 | 30.17 | 36.47 | 0.83× | 35 |
| TPC-H Q1 | 63.05 | 61.89 | 173.96 | 0.36× | 4 |
| TPC-H Q9 | 88.33 | 88.52 | 153.53 | 0.58× | 175 |
| TPC-H Q21 | 142.68 | 130.68 | 77.93 | 1.68× | 47 |
| TPC-H Q22 | 10.03 | 8.79 | 11.58 | 0.76× | 7 |
| TPC-DS Q42 | 8.70 | 7.84 | 19.00 | 0.41× | 4 |
| TPC-DS Q51 | 118.36 | 89.36 | 161.45 | 0.55× | 100 |
| TPC-DS Q72 | 300.19 | 187.92 | 128.79 | 1.46× | 49 |

Across 9 pairs, the sum of medians went from 0.789 s to 0.633 s (-19.73%).

## Same-build controls

Canonical controls compare fully fetched results under one gate in the same build.

| Control | Pairs | Off (ms) | On (ms) | Change | Counter off → on |
| --- | ---: | ---: | ---: | ---: | --- |
| Compact grouped witness counts on TPC-H Q21 | 8 | 136.838 | 124.169 | -9.26% | 0 → 8,581 compact witness count rows |
| Deferred arm prefix sums on TPC-DS Q51 | 8 | 119.956 | 92.929 | -22.53% | 0 → 1,591 ordered prefix arm sum rows |
| Projected LEFT pair counts on TPC-DS Q72 | 8 | 299.651 | 190.605 | -36.39% | 0 → 1,074 segment left pair count probes |

## EC2 teardown

All three instances terminated. No network interfaces remained at verification. AWS was deleting 3 detached root volumes at verification. The elapsed instance usage upper bound was 36.85 instance-minutes. [Raw samples and cleanup receipt](results.json)

## Interpretation

All nine full results matched independently. Seven candidate Redis
medians beat same-phase PostgreSQL. The sum of Redis medians fell 19.73%
from 789.0 to 633.3 ms. Q21 and Q72 were the only remaining gaps.

Q72 reached 187.92 ms against PostgreSQL at 128.79 ms. In the isolated
same-build control, the LEFT pair-count path lowered its median from
299.651 to 190.605 ms with 1,074 exact pair probes. The driver decoded
18,538 → 4,122 Arrow rows and scan IPC fell from 3.83 to 1.91 MB.

Q21 reached 130.69 ms against PostgreSQL at 77.93 ms. The compact typed
merge handled 8,581 witness groups. The isolated median improved from
136.838 to 124.169 ms.

Q51 retained parity at 89.36 ms against PostgreSQL at 161.45 ms. The
paired median fell from 119.956 to 92.929 ms. The driver consumed the
same 63,840 grouped window inputs while calculating 1,591 arm prefix
rows and evaluating 1,491 outer window rows.
