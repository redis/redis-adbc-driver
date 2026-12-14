# SF 0.1 comparison results

Informal benchmark-derived workloads; not audited TPC results. 
Times include complete fetch and Python row materialization. Each median 
uses three timed runs after one warm-up. Every execution is validated 
against the DuckDB warm-up as a row multiset, retaining duplicates and NULLs. 
Ordering and exact Arrow type identity are not validated. 
See [methodology](README.md) for resources, dialects and limitations.

## SSB

13 query records; 13 validated on all four engines.

| Engine | Validated | Other outcomes | Sum of medians, common queries (s) |
|---|---:|---|---:|
| DuckDB | 13/13 | None | 0.080326 |
| Redis ADBC | 13/13 | None | 4.206986 |
| PostgreSQL ADBC | 13/13 | None | 0.311310 |
| ClickHouse Arrow | 13/13 | None | 0.278746 |

The sum above uses only queries validated on **all four** engines; it is not suite wall time.

| Query | Rows | DuckDB (ms) | Redis ADBC (ms) | PostgreSQL ADBC (ms) | ClickHouse Arrow (ms) |
|---|---:|---:|---:|---:|---:|
| Q1.1 | 1 | 4.693 | 350.252 | 28.541 | 18.488 |
| Q1.2 | 1 | 4.113 | 36.176 | 28.206 | 16.199 |
| Q1.3 | 1 | 3.664 | 14.055 | 28.008 | 16.569 |
| Q2.1 | 280 | 6.669 | 307.878 | 32.410 | 21.142 |
| Q2.2 | 56 | 6.349 | 225.816 | 17.090 | 19.831 |
| Q2.3 | 7 | 5.265 | 40.433 | 3.671 | 17.693 |
| Q3.1 | 150 | 8.026 | 703.648 | 37.294 | 23.731 |
| Q3.2 | 343 | 6.615 | 85.387 | 26.618 | 20.788 |
| Q3.3 | 11 | 5.631 | 32.024 | 4.046 | 20.829 |
| Q3.4 | 0 | 4.856 | 19.802 | 3.910 | 20.428 |
| Q4.1 | 35 | 8.188 | 839.233 | 39.691 | 28.126 |
| Q4.2 | 100 | 8.559 | 688.936 | 34.555 | 29.448 |
| Q4.3 | 64 | 7.698 | 863.346 | 27.270 | 25.475 |

## TPCH

No query records available.

## TPCDS

No query records available.

