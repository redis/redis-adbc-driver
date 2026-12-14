# TPC-H SF1 on Software Flex on EC2, main `240be678`

Query records and metadata from one TPC-H SF1 pass on 2026-12-05 (UTC), on a newly loaded database on one EC2 host, and from a rerun of the three queries that timed out. The method, deployment and findings are in [the validation record](../../../../docs/sdlc/changes/ec2-flex-tpch-240be678/validation.md).

- **Data:** SF1; `metadata.json` records `"scale_factor": 1`. The source is byte-identical to the [`681dcd68` EC2 set](../sf1-flex-ec2-681dcd68/README.md) (same checksum), and the exported SQL is identical too.
- **Driver:** a Linux ARM64 library built with `make build` from main `240be678` (`driver_version` `v0.0.32-202-g240be678`), loaded with `REDIS_ADBC_LIBRARY`; SHA-256 `669f9a58cc1e9e2e9af3a5005248bdd233066f7a27a4eea6ca08c3e0ac938e6b`. `driver_package` 0.1.0 is main's Python package at that commit. It predates #835, #846 and #847.
- **Flex mode:** the profile leaves `adbc.redis.flex` at its default, `auto`.
- **Load:** this build loaded the tables into a new database, so its integer key columns have #834's TAG mirrors. No row was rewritten: every index passed the compaction gate on its own, 8 minutes after the load.
- **Not comparable** with the `681dcd68` set: its `lineitem` index had a 20,000-row rewrite before its pass, and the host and build differ. See [the validation record](../../../../docs/sdlc/changes/ec2-flex-tpch-240be678/validation.md#against-the-681dcd68-pass).

Files:
- `sources.sha256`: the TPC-H SF1 DuckDB source.
- `tpch/metadata.json`, `tpch/queries.jsonl`: unchanged harness output of the full pass, direct Redis ADBC and native DuckDB.
- `tpch-rerun/metadata.json`, `tpch-rerun/queries.jsonl`: unchanged harness output of the rerun of Q1, Q4 and Q18, right after the pass on the same load.
- `<dir>/queries.sha256`: SHA-256 of each exported, unmodified query file. `run.py --prepare-only` regenerates the SQL.

Median of the three timed runs (warm-up; runs). Failed rows give the Redis error; every failure happened in the warm-up under the 60 s statement deadline, so it has no timed run. The row count of a failed query is native DuckDB's.

| Run | Validated | Timed out | Client OOM kills |
|---|---:|---:|---:|
| Full pass | 19 / 22 | 3 | 0 |
| Rerun of Q1, Q4, Q18 | 0 / 3 | 3 | 0 |

## Full pass

| Query | Rows | Redis median (warm-up; runs) | DuckDB median |
|---|---:|---|---:|
| Q1 | 4 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 36 ms |
| Q2 | 100 | 38.80 s (39.50 s; 38.96 s/38.80 s/38.56 s) | 10 ms |
| Q3 | 10 | 7.42 s (8.91 s; 7.34 s/7.42 s/7.62 s) | 28 ms |
| Q4 | 5 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 20 ms |
| Q5 | 5 | 6.87 s (11.62 s; 6.87 s/6.83 s/6.87 s) | 29 ms |
| Q6 | 1 | 5.93 s (7.12 s; 5.93 s/5.95 s/5.93 s) | 11 ms |
| Q7 | 4 | 5.30 s (5.74 s; 5.36 s/5.30 s/5.24 s) | 29 ms |
| Q8 | 2 | 4.05 s (4.37 s; 4.10 s/4.05 s/4.00 s) | 27 ms |
| Q9 | 175 | 25.11 s (26.31 s; 25.16 s/25.11 s/24.98 s) | 76 ms |
| Q10 | 20 | 6.50 s (7.04 s; 6.51 s/6.50 s/6.50 s) | 42 ms |
| Q11 | 1,048 | 1.28 s (1.30 s; 1.28 s/1.28 s/1.29 s) | 10 ms |
| Q12 | 2 | 15.95 s (17.19 s; 16.53 s/15.91 s/15.95 s) | 22 ms |
| Q13 | 42 | 18.87 s (18.71 s; 18.87 s/18.93 s/18.74 s) | 91 ms |
| Q14 | 1 | 3.05 s (3.40 s; 3.05 s/3.05 s/3.04 s) | 19 ms |
| Q15 | 1 | 5.41 s (6.23 s; 5.42 s/5.36 s/5.41 s) | 14 ms |
| Q16 | 18,314 | 3.78 s (3.88 s; 3.78 s/3.76 s/3.78 s) | 34 ms |
| Q17 | 1 | 775 ms (867 ms; 783 ms/775 ms/763 ms) | 23 ms |
| Q18 | 57 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 54 ms |
| Q19 | 1 | 4.57 s (5.42 s; 4.63 s/4.57 s/4.57 s) | 21 ms |
| Q20 | 186 | 14.92 s (36.96 s; 14.96 s/14.79 s/14.92 s) | 27 ms |
| Q21 | 100 | 44.00 s (53.14 s; 44.43 s/43.99 s/44.00 s) | 52 ms |
| Q22 | 7 | 14.55 s (35.04 s; 14.82 s/14.55 s/14.47 s) | 33 ms |

## Rerun

| Query | Rows | Redis median (warm-up; runs) | DuckDB median |
|---|---:|---|---:|
| Q1 | 4 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 36 ms |
| Q4 | 5 | redis error, duckdb ok: TIMEOUT: [redis] the query timed out. SQLSTATE: 57014 | 20 ms |
| Q18 | 57 | redis error, duckdb ok: TIMEOUT: [redis] failed to read rows: context deadline exceeded. SQLSTATE: 57014 | 54 ms |
