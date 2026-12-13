# PostgreSQL-inspired join predicates, witnesses, and grouped windows at SF 0.1

The baseline and candidate ran on three dedicated arm64 EC2 m7g.2xlarge hosts, one per suite. Each host ran its baseline first, then the candidate. Both phases used the direct Arrow driver with TLS and RESP3, Redis Software with verified active 4× QPF, and a 4 GiB no-eviction database. Redis and each comparison server used four vCPUs, with a separate four-vCPU client. Timed medians use three fully fetched, DuckDB-validated repetitions following one warm-up. Input and query manifests match within each suite. The client ran in the Redis container network namespace. Loading, correctness checks, and the PostgreSQL plan study ran outside the timed Redis sections.

Both phases use pinned source commits from before the independent release of driver PR #970 and module PR #32. The candidate measured driver PR #972 and module PR #33. The query-level JSON records the exact revisions, including the driver head before the follow-up witness pipeline byte cap and CI fixture guard. [Driver #972](https://github.com/redis/redis-adbc-driver/pull/972) · [Module #33](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/33)

Suite totals sum query medians in milliseconds. Each Redis pair has four validated executions in both phases. The PostgreSQL column sums medians only where all three runs validated, and shows the comparable query count in parentheses.

| Suite | Redis pairs | Baseline ms | Candidate ms | Change | PostgreSQL ms (queries) |
|---|---:|---:|---:|---:|---:|
| TPC-H | 22/22 | 4,764.50 | 4,026.66 | -15.5% | 1,106.76 (22) |
| TPC-DS | 99/99 | 45,600.49 | 44,981.84 | -1.4% | 35,448.43 (99) |
| SSB | 13/13 | 212.48 | 221.99 | +4.5% | 290.87 (13) |

## Selected queries and module execution

A receipt is shown when positive on all three timed trials. Counts are the minimum across those trials. The counters identify V5 plans, predicate pruning, correlated witnesses, and groups reduced before window execution. The candidate loaded the additional projections needed for these queries. Both phases used the same source data and SQL.

| Query | Baseline ms | Candidate ms | PostgreSQL ms | Rows | Module receipts |
|---|---:|---:|---:|---:|---|
| TPC-H Q21 | 1,326.64 | 864.16 | 66.15 | 47 | Witness pages (180), Witness reply bytes (616,225) |
| TPC-H Q12 | 427.94 | 33.49 | 24.53 | 2 | V5 joins (1), Column comparisons (2), Conditional sums (2), Probe pages pruned (150) |
| TPC-H Q1 | 63.14 | 112.36 | 128.71 | 4 | — |
| TPC-H Q2 | 382.64 | 385.24 | 23.69 | 44 | — |
| TPC-H Q9 | 73.65 | 104.21 | 146.03 | 175 | — |
| TPC-H Q3 | 47.85 | 39.20 | 41.36 | 10 | Probe pages pruned (82) |
| TPC-DS Q51 | 2,125.40 | 894.82 | 159.86 | 100 | Pre-window joins (2), Pre-window groups (63,840) |
| TPC-DS Q23 | 3,043.48 | 3,025.87 | 348.93 | 1 | — |
| TPC-DS Q75 | 2,345.14 | 2,338.73 | 151.31 | 23 | — |
| TPC-DS Q72 | 1,954.39 | 1,936.03 | 127.98 | 49 | — |
| TPC-DS Q77 | 625.01 | 1,056.69 | 26.48 | 10 | — |
| TPC-DS Q83 | 436.51 | 798.39 | 21.07 | 6 | — |
| SSB Q1.1 | 8.30 | 8.88 | 26.49 | 1 | — |
| SSB Q2.3 | 13.27 | 13.70 | 3.35 | 7 | — |
| SSB Q3.3 | 15.24 | 16.32 | 3.48 | 11 | — |
| SSB Q4.1 | 23.50 | 23.87 | 35.21 | 35 | — |

