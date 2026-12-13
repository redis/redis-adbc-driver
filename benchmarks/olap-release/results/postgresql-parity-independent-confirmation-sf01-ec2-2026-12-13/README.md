# Independent PostgreSQL parity confirmation

This run repeats the candidate from the first all-nine matched result. It
uses the same driver, module, SQL, benchmark generators, and effective projection profile on
three newly provisioned dedicated Arm64 hosts. Each host ran one SF 0.1
suite with PostgreSQL 18.7 and the independent DuckDB result validator.
[First nine-query matched result](https://github.com/redis/redis-adbc-driver/tree/07c5cc008662cb992650d7a2afcf0d53e9078d65/benchmarks/olap-release/results/postgresql-cumulative-parity-native-witness-and-grouped-inputs-sf01-ec2-2026-12-13)

## Setup

| Component | Exact revision |
| --- | --- |
| Redis ADBC driver | `7a2b520f7f656b2e8df0695cd05057ef11b35bcc` |
| Redis Arrow module | `ef2636d211719828a0096206f6c2412bbbc9a2cf` |
| PostgreSQL | 18.7 |

Redis Software used verified active 4× QPF, TLS certificate verification
and RESP3. The comparison uses three measured full fetches per query and
engine after one warm-up. All four executions were validated, and hashes
for the SQL, effective projections and complete result artifacts were checked
against the first run. Each query passes the performance
condition when its Redis median is at most its PostgreSQL median.

## Full-fetch medians

| Query | Redis (ms) | PostgreSQL (ms) | Redis ÷ PostgreSQL | Result rows |
| --- | ---: | ---: | ---: | ---: |
| SSB 2.1 | 26.82 | 30.18 | 0.89× | 280 |
| SSB 4.1 | 29.07 | 34.82 | 0.83× | 35 |
| TPC-H Q1 | 62.29 | 131.77 | 0.47× | 4 |
| TPC-H Q9 | 88.56 | 154.16 | 0.57× | 175 |
| TPC-H Q21 | 42.47 | 75.26 | 0.56× | 47 |
| TPC-H Q22 | 9.24 | 11.45 | 0.81× | 7 |
| TPC-DS Q42 | 7.88 | 20.10 | 0.39× | 4 |
| TPC-DS Q51 | 93.41 | 162.56 | 0.57× | 100 |
| TPC-DS Q72 | 80.62 | 131.61 | 0.61× | 49 |

Redis met or beat PostgreSQL on all nine queries. Every result SHA-256
matched the primary study. The sum of medians was 0.440 s
for Redis and 0.752 s for PostgreSQL. The closest
Redis median was 0.889× the corresponding PostgreSQL median.

## Reproducing the input

All five original SSB input data files matched their checksums. The generated
DuckDB storage containers had different file hashes on fresh hosts. For
TPC-H and TPC-DS the generator package, scale, source table counts, harness
and SQL agreed. The first run retained query result hashes and source
manifests. Full logical table hashes were unavailable for comparison.
All results in the selected workload matched across both studies.

## EC2 teardown

All three confirmation instances terminated and no network interfaces remained. AWS was deleting 3 detached root volumes at verification. The elapsed instance usage upper bound was 25.58 instance-minutes. [Raw validation and cleanup receipts](results.json)
