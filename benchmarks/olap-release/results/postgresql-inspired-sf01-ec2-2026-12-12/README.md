# PostgreSQL-inspired Arrow query execution at SF 0.1

The baseline and candidate ran on three dedicated arm64 EC2 hosts, one per suite. Each host ran its baseline first, then the candidate. Both phases used the direct Arrow driver with TLS and RESP3, Redis Software with verified active 4× QPF, and a 4 GiB no-eviction database. Redis and each comparison server used four vCPUs, with a separate four-vCPU client. Timed medians use three fully fetched, DuckDB-validated repetitions following one warm-up. Input and query manifests match within each suite. The client ran in the Redis container network namespace. Loading, correctness checks, and the PostgreSQL plan study ran outside the timed Redis sections.

Suite totals sum query medians in milliseconds. Each Redis pair has four validated executions in both phases. The PostgreSQL column sums medians only where all three runs validated, and shows the comparable query count in parentheses.

| Suite | Redis pairs | Baseline ms | Candidate ms | Change | PostgreSQL ms (queries) |
|---|---:|---:|---:|---:|---:|
| TPC-H | 22/22 | 11,425.94 | 11,317.61 | -0.9% | 1,157.23 (22) |
| TPC-DS | 99/99 | 49,931.13 | 49,873.29 | -0.1% | 35,374.41 (99) |
| SSB | 13/13 | 689.99 | 258.72 | -62.5% | 296.37 (13) |

## Selected queries and module execution

A receipt is shown when positive on all three timed trials. Counts are the minimum across those trials. Index and parallel counts are pages and batches. Memoization counts are cache hits.

| Query | Baseline ms | Candidate ms | PostgreSQL ms | Rows | Module receipts |
|---|---:|---:|---:|---:|---|
| TPC-H Q3 | 70.93 | 57.27 | 42.22 | 10 | Join memoization (1,128), Parallel probe reduction (22), Multiway module join (1) |
| TPC-H Q13 | 1,633.33 | 1,635.79 | 83.87 | 37 | — |
| TPC-H Q18 | 42.96 | 43.15 | 250.41 | 5 | — |
| TPC-DS Q24 | 31.90 | 32.04 | 2.47 | 0 | — |
| TPC-DS Q42 | 9.74 | 9.03 | 18.14 | 4 | Sparse position index (3), Join memoization (282), Parallel probe reduction (1), Multiway module join (1) |
| TPC-DS Q64 | 2,628.97 | 2,606.76 | 133.99 | 0 | — |
| TPC-DS Q72 | 2,064.85 | 2,079.82 | 133.59 | 49 | — |
| SSB Q2.1 | 46.21 | 28.32 | 30.78 | 280 | Sparse position index (70), Join memoization (4,827), Parallel probe reduction (18), Multiway module join (1) |
| SSB Q2.2 | 47.56 | 19.93 | 16.30 | 56 | Sparse position index (73), Join memoization (8,210), Parallel probe reduction (18), Multiway module join (1) |
| SSB Q4.1 | 181.42 | 29.34 | 35.45 | 35 | Sparse position index (70), Join memoization (136,751), Parallel probe reduction (18), Multiway module join (1) |
| SSB Q4.2 | 162.55 | 27.17 | 34.84 | 100 | Sparse position index (70), Join memoization (136,685), Parallel probe reduction (18), Multiway module join (1) |
| SSB Q1.3 | 5.59 | 5.72 | 26.28 | 1 | Sparse position index (1) |
| SSB Q2.3 | 29.62 | 16.40 | 3.47 | 7 | Sparse position index (73), Join memoization (91), Parallel probe reduction (18), Multiway module join (1) |
| SSB Q3.1 | 49.01 | 34.26 | 35.42 | 150 | Sparse position index (29), Join memoization (376,696), Parallel probe reduction (18), Multiway module join (1) |
| SSB Q3.2 | 37.76 | 28.68 | 24.91 | 343 | Sparse position index (34), Join memoization (249,275), Parallel probe reduction (18), Multiway module join (1) |
| SSB Q3.3 | 48.88 | 20.56 | 3.64 | 11 | Sparse position index (52), Join memoization (130,651), Parallel probe reduction (18), Multiway module join (1) |
| SSB Q4.3 | 51.35 | 21.31 | 27.75 | 64 | Sparse position index (74), Join memoization (1,039), Parallel probe reduction (18), Multiway module join (1) |
| SSB Q1.1 | 12.27 | 9.37 | 27.37 | 1 | Join memoization (97,899), Parallel probe reduction (3) |
| SSB Q1.2 | 6.09 | 5.96 | 26.52 | 1 | Join memoization (16,319) |

## General module compute coverage

| Suite | Baseline | Candidate |
|---|---:|---:|
| TPC-H | 16/22 | 16/22 |
| TPC-DS | 89/99 | 89/99 |
| SSB | 13/13 | 13/13 |

The source export verifies general module compute across the warm-up and all three timed trials. The query-level JSON lists each qualifying query.


## PostgreSQL execution plans

PostgreSQL 18.7 used B-tree indexes on key and date columns and analyzed each table during loading. After timed runs, EXPLAIN ANALYZE and BUFFERS captured each selected query with default planning and with parallel workers disabled. These measurements instrument server execution. The table above uses independent full-fetch timings.

| Query | Default ms | Serial ms | Workers launched |
|---|---:|---:|---:|
| TPC-H Q3 | 49.09 | 67.14 | 1 |
| TPC-H Q13 | 110.26 | 112.15 | 0 |
| TPC-DS Q64 | 38.58 | 55.55 | 2 |
| TPC-DS Q72 | 102.97 | 177.93 | 1 |
| SSB Q2.2 | 18.83 | 15.99 | 0 |
| SSB Q4.1 | 53.34 | 123.08 | 2 |

Q2.2 used part-key bitmap probes and reused 4,364 supplier lookups. Q4.1 performed partial aggregation with two workers. Q3 selected order-key access and a top-N heap. Q13 used a hash LEFT join to aggregate in the PostgreSQL process. Redis still transferred around 30 MB of Arrow IPC on Q13.

The five Redis changes add sparse fact row access, parallel probe reduction, adaptive memoization, common-value costing, and bounded top-N scratch reuse. The driver also keeps supported same-column membership predicates in the module, which accounts for much of the Q4.1 and Q4.2 improvement.

[PostgreSQL EXPLAIN](https://www.postgresql.org/docs/18/using-explain.html) · [Planner statistics](https://www.postgresql.org/docs/18/planner-stats.html) · [Parallel plans](https://www.postgresql.org/docs/18/parallel-plans.html)

An in-memory Go benchmark isolated the top-N change with 4,096 groups and LIMIT 10. The median of five runs fell from 5.47 ms to 4.72 ms. Allocated bytes fell from 14.41 MB to 8.25 MB per execution.

[Query-level timings, result counts, and receipts](results.json)

All 134 queries validated in each Redis phase. The canonical TPC-DS Q24 fixture returned zero rows in Redis and the other three engines. TPC-DS Q42 used the new indexed module probe. Q64 and Q72 remained on other execution paths, which accounts for a substantial part of the remaining gap to PostgreSQL.

All three dedicated instances reached terminated state after result and plan collection. The conservative bound was 63.35 instance-minutes in total, approximately $0.36 at public on-demand rates for compute and the 100 GiB gp3 root volumes.
