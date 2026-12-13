# PostgreSQL comparison across the full TPC-H and TPC-DS suites

The canonical round compared driver main `34701123` with the cumulative
candidate `92c7fd2d`, using Arrow module `791603b1` for both. The same
`fastest` profile ran on fresh dedicated Arm64 EC2 m7g.2xlarge hosts. Both
phases used scale factor 0.1, Redis Software RAM, verified active 4× QPF, and
RESP3 with TLS certificate verification. PostgreSQL was version 18.7.

Each engine ran one warm-up and three measured complete fetches per query.
All 121 queries validated on Redis, PostgreSQL, DuckDB, and ClickHouse.
Redis, PostgreSQL, and DuckDB each reproduced all 484 result hashes across
phases. ClickHouse Q75 retained the same validation result and row count,
with different result-file hashes across fleets. Query manifests, source
table counts, and the effective benchmark profiles agreed.

## Full suites

| Suite | Queries | Baseline Redis, s | Candidate Redis, s | Candidate PostgreSQL, s | Redis reduction |
|---|---:|---:|---:|---:|---:|
| TPC-H | 22 | 2.815 | 2.313 | 1.145 | 17.8% |
| TPC-DS | 99 | 40.417 | 39.065 | 35.061 | 3.3% |

Suite totals add per-query full-fetch medians. The candidate reached the
per-query target on 7 TPC-H and 18 TPC-DS queries. The target permits up to
20% or 5 ms above PostgreSQL, whichever is greater. Both suite totals
remain above PostgreSQL. [Per-query timings and validation](canonical-comparison.json)

| Query | Baseline Redis, ms | Candidate Redis, ms | Candidate PostgreSQL, ms | Change |
|---|---:|---:|---:|---|
| TPC-H Q2 | 411.53 | 43.25 | 24.61 | Batch correlated scalar aggregates |
| TPC-H Q4 | 228.72 | 114.80 | 16.92 | Evaluate filtered existence on projected keys |
| TPC-DS Q67 | 1,976.60 | 925.90 | 223.64 | Merge exact states across rollup levels |

The untimed Q2 controls recorded 313 to 12 wire batches and 9,953 to 660
decoded rows. Q4 went from 66 to 9 batches and from 27,591 to 5,552 decoded
rows. The Q67 sidecar measured 886 MB to 612 MB of driver allocations.
[Q2 driver PR](https://github.com/redis/redis-adbc-driver/pull/1012) ·
[Q4 driver PR](https://github.com/redis/redis-adbc-driver/pull/1014) ·
[Q67 driver PR](https://github.com/redis/redis-adbc-driver/pull/1013)

## Q78 anti-join control

A separate matched profile added projected sales and return join columns.
The driver `3a1d488e` and module `5406f5e8` changed Q78 from 1,681.79 to
986.41 ms. PostgreSQL took 417.84 ms in the candidate phase. Exact result
artifacts matched for Redis, PostgreSQL, and DuckDB. A same-host toggle
also reduced Q78 from 1,747.29 to 1,011.80 ms and activated three V8 plans.
[Targeted comparison](projected-anti-join-comparison.json) ·
[Arrow module PR](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/56)