## Targeted row-scan IPC

Values are the median bytes recorded by the row-scan counter over the three timed trials.

| Query | Baseline bytes | Candidate bytes |
|---|---:|---:|
| TPC-H Q21 | 37,382,328 | 25,215,616 |
| TPC-H Q12 | 4,753,760 | 0 |
| TPC-H Q2 | 1,672,456 | 1,672,456 |
| TPC-DS Q51 | 30,442,440 | 0 |
| TPC-DS Q77 | 9,519,648 | 16,190,224 |
| TPC-DS Q83 | 7,997,664 | 15,965,880 |

Probe pruning also fired on TPC-H Q3. TPC-H Q1 and Q9 took longer on the candidate, and Q2 remained near its baseline. Changes to the loaded projections and code were measured together, leaving the source of the regressions unresolved.

TPC-DS Q77 and Q83 had the largest regressions in the suite. Both recorded more row-scan IPC and more compute pages. The paired timing measures the combined code and projection changes.

SSB's existing module plans validated all 13 queries in both phases. The SSB run used the existing module paths.

## General module compute coverage

| Suite | Baseline | Candidate |
|---|---:|---:|
| TPC-H | 17/22 | 18/22 |
| TPC-DS | 89/99 | 89/99 |
| SSB | 13/13 | 13/13 |

The source export verifies general module compute across the warm-up and all three timed trials. The query-level JSON lists each qualifying query.


EC2 confirmed termination for all benchmark hosts. The results JSON records the elapsed instance-time upper bounds.


## PostgreSQL execution plans

PostgreSQL 18.7 used B-tree indexes on key and date columns and analyzed each table during loading. After timed runs, EXPLAIN ANALYZE and BUFFERS captured each selected query with default planning and with parallel workers disabled. These measurements instrument server execution. The table above uses independent full-fetch timings.

| Query | Default ms | Serial ms | Workers launched |
|---|---:|---:|---:|
| TPC-H Q12 | 42.23 | 54.61 | 1 |
| TPC-H Q21 | 73.88 | 68.71 | 0 |
| TPC-DS Q51 | 215.59 | 262.63 | 2 |
| TPC-DS Q75 | 234.88 | 226.59 | 0 |
| SSB Q1.1 | 28.43 | 57.63 | 2 |
| SSB Q3.3 | 2.85 | 2.43 | 0 |

PostgreSQL plans joins, restrictions and grouping together. A simple derived SELECT can be pulled up into the parent plan, and an Append can feed several independent branches into grouping. EXPLAIN gives actual rows, loops and buffer usage for each operator.

TPC-H Q12 uses a receipt-date bitmap index, a parallel hash join, and partial aggregation. For Q21, PostgreSQL filters down to the selected nation and uses indexed nested-loop semi- and anti-joins on lineitem order keys. Arrow's witness summaries eliminate many of the inner row fetches. Its outer join still records about 25.2 MB of row-scan IPC.

In TPC-DS Q51, PostgreSQL reduces both inputs to 14,015 and 49,825 groups before their WindowAgg nodes. A full merge join combines those sorted inputs, and the outer window works over 61,232 intermediate rows. The Arrow candidate reduces the same 63,840 input groups in the module and keeps window evaluation in the driver.

The Redis candidate computes correlated inequality witnesses on immutable projections, evaluates exact column comparisons and conditional sums inside joins, groups fixed-width inputs before window evaluation, and filters probe pages using stored predicate bounds.

[PostgreSQL EXPLAIN](https://www.postgresql.org/docs/18/using-explain.html) · [Planner statistics](https://www.postgresql.org/docs/18/planner-stats.html) · [Parallel plans](https://www.postgresql.org/docs/18/parallel-plans.html)

The query-level JSON includes row-scan IPC bytes, rows and request time. Server-compute responses can add bytes beyond the row-scan counter.

[Query-level timings, result counts, and receipts](results.json)
