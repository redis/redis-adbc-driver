# Historical ingestion across all table modes — December 8

[Main performance comparisons](../README.md#bulk-ingestion).

This table retains the original table-mode comparison: 10,000 rows with 105 data
columns plus an ordinal, in ten 1,000-row batches. Values are medians of three
measured trials after one warmup. Write acknowledgment includes conversion and
submission; SQL visibility extends through a count on a separate connection,
with Redis Search readiness or PostgreSQL commit completed.

| Direct write path | Write acknowledged (s) | SQL visibility (s) |
|---|---:|---:|
| Redis Arrow ADBC, live | 2.318 | 2.644 |
| Redis Arrow ADBC, managed | 5.159 | 5.224 |
| Redis Arrow ADBC, unmanaged | 2.199 | 2.221 |
| Redis client, pipelined `HSET` | 3.978 | 4.001 |
| PostgreSQL `COPY FROM STDIN` | 0.708 | 0.709 |

Redis persistence was **disabled**. PostgreSQL used a logged table with a primary
key, an ordinal index and synchronous commits. Managed append includes snapshot
publication. Every stored value was checked outside timing, and shard counters
confirmed packed HASH writes for live/unmanaged append.
[Original fixture, clients and timing boundaries](table-modes/slide4-live-ec2-2026-12-08/README.md#fixtures-validation-and-timing-boundaries).
