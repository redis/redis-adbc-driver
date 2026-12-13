# PostgreSQL-inspired join execution and membership at SF 0.1

The baseline and candidate ran on three dedicated arm64 EC2 hosts, one per suite. Each host ran its baseline first, then the candidate. Both phases used the direct Arrow driver with TLS and RESP3, Redis Software with verified active 4× QPF, and a 4 GiB no-eviction database. Redis and each comparison server used four vCPUs, with a separate four-vCPU client. Timed medians use three fully fetched, DuckDB-validated repetitions following one warm-up. Input and query manifests match within each suite. The client ran in the Redis container network namespace. Loading, correctness checks, and the PostgreSQL plan study ran outside the timed Redis sections.

Suite totals sum query medians in milliseconds. Each Redis pair has four validated executions in both phases. The PostgreSQL column sums medians only where all three runs validated, and shows the comparable query count in parentheses.

| Suite | Redis pairs | Baseline ms | Candidate ms | Change | PostgreSQL ms (queries) |
|---|---:|---:|---:|---:|---:|
| TPC-H | 22/22 | 9,703.22 | 7,533.99 | -22.4% | 1,130.72 (22) |
| TPC-DS | 99/99 | 50,739.60 | 48,226.00 | -5.0% | 35,654.52 (99) |
| SSB | 13/13 | 257.89 | 258.31 | +0.2% | 298.76 (13) |

## Selected queries and module execution

A receipt is shown when positive on all three timed trials. Counts are the minimum across those trials. The counters distinguish V3 join plans, build pages skipped, empty join proofs, membership bitmap pages and payload bytes, and sparse indexed pages.

| Query | Baseline ms | Candidate ms | PostgreSQL ms | Rows | Module receipts |
|---|---:|---:|---:|---:|---|
| TPC-H Q5 | 1,937.04 | 43.12 | 24.02 | 5 | V3 projected join (1), Build pages pruned (23) |
| TPC-H Q22 | 681.29 | 371.38 | 9.74 | 7 | Membership pages (28), Membership payload bytes (7,500) |
| TPC-H Q3 | 52.19 | 52.98 | 42.09 | 10 | Build pages pruned (14) |
| TPC-H Q13 | 152.25 | 152.71 | 83.90 | 37 | — |
| TPC-DS Q64 | 2,665.48 | 31.93 | 138.06 | 0 | Empty join proofs (1) |
| TPC-DS Q72 | 2,023.37 | 2,013.32 | 137.03 | 49 | — |
| TPC-DS Q23 | 3,077.97 | 3,113.77 | 358.73 | 1 | — |
| TPC-DS Q75 | 2,415.04 | 2,412.23 | 158.48 | 23 | — |
| TPC-DS Q42 | 8.89 | 8.80 | 18.83 | 4 | Sparse indexed join pages (3) |
| SSB Q2.3 | 17.00 | 16.97 | 3.50 | 7 | Sparse indexed join pages (73) |
| SSB Q3.3 | 17.83 | 18.54 | 3.69 | 11 | Sparse indexed join pages (52) |
| SSB Q4.1 | 29.26 | 28.08 | 35.94 | 35 | Sparse indexed join pages (70) |
| SSB Q4.2 | 27.52 | 27.98 | 35.03 | 100 | Sparse indexed join pages (70) |
| SSB Q1.3 | 5.73 | 5.87 | 26.33 | 1 | Sparse indexed join pages (1) |
| SSB Q2.1 | 28.36 | 29.69 | 30.52 | 280 | Sparse indexed join pages (70) |
| SSB Q2.2 | 22.64 | 21.39 | 16.32 | 56 | Sparse indexed join pages (73) |
| SSB Q3.1 | 34.18 | 32.66 | 35.21 | 150 | Sparse indexed join pages (29) |
| SSB Q3.2 | 26.76 | 28.43 | 24.89 | 343 | Sparse indexed join pages (34) |
| SSB Q4.3 | 21.12 | 21.39 | 27.77 | 64 | Sparse indexed join pages (74) |

## General module compute coverage

| Suite | Baseline | Candidate |
|---|---:|---:|
| TPC-H | 17/22 | 17/22 |
| TPC-DS | 89/99 | 88/99 |
| SSB | 13/13 | 13/13 |

The source export verifies general module compute across the warm-up and all three timed trials. The query-level JSON lists each qualifying query.


## PostgreSQL execution plans

PostgreSQL 18.7 used B-tree indexes on key and date columns and analyzed each table during loading. After timed runs, EXPLAIN ANALYZE and BUFFERS captured each selected query with default planning and with parallel workers disabled. These measurements instrument server execution. The table above uses independent full-fetch timings.

| Query | Default ms | Serial ms | Workers launched |
|---|---:|---:|---:|
| TPC-H Q5 | 29.05 | 31.43 | 1 |
| TPC-H Q22 | 9.76 | 9.49 | 0 |
| TPC-DS Q64 | 38.68 | 57.02 | 2 |
| TPC-DS Q72 | 106.02 | 191.81 | 1 |
| SSB Q2.3 | 3.21 | 2.26 | 0 |
| SSB Q3.3 | 4.18 | 2.78 | 0 |

PostgreSQL can choose indexed nested loops or a hash join to avoid materializing large intermediates. The selected plans show where those strategies help Q5, Q22, Q64, Q72 and SSB selective joins.

The driver and module add six-relation pushdown, exact build-page pruning, early empty-input proofs before CTE materialization, exact projected membership bitmaps, and reuse of matches already located by sparse postings.

[PostgreSQL EXPLAIN](https://www.postgresql.org/docs/18/using-explain.html) · [Planner statistics](https://www.postgresql.org/docs/18/planner-stats.html) · [Parallel plans](https://www.postgresql.org/docs/18/parallel-plans.html)

The query-level JSON includes row-scan IPC counters and separate membership bitmap payload sizes. The row-scan counter omits some server-compute response payloads. Suite totals sum end-to-end full-fetch medians.

[Query-level timings, result counts, and receipts](results.json)

## Notes from the plans and execution receipts

PostgreSQL Q5 used a bitmap scan on the orders date index and 4,707 indexed lineitem probes in the captured instrumented plan. For Q22 it used an index-only scan on orders customer keys during the anti-join. PostgreSQL Q64 rejected the empty item input before most join operators ran. SSB Q2.3 and Q3.3 also used bitmap and index probes into their selected inputs.

V3 expands projected joins to six relations. The build-page proof removes pages whose bounds cannot satisfy the predicates. Sparse scans carry the exact chain found in the postings so the probe does not repeat the same lookup.

| Query | Prior row-scan IPC | Candidate row-scan IPC | Candidate keyset payload |
|---|---:|---:|---:|
| TPC-H Q22 | 11.88 MB | 3.05 MB | 7,500 B |
| TPC-DS Q64 | 64.74 MB | 0.00 MB | 0 B |

The timed builds and input manifests are pinned in the evidence. The candidate explicitly projects supplier, nation, and region for TPC-H. Local Redis Software at verified 4× QPF passed focused driver tests for six-way joins, empty CTE handling, and integer EXISTS/NOT EXISTS. The full Go unit binary, eight EC2 runner unit tests, and 28 locked Linux arm64 Rust tests passed.

All three dedicated instances reached terminated state. Their combined lifetime was bounded by 63.34 instance-minutes, approximately USD 0.36 at public on-demand compute and root-volume rates.

The EC2 candidate was pinned before the later merge of the independent join-pipelining PR into the review branch. Focused Redis Software regression tests on the merge-resolution commit verified both the original candidate paths and the pipelined path.
