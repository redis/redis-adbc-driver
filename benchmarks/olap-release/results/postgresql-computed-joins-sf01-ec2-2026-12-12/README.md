# PostgreSQL-inspired computed joins at SF 0.1

The baseline and candidate ran on three dedicated arm64 EC2 m7g.2xlarge hosts, one per suite. Each host ran its baseline first, then the candidate. Both phases used the direct Arrow driver with TLS and RESP3, Redis Software with verified active 4× QPF, and a 4 GiB no-eviction database. Redis and each comparison server used four vCPUs, with a separate four-vCPU client. Timed medians use three fully fetched, DuckDB-validated repetitions following one warm-up. Input and query manifests match within each suite. The client ran in the Redis container network namespace. Loading, correctness checks, and the PostgreSQL plan study ran outside the timed Redis sections.

The candidate pinned the head of driver PR #969 and module PR #31 when the runs started. The query-level JSON records those exact commits and the Redis Software capabilities for each host. Driver PR #968 and the module build cache from PR #30 were published separately during the study. The measurements use the pinned candidate and baseline revisions. [Driver #969](https://github.com/redis/redis-adbc-driver/pull/969) · [Module #31](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/31)

Suite totals sum query medians in milliseconds. Each Redis pair has four validated executions in both phases. The PostgreSQL column sums medians only where all three runs validated, and shows the comparable query count in parentheses.

| Suite | Redis pairs | Baseline ms | Candidate ms | Change | PostgreSQL ms (queries) |
|---|---:|---:|---:|---:|---:|
| TPC-H | 22/22 | 7,664.96 | 4,926.72 | -35.7% | 1,160.59 (22) |
| TPC-DS | 99/99 | 47,248.74 | 45,656.32 | -3.4% | 35,327.15 (99) |
| SSB | 13/13 | 210.53 | 210.78 | +0.1% | 282.16 (13) |

## Selected queries and module execution

A receipt is shown when positive on all three timed trials. Counts are the minimum across those trials. The counters identify V4 join plans, folded derived joins and branch-local aggregate reductions. The candidate loaded the additional projections needed for these queries. Both phases used the same source data and SQL.

| Query | Baseline ms | Candidate ms | PostgreSQL ms | Rows | Module receipts |
|---|---:|---:|---:|---:|---|
| TPC-H Q9 | 1,829.07 | 76.69 | 156.15 | 175 | V4 computed join (1), Folded derived join (1) |
| TPC-H Q10 | 1,263.68 | 70.70 | 48.95 | 20 | V4 computed join (1) |
| TPC-H Q2 | 168.85 | 405.13 | 25.69 | 44 | — |
| TPC-H Q1 | 63.62 | 63.82 | 132.23 | 4 | — |
| TPC-H Q5 | 41.70 | 42.00 | 25.04 | 5 | — |
| TPC-DS Q76 | 1,619.92 | 59.99 | 25.99 | 100 | Reduced UNION ALL branch (3) |
| TPC-DS Q23 | 3,033.01 | 3,034.68 | 351.13 | 1 | — |
| TPC-DS Q24 | 31.73 | 32.64 | 2.68 | 0 | — |
| TPC-DS Q72 | 1,944.56 | 1,955.13 | 131.14 | 49 | — |
| SSB Q2.3 | 13.49 | 13.19 | 2.86 | 7 | — |
| SSB Q3.3 | 15.19 | 14.85 | 2.75 | 11 | — |
| SSB Q4.1 | 22.87 | 22.94 | 34.18 | 35 | — |
| SSB Q4.2 | 21.85 | 21.97 | 33.37 | 100 | — |

## Targeted row-scan IPC

Values are the median bytes recorded by the row-scan counter over the three timed trials.

| Query | Baseline bytes | Candidate bytes |
|---|---:|---:|
| TPC-H Q9 | 42,308,152 | 0 |
| TPC-H Q10 | 9,621,720 | 0 |
| TPC-H Q2 | 401,384 | 1,672,456 |
| TPC-DS Q76 | 34,512,208 | 0 |

TPC-H Q2 took longer and recorded more row-scan IPC and rows. Its receipts show row scans. Both the code and the loaded projections changed in this run, leaving the cause of the regression unresolved.

## General module compute coverage

| Suite | Baseline | Candidate |
|---|---:|---:|
| TPC-H | 17/22 | 17/22 |
| TPC-DS | 88/99 | 89/99 |
| SSB | 13/13 | 13/13 |

The source export verifies general module compute across the warm-up and all three timed trials. The query-level JSON lists each qualifying query.


EC2 confirmed termination for all benchmark hosts. The results JSON records the elapsed instance-time upper bounds.


## PostgreSQL execution plans

PostgreSQL 18.7 used B-tree indexes on key and date columns and analyzed each table during loading. After timed runs, EXPLAIN ANALYZE and BUFFERS captured each selected query with default planning and with parallel workers disabled. These measurements instrument server execution. The table above uses independent full-fetch timings.

| Query | Default ms | Serial ms | Workers launched |
|---|---:|---:|---:|
| TPC-H Q9 | 180.71 | 278.00 | 1 |
| TPC-H Q10 | 57.65 | 113.64 | 2 |
| TPC-DS Q23 | 476.14 | 623.74 | 4 |
| TPC-DS Q76 | 33.45 | 32.26 | 0 |
| SSB Q2.3 | 3.20 | 2.05 | 0 |
| SSB Q3.3 | 4.00 | 2.36 | 0 |

PostgreSQL plans joins, restrictions and grouping together. A simple derived SELECT can be pulled up into the parent plan, and an Append can feed several independent branches into grouping. EXPLAIN gives actual rows, loops and buffer usage for each operator.

TPC-H Q9's PostgreSQL plan applies the name filter at the part scan, uses hash joins and index-driven nested loops, then sorts and groups 32,160 matched rows. Its default plan launched one worker. Q10 uses a bitmap index for the order date, filters lineitem early, and uses three hash joins with two workers before grouping.

TPC-DS Q76 uses indexed and bitmap scans, memoizes a nested-loop lookup, and feeds three joined branches through Append into one aggregate. Its default plan used zero parallel workers. Q23 combines hash joins, indexed lookups and materialization for reused inputs.

The Redis candidate folds safe derived projections, filters dictionary-backed text before joining, groups epoch-day values by Gregorian year, supports wider grouping with exact decimal keys, and merges branch-local partial groups for decomposable UNION ALL aggregates.

[PostgreSQL EXPLAIN](https://www.postgresql.org/docs/18/using-explain.html) · [Planner statistics](https://www.postgresql.org/docs/18/planner-stats.html) · [Parallel plans](https://www.postgresql.org/docs/18/parallel-plans.html)

The query-level JSON includes row-scan IPC bytes, rows and request time. Server-compute responses can add bytes beyond the row-scan counter.

[Query-level timings, result counts, and receipts](results.json)
