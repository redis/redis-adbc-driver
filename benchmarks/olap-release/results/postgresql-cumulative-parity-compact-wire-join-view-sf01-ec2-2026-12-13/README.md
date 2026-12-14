# Cumulative PostgreSQL parity study for compact wire and narrower dimension builds

The preceding dedicated run reduced Redis's total median query time by
33.46%. The remaining gaps were 1.81× for TPC-H Q21, 1.27× for TPC-DS Q51,
and 3.24× for TPC-DS Q72. [Prior matched study](https://github.com/redis/redis-adbc-driver/tree/bbc9581f23174756ab3bcd7f8ce697a2b88ec484/benchmarks/olap-release/results/postgresql-cumulative-parity-projected-counts-compact-windows-sf01-ec2-2026-12-13)

This round sends sorted witness keys and intervals in a compact format for
Q21, evaluates Q51's ordered window directly over FULL JOIN row ordinals,
and reads Q72 inner dimension keys and exact counts from projections.

## Benchmark setup

Three fresh dedicated Arm64 m7g.2xlarge hosts each ran one SF 0.1 suite.
Both phases on each host used the same canonical SQL, data, and projection
configuration. Both TPC-DS phases added the same two projections to exercise
the read strategy. They cover `customer_demographics(cd_demo_sk,cd_marital_status)`
and `household_demographics(hd_demo_sk,hd_buy_potential)`. Comparison with the
preceding report crosses that one physical profile change. The paired gate
comparison holds the projections fixed.

Both phases used Redis Software with verified active 4× QPF, RESP3, TLS
certificate verification, and the Linux client in the Redis network
namespace. All warm-ups and three full-fetch executions per query were
independently validated.

| Component | Baseline SHA | Candidate SHA |
| --- | --- | --- |
| Driver | `28368f9eef354239b87a68bb7010b49c6f3b3919` | `f1caaa521233f7c4c5dbd92ee99fc64cc63c312e` |
| Arrow module | `e116124da0b15b6158fa505cfbd7976c1331098f` | `3865ecf026264dae853dceb6da5a65997fbfe845` |

[Compact witness driver](https://github.com/redis/redis-adbc-driver/pull/1001) ·
[Compact witness module](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/54) ·
[Ordered FULL JOIN driver](https://github.com/redis/redis-adbc-driver/pull/1002) ·
[Projected dimension key counts](https://github.com/redis/redis-adbc-driver/pull/1003)

## Matched query timings

Suite totals sum query medians. Suite PostgreSQL totals are from the baseline phase. The per-query PostgreSQL reference is from the candidate phase on the same host.

| Suite | Validated pairs | Redis base (ms) | Redis candidate (ms) | Change | PostgreSQL (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 2 | 56.96 | 56.78 | -0.3% | 66.76 |
| TPC-H | 4 | 296.39 | 293.66 | -0.9% | 366.98 |
| TPC-DS | 3 | 646.59 | 430.59 | -33.4% | 318.63 |

| Query | Redis base (ms) | Redis candidate (ms) | PostgreSQL (ms) | Redis ÷ PostgreSQL | Rows |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB 2.1 | 28.19 | 27.16 | 30.14 | 0.90× | 280 |
| SSB 4.1 | 28.77 | 29.62 | 36.81 | 0.80× | 35 |
| TPC-H Q1 | 61.54 | 61.92 | 133.82 | 0.46× | 4 |
| TPC-H Q9 | 83.94 | 83.09 | 153.30 | 0.54× | 175 |
| TPC-H Q21 | 142.35 | 140.27 | 76.32 | 1.84× | 47 |
| TPC-H Q22 | 8.57 | 8.38 | 11.26 | 0.74× | 7 |
| TPC-DS Q42 | 7.86 | 9.00 | 19.25 | 0.47× | 4 |
| TPC-DS Q51 | 207.85 | 120.08 | 164.25 | 0.73× | 100 |
| TPC-DS Q72 | 430.88 | 301.51 | 133.64 | 2.26× | 49 |

Across 9 pairs, the sum of medians went from 1.000 s to 0.781 s (-21.89%).

## Same-build controls

Canonical controls compare fully fetched results under one gate in the same build. Direct witness fixture rows report operator timings for multiple fixed cohorts.

| Control | Pairs | Off (ms) | On (ms) | Change | Counter off → on |
| --- | ---: | ---: | ---: | ---: | --- |
| Compact witness wire on TPC-H Q21 | 8 | 135.466 | 134.398 | -0.79% | 0 → 12 segment semijoin witness compact replies |
| Ordered FULL JOIN on TPC-DS Q51 | 8 | 206.003 | 121.546 | -41.00% | 0 → 61,232 ordered prefix full join rows |
| Projected dimension keys on TPC-DS Q72 | 8 | 442.004 | 308.180 | -30.28% | 0 → 25 projected snowflake key pages |

| Direct wire test | Pairs | Legacy (ms) | Compact (ms) | Request key bytes | Reply bytes |
| --- | ---: | ---: | ---: | ---: | ---: |
| Cold | 3 | 2.726 | 2.620 | 64,800 → 8,102 | 128,225 → 30,330 |
| Warm | 18 | 1.618 | 1.793 | 64,800 → 8,102 | 127,662 → 30,248 |

Signed extrema, an empty reply, and all ten malformed requests passed their protocol controls.


## EC2 teardown

All three instances terminated. No network interfaces remained at verification. AWS was deleting 3 detached root volumes at verification. The elapsed instance usage upper bound was 36.69 instance-minutes. [Raw samples and cleanup receipt](results.json)

## Interpretation

Every full result validated independently. Seven candidate Redis medians
beat PostgreSQL, up from six in the preceding study. The sum of Redis
medians fell 21.89% on the matched profile.

Q51 reached parity at 120.08 ms versus 164.25 ms for PostgreSQL. The
same-build control lowered its median from 206.003 to 121.546 ms by
supplying 61,232 FULL JOIN rows by ordinal. The ordered window still
evaluated 1,491 rows.

Q72 fell to 301.51 ms versus 133.64 ms for PostgreSQL. In the paired gate
control, the new path read 25 projected dimension pages and represented
39,616 matching keys. Decoded Arrow rows fell from 58,154 to 18,538 and
scan IPC fell from 8.73 MB to 3.83 MB. A remaining 14,416-row dimension
build showed up in the candidate's instrumented plan.

Q21 still took 140.27 ms versus 76.32 ms for PostgreSQL. The compact
format reduced request key bytes from 775,328 to 113,797 and reply bytes
from 508,025 to 133,974. These fields totaled 80.7% fewer bytes. The same
8,581 outer groups were validated, and the full-fetch median moved
from 135.466 to 134.398 ms in the paired gate control.
