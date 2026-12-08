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
| DuckDB | 13/13 | None | 0.069014 |
| Redis ADBC | 13/13 | None | 4.081572 |
| PostgreSQL ADBC | 13/13 | None | 0.265868 |
| ClickHouse Arrow | 13/13 | None | 0.235736 |

The sum above uses only queries validated on **all four** engines; it is not suite wall time.

| Query | Rows | DuckDB (ms) | Redis ADBC (ms) | PostgreSQL ADBC (ms) | ClickHouse Arrow (ms) |
|---|---:|---:|---:|---:|---:|
| Q1.1 | 1 | 3.854 | 345.985 | 24.478 | 13.830 |
| Q1.2 | 1 | 3.365 | 33.299 | 23.897 | 15.057 |
| Q1.3 | 1 | 3.107 | 11.359 | 23.783 | 14.318 |
| Q2.1 | 280 | 5.854 | 298.510 | 27.903 | 17.521 |
| Q2.2 | 56 | 5.418 | 225.578 | 13.341 | 17.002 |
| Q2.3 | 7 | 4.420 | 35.513 | 2.881 | 14.828 |
| Q3.1 | 150 | 6.997 | 686.324 | 31.976 | 19.123 |
| Q3.2 | 343 | 5.652 | 81.283 | 22.370 | 18.191 |
| Q3.3 | 11 | 4.743 | 28.817 | 2.988 | 17.745 |
| Q3.4 | 0 | 4.029 | 13.844 | 2.703 | 16.530 |
| Q4.1 | 35 | 7.299 | 821.371 | 33.555 | 25.286 |
| Q4.2 | 100 | 7.624 | 666.806 | 31.425 | 23.932 |
| Q4.3 | 64 | 6.652 | 832.882 | 24.568 | 22.374 |

## TPCH

22 query records; 22 validated on all four engines.

| Engine | Validated | Other outcomes | Sum of medians, common queries (s) |
|---|---:|---|---:|
| DuckDB | 22/22 | None | 0.206524 |
| Redis ADBC | 22/22 | None | 30.257420 |
| PostgreSQL ADBC | 22/22 | None | 1.152519 |
| ClickHouse Arrow | 22/22 | None | 0.600926 |

The sum above uses only queries validated on **all four** engines; it is not suite wall time.

| Query | Rows | DuckDB (ms) | Redis ADBC (ms) | PostgreSQL ADBC (ms) | ClickHouse Arrow (ms) |
|---|---:|---:|---:|---:|---:|
| Q1 | 4 | 8.011 | 3273.345 | 127.437 | 32.018 |
| Q2 | 44 | 6.849 | 418.490 | 23.800 | 28.863 |
| Q3 | 10 | 8.707 | 2577.558 | 41.628 | 25.662 |
| Q4 | 5 | 5.873 | 585.771 | 17.511 | 20.248 |
| Q5 | 5 | 11.971 | 2613.737 | 24.660 | 28.858 |
| Q6 | 1 | 2.727 | 149.425 | 21.254 | 15.393 |
| Q7 | 4 | 8.997 | 728.197 | 53.864 | 32.283 |
| Q8 | 2 | 9.504 | 1185.532 | 35.098 | 32.611 |
| Q9 | 175 | 17.767 | 4725.909 | 152.554 | 36.852 |
| Q10 | 20 | 11.745 | 2302.164 | 44.443 | 28.719 |
| Q11 | 2541 | 9.421 | 232.929 | 17.319 | 22.846 |
| Q12 | 2 | 6.647 | 875.128 | 25.720 | 24.149 |
| Q13 | 37 | 22.265 | 2250.250 | 82.773 | 20.162 |
| Q14 | 1 | 5.393 | 306.268 | 14.455 | 17.678 |
| Q15 | 1 | 4.898 | 159.466 | 18.736 | 28.908 |
| Q16 | 2762 | 9.521 | 777.029 | 46.370 | 16.423 |
| Q17 | 1 | 7.542 | 36.032 | 13.077 | 22.280 |
| Q18 | 5 | 11.205 | 2761.770 | 259.743 | 32.672 |
| Q19 | 1 | 6.801 | 182.214 | 5.677 | 33.425 |
| Q20 | 9 | 8.805 | 153.341 | 40.349 | 29.146 |
| Q21 | 47 | 12.821 | 2513.399 | 75.941 | 54.469 |
| Q22 | 7 | 9.054 | 1449.467 | 10.110 | 17.260 |

## TPCDS

No query records available.
