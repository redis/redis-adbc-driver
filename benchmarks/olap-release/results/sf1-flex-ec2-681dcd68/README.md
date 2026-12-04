# SF1 on Software Flex on EC2, main `681dcd68`

Query records and metadata from SF1 on 2026-12-04 (UTC), each suite on its own EC2 host. The method, deployment and findings are in [the validation record](../../../../docs/sdlc/changes/ec2-flex-suites/validation.md#sf1).

- **Data:** SF1; `metadata.json` records `"scale_factor": 1`. The sources are byte-identical to the [earlier local SF1 set](../sf1-flex-7c83c486/README.md) (same checksums), and the exported SQL is identical too.
- **Driver:** a Linux ARM64 library built from main `681dcd68` (`driver_version` `v0.0.32-113-g681dcd68`), loaded with `REDIS_ADBC_LIBRARY`; SHA-256 `5fcc1319749408152d69d3c6f02cdb54a162addc58d316bea726beff87cf9111`. `driver_package` 0.1.0 is main's Python package at that commit.
- **Flex mode:** the profile leaves `adbc.redis.flex` at its default, `auto`. The harness does not record the mode a connection chose; the validation record explains why every connection must have used Flex mode.
- **Passes:** SSB is from its first pass. TPC-H and TPC-DS are from their third pass on the same load. Their first two passes timed no query, because the compaction gate refused one index each. Before the third pass, 20,000 rows of each of those indexes were rewritten with unchanged values to start a disk GC cycle. That rewrite is outside the harness protocol; see [the validation record](../../../../docs/sdlc/changes/ec2-flex-suites/validation.md#rewrite-before-pass-3).
- **Not comparable** with the local set: another host, client route, driver build and connection profile.

Files:
- `sources.sha256`: the SF1 DuckDB sources.
- `<suite>/metadata.json`, `<suite>/queries.jsonl`: unchanged harness output, direct Redis ADBC and native DuckDB.
- `<suite>/queries.sha256`: SHA-256 of each exported, unmodified query file. `run.py --prepare-only` regenerates the SQL.

Median of the three timed runs (warm-up; runs). Failed rows give the Redis error; every failure happened in the warm-up under the 60 s statement deadline, so it has no timed run. The row count of a failed query is native DuckDB's.

| Suite | Validated | Timed out | Client OOM kills |
|---|---:|---:|---:|
| SSB | 12 / 13 | 1 | 0 |
| TPC-H | 14 / 22 | 8 | 0 |
| TPC-DS | 89 / 99 | 10 | 0 |

## SSB

| Query | Rows | Redis median (warm-up; runs) | DuckDB median |
|---|---:|---|---:|
| Q1.1 | 1 | 3.49 s (4.68 s; 3.51 s/3.46 s/3.49 s) | 16 ms |
| Q1.2 | 1 | 389 ms (459 ms; 392 ms/389 ms/389 ms) | 13 ms |
| Q1.3 | 1 | 140 ms (167 ms; 140 ms/140 ms/141 ms) | 10 ms |
| Q2.1 | 280 | 25.54 s (25.80 s; 25.60 s/25.37 s/25.54 s) | 19 ms |
| Q2.2 | 56 | 11.79 s (11.74 s; 11.74 s/11.79 s/11.83 s) | 17 ms |
| Q2.3 | 7 | 4.93 s (5.09 s; 4.95 s/4.90 s/4.93 s) | 13 ms |
| Q3.1 | 150 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 25 ms |
| Q3.2 | 596 | 5.39 s (5.61 s; 5.37 s/5.39 s/5.46 s) | 16 ms |
| Q3.3 | 24 | 12.92 s (13.10 s; 13.00 s/12.92 s/12.91 s) | 12 ms |
| Q3.4 | 3 | 3.48 s (3.48 s; 3.46 s/3.50 s/3.48 s) | 11 ms |
| Q4.1 | 35 | 51.95 s (52.82 s; 52.31 s/51.95 s/51.86 s) | 27 ms |
| Q4.2 | 100 | 9.59 s (9.69 s; 9.59 s/9.57 s/9.66 s) | 29 ms |
| Q4.3 | 330 | 17.33 s (17.18 s; 17.22 s/17.33 s/17.47 s) | 20 ms |

## TPC-H

| Query | Rows | Redis median (warm-up; runs) | DuckDB median |
|---|---:|---|---:|
| Q1 | 4 | redis error, duckdb ok: TIMEOUT: [redis] failed to read rows: context deadline exceeded. SQLSTATE: 57014 | 36 ms |
| Q2 | 100 | 32.50 s (32.57 s; 32.40 s/32.60 s/32.50 s) | 10 ms |
| Q3 | 10 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 27 ms |
| Q4 | 5 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 20 ms |
| Q5 | 5 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 28 ms |
| Q6 | 1 | 5.84 s (6.46 s; 5.84 s/5.86 s/5.83 s) | 11 ms |
| Q7 | 4 | 18.65 s (19.26 s; 18.62 s/18.73 s/18.65 s) | 28 ms |
| Q8 | 2 | 22.16 s (23.20 s; 22.18 s/22.07 s/22.16 s) | 26 ms |
| Q9 | 175 | redis error, duckdb ok: TIMEOUT: [redis] failed complete snapshot candidate read: context deadline excee | 75 ms |
| Q10 | 20 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 44 ms |
| Q11 | 1,048 | 1.64 s (2.68 s; 1.64 s/1.64 s/1.63 s) | 10 ms |
| Q12 | 2 | 15.14 s (16.44 s; 15.37 s/15.03 s/15.14 s) | 22 ms |
| Q13 | 42 | 18.46 s (18.16 s; 18.45 s/18.46 s/18.47 s) | 91 ms |
| Q14 | 1 | 2.84 s (4.78 s; 2.89 s/2.84 s/2.84 s) | 19 ms |
| Q15 | 1 | 4.52 s (5.04 s; 4.52 s/4.50 s/4.53 s) | 14 ms |
| Q16 | 18,314 | 9.92 s (13.54 s; 9.92 s/9.89 s/9.96 s) | 32 ms |
| Q17 | 1 | 17.01 s (17.01 s; 16.91 s/17.01 s/17.06 s) | 23 ms |
| Q18 | 57 | redis error, duckdb ok: TIMEOUT: [redis] failed to read snapshot row directory: context deadline exceede | 56 ms |
| Q19 | 1 | 4.82 s (5.33 s; 4.79 s/4.82 s/4.82 s) | 20 ms |
| Q20 | 186 | 50.27 s (50.32 s; 50.27 s/52.66 s/50.18 s) | 27 ms |
| Q21 | 100 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 52 ms |
| Q22 | 7 | 18.36 s (40.99 s; 18.36 s/18.40 s/18.36 s) | 32 ms |

## TPC-DS

| Query | Rows | Redis median (warm-up; runs) | DuckDB median |
|---|---:|---|---:|
| Q1 | 100 | 2.38 s (5.71 s; 2.37 s/2.38 s/2.40 s) | 17 ms |
| Q2 | 2513 | redis error, duckdb ok: TIMEOUT: [redis] failed to read rows: context deadline exceeded. SQLSTATE: 57014 | 30 ms |
| Q3 | 89 | 5.02 s (7.29 s; 5.02 s/5.04 s/4.80 s) | 8 ms |
| Q4 | 8 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 90 ms |
| Q5 | 100 | 4.61 s (9.00 s; 4.92 s/4.61 s/4.19 s) | 25 ms |
| Q6 | 45 | 2.79 s (5.93 s; 2.80 s/2.75 s/2.79 s) | 22 ms |
| Q7 | 100 | 12.70 s (29.71 s; 12.78 s/12.70 s/12.56 s) | 41 ms |
| Q8 | 5 | 13.07 s (15.97 s; 13.07 s/13.06 s/13.08 s) | 21 ms |
| Q9 | 1 | 43.27 s (45.18 s; 43.27 s/43.07 s/43.42 s) | 67 ms |
| Q10 | 5 | 3.15 s (4.83 s; 3.15 s/3.11 s/3.15 s) | 26 ms |
| Q11 | 88 | 31.31 s (31.14 s; 31.31 s/31.41 s/30.89 s) | 58 ms |
| Q12 | 100 | 1.25 s (1.30 s; 1.25 s/1.26 s/1.24 s) | 10 ms |
| Q13 | 1 | 10.35 s (27.04 s; 10.37 s/10.35 s/10.34 s) | 34 ms |
| Q14 | 100 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 116 ms |
| Q15 | 100 | 7.71 s (8.33 s; 7.71 s/7.70 s/7.73 s) | 11 ms |
| Q16 | 1 | 16.35 s (21.35 s; 16.35 s/16.44 s/16.31 s) | 13 ms |
| Q17 | 1 | 5.04 s (5.67 s; 5.07 s/5.04 s/5.03 s) | 27 ms |
| Q18 | 100 | 6.29 s (10.92 s; 6.31 s/6.28 s/6.29 s) | 35 ms |
| Q19 | 100 | 13.44 s (13.50 s; 13.44 s/13.44 s/13.43 s) | 14 ms |
| Q20 | 100 | 868 ms (1.04 s; 868 ms/868 ms/890 ms) | 11 ms |
| Q21 | 100 | 10.91 s (13.12 s; 10.91 s/11.08 s/10.84 s) | 7 ms |
| Q22 | 100 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 46 ms |
| Q23 | 4 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 151 ms |
| Q24 | 3 | 11.19 s (12.66 s; 11.19 s/11.23 s/11.19 s) | 21 ms |
| Q25 | 1 | 4.33 s (4.53 s; 4.32 s/4.34 s/4.33 s) | 16 ms |
| Q26 | 100 | 5.22 s (6.11 s; 5.22 s/5.25 s/5.20 s) | 21 ms |
| Q27 | 100 | 9.40 s (9.49 s; 9.40 s/9.37 s/9.42 s) | 42 ms |
| Q28 | 1 | 15.39 s (26.06 s; 15.50 s/15.39 s/15.38 s) | 76 ms |
| Q29 | 1 | 44.95 s (44.97 s; 44.54 s/44.95 s/44.98 s) | 23 ms |
| Q30 | 100 | 1.35 s (1.81 s; 1.35 s/1.34 s/1.36 s) | 19 ms |
| Q31 | 51 | 6.22 s (6.43 s; 6.22 s/6.24 s/6.18 s) | 42 ms |
| Q32 | 1 | 98 ms (112 ms; 98 ms/98 ms/100 ms) | 6 ms |
| Q33 | 100 | 3.14 s (3.37 s; 3.17 s/3.14 s/3.13 s) | 16 ms |
| Q34 | 451 | 2.11 s (3.62 s; 2.11 s/2.10 s/2.12 s) | 16 ms |
| Q35 | 100 | redis error, duckdb ok: TIMEOUT: [redis] failed to validate statement snapshot: context deadline exceede | 35 ms |
| Q36 | 100 | 8.23 s (8.35 s; 8.32 s/8.23 s/8.20 s) | 21 ms |
| Q37 | 1 | 694 ms (836 ms; 690 ms/697 ms/694 ms) | 7 ms |
| Q38 | 1 | 17.93 s (18.79 s; 18.08 s/17.93 s/17.86 s) | 37 ms |
| Q39 | 243 | 7.82 s (17.70 s; 7.77 s/7.82 s/7.85 s) | 25 ms |
| Q40 | 100 | 1.37 s (1.74 s; 1.35 s/1.37 s/1.38 s) | 8 ms |
| Q41 | 4 | 554 ms (561 ms; 554 ms/525 ms/561 ms) | 12 ms |
| Q42 | 10 | 884 ms (3.81 s; 884 ms/878 ms/888 ms) | 8 ms |
| Q43 | 6 | 8.01 s (8.06 s; 7.99 s/8.01 s/8.08 s) | 20 ms |
| Q44 | 10 | 30.24 s (30.36 s; 30.61 s/30.24 s/30.01 s) | 21 ms |
| Q45 | 19 | 5.32 s (6.06 s; 5.31 s/5.32 s/5.34 s) | 15 ms |
| Q46 | 100 | 5.31 s (6.00 s; 5.38 s/5.31 s/5.31 s) | 39 ms |
| Q47 | 100 | 13.57 s (13.66 s; 13.57 s/13.60 s/13.44 s) | 85 ms |
| Q48 | 1 | 15.72 s (16.07 s; 15.72 s/15.69 s/15.81 s) | 36 ms |
| Q49 | 32 | 9.80 s (15.45 s; 9.80 s/9.80 s/9.82 s) | 24 ms |
| Q50 | 6 | 27.17 s (27.36 s; 26.09 s/27.23 s/27.17 s) | 21 ms |
| Q51 | 100 | redis error, duckdb ok: TIMEOUT: [redis] failed to read snapshot row directory: context deadline exceede | 172 ms |
| Q52 | 100 | 886 ms (882 ms; 917 ms/886 ms/881 ms) | 8 ms |
| Q53 | 100 | 1.82 s (1.86 s; 1.78 s/1.83 s/1.82 s) | 13 ms |
| Q54 | 1 | 3.10 s (4.83 s; 3.10 s/3.09 s/3.11 s) | 15 ms |
| Q55 | 100 | 875 ms (871 ms; 875 ms/852 ms/879 ms) | 8 ms |
| Q56 | 100 | 5.13 s (5.48 s; 5.13 s/5.15 s/5.07 s) | 17 ms |
| Q57 | 100 | 6.58 s (13.73 s; 9.02 s/6.49 s/6.58 s) | 38 ms |
| Q58 | 3 | 5.83 s (5.88 s; 5.83 s/5.82 s/5.84 s) | 17 ms |
| Q59 | 100 | 19.77 s (21.25 s; 19.78 s/19.77 s/19.73 s) | 52 ms |
| Q60 | 100 | 4.81 s (5.09 s; 4.84 s/4.81 s/4.81 s) | 18 ms |
| Q61 | 1 | 7.88 s (11.37 s; 7.88 s/7.88 s/7.89 s) | 18 ms |
| Q62 | 100 | 3.84 s (6.86 s; 3.84 s/3.87 s/3.83 s) | 13 ms |
| Q63 | 100 | 1.87 s (1.98 s; 1.87 s/1.88 s/1.81 s) | 15 ms |
| Q64 | 10 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 61 ms |
| Q65 | 100 | 15.97 s (24.41 s; 16.18 s/15.96 s/15.97 s) | 26 ms |
| Q66 | 5 | 1.98 s (3.62 s; 1.98 s/2.00 s/1.97 s) | 32 ms |
| Q67 | 100 | 37.45 s (32.87 s; 33.14 s/37.45 s/38.59 s) | 205 ms |
| Q68 | 100 | 3.06 s (3.22 s; 2.98 s/3.06 s/3.06 s) | 28 ms |
| Q69 | 100 | 5.71 s (6.62 s; 5.83 s/5.69 s/5.71 s) | 26 ms |
| Q70 | 3 | 17.87 s (18.23 s; 18.44 s/17.87 s/17.71 s) | 22 ms |
| Q71 | 1,018 | 3.40 s (4.28 s; 3.39 s/3.41 s/3.40 s) | 17 ms |
| Q72 | 100 | redis error, duckdb ok: TIMEOUT: [redis] failed complete snapshot candidate read: context deadline excee | 49 ms |
| Q73 | 5 | 1.00 s (1.05 s; 1.01 s/1.00 s/983 ms) | 14 ms |
| Q74 | 92 | 31.38 s (34.37 s; 31.41 s/31.29 s/31.38 s) | 52 ms |
| Q75 | 100 | 15.74 s (18.71 s; 15.74 s/15.68 s/15.74 s) | 59 ms |
| Q76 | 100 | redis error, duckdb ok: TIMEOUT: [redis] failed to read rows: context deadline exceeded. SQLSTATE: 57014 | 18 ms |
| Q77 | 44 | 2.16 s (3.97 s; 2.19 s/2.15 s/2.16 s) | 20 ms |
| Q78 | 100 | 25.74 s (27.30 s; 25.65 s/25.74 s/25.77 s) | 133 ms |
| Q79 | 100 | 3.71 s (4.16 s; 3.71 s/3.71 s/3.73 s) | 25 ms |
| Q80 | 100 | 8.57 s (9.61 s; 8.57 s/8.59 s/8.48 s) | 26 ms |
| Q81 | 100 | 1.92 s (2.00 s; 1.92 s/1.91 s/1.93 s) | 28 ms |
| Q82 | 2 | 1.59 s (2.55 s; 1.61 s/1.59 s/1.59 s) | 9 ms |
| Q83 | 21 | 5.81 s (6.18 s; 5.84 s/5.81 s/5.80 s) | 10 ms |
| Q84 | 25 | 3.41 s (3.57 s; 3.47 s/3.41 s/3.32 s) | 10 ms |
| Q85 | 6 | 5.99 s (6.37 s; 5.91 s/5.99 s/6.07 s) | 23 ms |
| Q86 | 100 | 2.68 s (2.82 s; 2.75 s/2.68 s/2.63 s) | 12 ms |
| Q87 | 1 | 18.13 s (17.98 s; 18.13 s/17.96 s/18.15 s) | 42 ms |
| Q88 | 1 | 7.38 s (8.78 s; 7.37 s/7.42 s/7.38 s) | 63 ms |
| Q89 | 100 | 2.29 s (2.31 s; 2.29 s/2.27 s/2.29 s) | 16 ms |
| Q90 | 1 | 2.29 s (2.64 s; 2.29 s/2.29 s/2.30 s) | 6 ms |
| Q91 | 1 | 1.08 s (1.20 s; 1.11 s/1.07 s/1.08 s) | 10 ms |
| Q92 | 1 | 471 ms (473 ms; 487 ms/468 ms/471 ms) | 9 ms |
| Q93 | 100 | 5.15 s (5.75 s; 5.09 s/5.19 s/5.15 s) | 15 ms |
| Q94 | 1 | 9.41 s (9.56 s; 9.41 s/9.45 s/9.39 s) | 13 ms |
| Q95 | 1 | 20.64 s (20.56 s; 20.64 s/20.62 s/20.72 s) | 14 ms |
| Q96 | 1 | 394 ms (907 ms; 394 ms/408 ms/387 ms) | 7 ms |
| Q97 | 1 | 16.68 s (16.79 s; 16.69 s/16.65 s/16.68 s) | 38 ms |
| Q98 | 2,516 | 595 ms (629 ms; 612 ms/588 ms/595 ms) | 22 ms |
| Q99 | 90 | 6.40 s (8.45 s; 6.40 s/6.41 s/6.38 s) | 14 ms |
