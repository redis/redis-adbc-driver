# PostgreSQL-inspired reductions and join bounds at SF 0.1

The baseline and candidate ran on three dedicated arm64 EC2 hosts, one per suite. Each host ran its baseline first, then the candidate. Both phases used the direct Arrow driver with TLS and RESP3, Redis Software with verified active 4× QPF, and a 4 GiB no-eviction database. Redis and each comparison server used four vCPUs, with a separate four-vCPU client. Timed medians use three fully fetched, DuckDB-validated repetitions following one warm-up. Input and query manifests match within each suite. The client ran in the Redis container network namespace. Loading, correctness checks, and the PostgreSQL plan study ran outside the timed Redis sections.

Suite totals sum query medians in milliseconds. Each Redis pair has four validated executions in both phases. The PostgreSQL column sums medians only where all three runs validated, and shows the comparable query count in parentheses.

| Suite | Redis pairs | Baseline ms | Candidate ms | Change | PostgreSQL ms (queries) |
|---|---:|---:|---:|---:|---:|
| TPC-H | 22/22 | 11,426.11 | 9,875.93 | -13.6% | 1,152.26 (22) |
| TPC-DS | 99/99 | 49,392.96 | 49,428.17 | +0.1% | 35,441.73 (99) |
| SSB | 13/13 | 268.91 | 252.32 | -6.2% | 294.67 (13) |

## Selected queries and module execution

A receipt is shown when positive on all three timed trials. Counts are the minimum across those trials. The counters distinguish filtered group-count pages, join bounds, and cached text-filter page pairs.

| Query | Baseline ms | Candidate ms | PostgreSQL ms | Rows | Module receipts |
|---|---:|---:|---:|---:|---|
| TPC-H Q3 | 57.73 | 55.35 | 42.18 | 10 | Build dictionaries with cached filters (2) |
| TPC-H Q13 | 1,640.84 | 154.08 | 85.15 | 37 | Filtered grouped count pages (28) |
| TPC-H Q18 | 43.17 | 42.78 | 251.10 | 5 | — |
| TPC-DS Q24 | 31.95 | 31.78 | 2.53 | 0 | — |
| TPC-DS Q42 | 9.37 | 8.24 | 18.01 | 4 | — |
| TPC-DS Q64 | 2,556.46 | 2,562.43 | 135.60 | 0 | — |
| TPC-DS Q72 | 2,055.61 | 1,932.65 | 126.31 | 49 | Exact streamed join bounds (2) |
| SSB Q2.1 | 29.74 | 27.92 | 30.69 | 280 | Build dictionaries with cached filters (4) |
| SSB Q2.2 | 21.23 | 20.09 | 16.01 | 56 | Build dictionaries with cached filters (1) |
| SSB Q4.1 | 30.42 | 28.81 | 35.24 | 35 | Build dictionaries with cached filters (5) |
| SSB Q4.2 | 29.24 | 27.09 | 35.32 | 100 | Build dictionaries with cached filters (5) |
| SSB Q2.3 | 17.21 | 16.03 | 3.43 | 7 | Build dictionaries with cached filters (1) |
| SSB Q3.1 | 35.28 | 33.14 | 34.75 | 150 | Build dictionaries with cached filters (2) |
| SSB Q3.2 | 30.65 | 27.13 | 24.80 | 343 | Build dictionaries with cached filters (2) |
| SSB Q3.3 | 20.44 | 17.92 | 3.58 | 11 | Build dictionaries with cached filters (3) |
| SSB Q4.3 | 21.48 | 21.64 | 27.46 | 64 | Build dictionaries with cached filters (5) |

## General module compute coverage

| Suite | Baseline | Candidate |
|---|---:|---:|
| TPC-H | 16/22 | 17/22 |
| TPC-DS | 89/99 | 89/99 |
| SSB | 13/13 | 13/13 |

The source export verifies general module compute across the warm-up and all three timed trials. The query-level JSON lists each qualifying query.


## PostgreSQL execution plans

PostgreSQL 18.7 used B-tree indexes on key and date columns and analyzed each table during loading. After timed runs, EXPLAIN ANALYZE and BUFFERS captured each selected query with default planning and with parallel workers disabled. These measurements instrument server execution. The table above uses independent full-fetch timings.

| Query | Default ms | Serial ms | Workers launched |
|---|---:|---:|---:|
| TPC-H Q3 | 49.38 | 66.78 | 1 |
| TPC-H Q13 | 110.52 | 111.00 | 0 |
| TPC-DS Q64 | 37.44 | 55.51 | 2 |
| TPC-DS Q72 | 100.57 | 179.88 | 1 |
| SSB Q2.2 | 19.24 | 16.12 | 0 |
| SSB Q4.1 | 53.50 | 123.16 | 2 |

PostgreSQL evaluates the Q13 text filter and both aggregate levels inside one process. For Q72 it limits large inputs with indexed nested loops, while Q64 uses selective lookups before most of the downstream join work. The SSB Q4.1 plan combines partial aggregates across workers.

The driver and module add filtered grouped counts inside Redis, wider bounded text projections, exact necessary join bounds, dictionary-level predicate evaluation, and final batched projection after ranking pinned top-N rows. The top-N case is covered by a separate integration fixture.

[PostgreSQL EXPLAIN](https://www.postgresql.org/docs/18/using-explain.html) · [Planner statistics](https://www.postgresql.org/docs/18/planner-stats.html) · [Parallel plans](https://www.postgresql.org/docs/18/parallel-plans.html)

The query-level JSON includes module IPC byte counts where receipts were present. Suite totals sum end-to-end full-fetch medians.

[Query-level timings, result counts, and receipts](results.json)

## Wire reduction

| Query | Prior IPC | Candidate IPC | Change |
|---|---:|---:|---:|
| TPC-H Q13 | 30.47 MB | 2.47 MB | -91.9% |
| TPC-DS Q72 | 74.25 MB | 62.61 MB | -15.7% |

TPC-H Q13 completed 28 grouped-count pages on every timed execution. TPC-DS Q72 recorded two new inequality bounds on every timed execution and retained all 49 validated rows. Nine SSB queries reused build-side dictionary filter decisions in every timed execution.

The candidate added inventory and bounded order-comment projections. The pinned query and data manifests match. The results describe the tested source commits in the query-level JSON. Independent changes merged into the source repositories during this study.

The Go driver unit suite passed. A focused integration run on Redis Software with verified 4× QPF covered grouped counts, inequality bounds, and the pinned top-N projection. The locked ARM64 Rust suite passed 24 tests.

All three dedicated instances reached terminated state. Their combined lifetime was bounded by 66.02 instance-minutes, approximately $0.37 at public on-demand compute and root-volume storage rates.
