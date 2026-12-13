# Cumulative PostgreSQL parity study with narrower snowflake and window work

The preceding round brought TPC-H Q22 to parity and reduced the matched Redis
query total by 22.6%. Remaining gaps included the expensive Q72 snowflake,
Q51 window materialization, and Q21 witness inputs. SSB 2.1 was close to the
strict per-query threshold. [Prior measured round](https://github.com/redis/redis-adbc-driver/tree/e5628ee43b6caaa49a12729dd8686d5746c22f8a/benchmarks/olap-release/results/postgresql-cumulative-parity-selective-aggregation-sf01-ec2-2026-12-13)

## Changes under test

- Prove that an unfiltered prepared snowflake dimension exceeds the module
  request limit before opening its redundant build. Retain the ordinary
  streamed join.
- Narrow indexed child scans with complete, pinned integer key bounds from
  the parent of an inner snowflake equality. Preserve original predicates
  and other independently justified narrowing.
- Stop evaluating a proved ordered prefix window when qualifying rows
  cover the enclosing OFFSET and LIMIT. Preserve the complete earlier inputs
  and any evaluation needed to preserve SQL errors and NULL handling.
- Reduce build rows with a restrictive later inner membership before probing
  fact pages. Preserve exact duplicates and keep existing fallback for LEFT
  or unproved relationships.

## Benchmark setup

Three newly provisioned dedicated Arm64 EC2 hosts each ran one SF 0.1 suite.
Each suite's cumulative baseline and candidate used the same host and the
same SQL, data and projection fields. Both phases used Redis Software with
verified active 4× QPF, RESP3 and TLS certificate validation, with a Linux
client in the Redis network namespace. Query results were fully fetched and
validated independently. The matched median uses three measured executions
after a warm-up. Each individual gate is tested within the same build.

Both phases contain the Q22 direct-AVG short-circuit guard and the opt-in
default for shifted-date demand. Those changes followed the previous frozen
benchmark and are included equally in this study. The compound snowflake
probe option is unchanged.

| Component | Baseline SHA | Candidate SHA |
| --- | --- | --- |
| Driver | `b2ed2f44f4c0525fff9db2d14bf2ef9c4eb89ba7` | `a7938d4f869a045dcb4a01e72e40dcb2637ab34f` |
| Arrow module | `90efc707a0cba14c9a203e2f130921f01ec2dec2` | `57b9124f6c995252a98b672842d04f2134d2e251` |

[Skip over-budget preparation](https://github.com/redis/redis-adbc-driver/pull/996) ·
[Bound dimension reads](https://github.com/redis/redis-adbc-driver/pull/997) ·
[Ordered window limit](https://github.com/redis/redis-adbc-driver/pull/998) ·
[Reduce inner build rows](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/51)

## Matched query timings

Suite totals sum query medians. Suite PostgreSQL totals are from the baseline phase. The per-query PostgreSQL reference is from the candidate phase on the same host.

| Suite | Validated pairs | Redis base (ms) | Redis candidate (ms) | Change | PostgreSQL (ms) |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB | 2 | 51.84 | 54.90 | +5.9% | 63.83 |
| TPC-H | 4 | 318.63 | 295.88 | -7.1% | 367.02 |
| TPC-DS | 3 | 2167.56 | 1102.34 | -49.1% | 306.28 |

| Query | Redis base (ms) | Redis candidate (ms) | PostgreSQL (ms) | Redis ÷ PostgreSQL | Rows |
| --- | ---: | ---: | ---: | ---: | ---: |
| SSB 2.1 | 26.05 | 27.09 | 30.96 | 0.87× | 280 |
| SSB 4.1 | 25.79 | 27.81 | 34.55 | 0.80× | 35 |
| TPC-H Q1 | 65.92 | 61.76 | 133.41 | 0.46× | 4 |
| TPC-H Q9 | 83.10 | 86.11 | 150.79 | 0.57× | 175 |
| TPC-H Q21 | 160.75 | 139.39 | 75.35 | 1.85× | 47 |
| TPC-H Q22 | 8.86 | 8.62 | 11.07 | 0.78× | 7 |
| TPC-DS Q42 | 7.54 | 7.10 | 19.11 | 0.37× | 4 |
| TPC-DS Q51 | 657.79 | 425.10 | 160.66 | 2.65× | 100 |
| TPC-DS Q72 | 1502.22 | 670.15 | 125.81 | 5.33× | 49 |

Across 9 pairs, the sum of medians went from 2.538 s to 1.453 s (-42.75%).

## Same-build controls

Each mode used eight measured executions and matched its full result digest.

| Control | Off (ms) | On (ms) | Change | Measured work |
| --- | ---: | ---: | ---: | --- |
| Skip proven over-budget preparation on TPC-DS Q72 | 894.018 | 679.970 | -23.94% | 0 → 1 prepared snowflake cap skips |
| Inherited dimension bounds on TPC-DS Q72 | 1103.349 | 681.767 | -38.21% | 0 → 6 snowflake dimension bounds |
| Ordered prefix LIMIT on TPC-DS Q51 | 663.158 | 439.763 | -33.69% | 0 → 1,491 ordered prefix evaluated rows |
| Module inner build reduction fixture | 2.208 | 0.862 | -60.94% | 0 → 962 join build semijoin rows pruned |
| Inner build reduction on TPC-H Q21 | 162.335 | 140.296 | -13.58% | 0 → 89 managed join index pages |

## EC2 teardown

All three instances terminated. No network interfaces remained at verification. AWS was still deleting 3 detached root volumes at verification. The elapsed instance usage upper bound was 38.87 instance-minutes. [Raw samples and cleanup receipt](results.json)

## Interpretation

The sum of the nine Redis medians fell 42.75% against the matched cumulative
baseline. All candidate and baseline query results validated. Six candidate
medians met or beat the same-phase PostgreSQL result. Remaining ratios were
1.85× for TPC-H Q21, 2.65× for TPC-DS Q51, and 5.33× for TPC-DS Q72.

On Q21, early inner build reduction enabled indexes on 89 pages and skipped
572,411 fact rows. Its paired gate cut early probes from 562,711 to 17,752.
On Q51, 1,491 of 61,232 eligible input rows were evaluated across 26 partitions
before the ordered limit was satisfied. On Q72 the cap proof avoided a
previously failed preparation, and six inherited bounds were admitted. The
candidate recorded 58,154 decoded rows and about 9.49 MB of Arrow scan IPC.

The source changes passed targeted exact SQL or module protocol checks on
Redis Software with verified active 4× QPF, with independent expected results.
The full driver Go suites and the locked Arm64 module validation passed.
