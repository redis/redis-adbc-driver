# OLTP inserts and point reads

[Main performance comparisons](../README.md#performance-benchmarks).

This report covers individual insert transactions and point reads across live,
unmanaged and managed Arrow, a native Redis client, and PostgreSQL. Missing
measurements are explicit. Batched append and COPY results are reported under
[bulk ingestion](../README.md#bulk-ingestion).

The point-read study used task-exclusive ARM64 EC2 `m7g.2xlarge` hosts, Redis
Software 8.8.0 RAM with active, verified **4× QPF**, and PostgreSQL 18.7.

| Workload | Live Arrow | Unmanaged Arrow | Managed Arrow | Native Redis client | PostgreSQL |
|---|---|---|---|---|---|
| [OLTP inserts](#oltp-inserts), individual transactions | Not measured | Not measured | Not measured | Not measured | Not measured |
| [OLTP point reads](#oltp-point-reads) | Measured | Measured | Measured | HMGET | Prepared/unprepared |

## OLTP inserts

Individual insert transactions are **not measured** across these five paths.
The available batched append and COPY comparisons appear under
[bulk ingestion](../README.md#bulk-ingestion).

## OLTP point reads

For warm three-field lookups, the native Redis client had the lowest latency.
ADBC includes SQL execution and a complete typed fetch; native `HMGET` returns
the requested HASH fields directly.

| Direct request path | p50 (µs) | p95 (µs) |
|---|---:|---:|
| Redis Arrow ADBC, live | 430.2 | 609.9 |
| Redis Arrow ADBC, managed | 498.8 | 646.9 |
| Redis Arrow ADBC, unmanaged | 527.0 | 684.7 |
| Redis `HMGET` (redis-py 8.2.0 + hiredis 3.5.0) | 52.4 | 67.2 |
| PostgreSQL prepared (psycopg 3.3.9) | 62.1 | 77.9 |
| PostgreSQL unprepared (psycopg 3.3.9) | 87.1 | 108.4 |

The December 14 study pooled **6,912 reads per path across 12 interleaved trials**
on 1,000 rows, fetching two integers and a string and checking every value.
PostgreSQL used a primary-key index scan. Clients used plain TCP on the same
Docker bridge, with separate four-CPU sets for clients and servers.

Live Arrow retained its registration guard and Search index check.
Managed/unmanaged Arrow used experimental builds returning IPC inside the atomic
snapshot read; receipts and shard counters verified execution.
[Methodology and reproduction](table-modes/oltp-point-latency.md#reproduce) ·
[Earlier local proxy control](https://github.com/redis/redis-adbc-driver/blob/f043fa095c1ed67348b21122acc7023667157bc6/README.md#oltp-point-reads).
