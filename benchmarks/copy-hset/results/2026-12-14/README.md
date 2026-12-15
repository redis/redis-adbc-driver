# Matched native ingestion comparison — December 14, 2026

10,000 rows × 105 columns; seven measured trials per cell after one warmup. The primary table uses 128 rows per transaction/command group on both engines. Values below are median seconds through durable acknowledgment and index readiness. Client conversion is included. Setup, connection startup and full validation are excluded.

| Path, 128 rows/group | No secondary indexes | All fields indexed before load |
|---|---:|---:|
| PostgreSQL COPY | 0.497 | 2.496 |
| Redis HSET pipeline | 7.823 | 9.360 |
| Redis HSET MULTI/EXEC | 3.856 | 5.253 |
| Redis ARROW.HINSERT | 1.587 | 2.945 |
| Redis ARROW.INGEST HASH | 1.602 | 2.946 |

PostgreSQL retains its primary-key index in the first column of results; Redis retains its key dictionary. The indexed control uses PostgreSQL B-trees and Redis Search NUMERIC/TAG indexes on the same fields. These are comparable query capabilities, with different physical structures and error/rollback semantics.

## Preencoded control

Row payloads are prepared before timing on both sides. Redis data-command RESP framing is also prebuilt; psycopg still constructs COPY/control protocol messages. These diagnose client encoding, not engine-only time. The same indexes, durable policy and full validation apply.

| Path, 128 rows/group | No secondary indexes | All fields indexed before load |
|---|---:|---:|
| PostgreSQL COPY | 0.350 | 2.397 |
| Redis HSET pipeline | 5.432 | 6.958 |
| Redis HSET MULTI/EXEC | 1.530 | 2.927 |
| Redis ARROW.HINSERT | 1.046 | 2.381 |
| Redis ARROW.INGEST HASH | 1.151 | 2.477 |

## Batch sizes

| Path | Rows/group | No secondary indexes, typed (s) | Indexed, typed (s) |
|---|---:|---:|---:|
| COPY | 1,000 | 0.302 | 2.300 |
| HSET pipeline | 1,000 | 7.492 | 8.998 |
| HSET MULTI/EXEC | 1,000 | 3.502 | 4.873 |
| COPY | 10,000 | 0.298 | 2.144 |
| HSET pipeline | 10,000 | 7.471 | 8.985 |
| HSET MULTI/EXEC | 10,000 | 3.505 | 4.891 |

The 1,000/10,000-row COPY and plain HSET controls are the earlier frozen baseline. MULTI/EXEC and the 128-row comparisons are supplemental runs after loading the module. The 128-row table compares paths in the same supplemental server configuration.

## Evidence and limits

- 352 complete validated trials: 308 measured and 44 warmups. All cells and exact samples are in [summary.json](summary.json).
- Two task-exclusive m7g.2xlarge hosts with matched CPU, memory, encrypted gp3 storage and verified TLS transport. See [infrastructure](infrastructure.json) and the [methodology](../../README.md).
- PostgreSQL logged tables use fsync/synchronous_commit/full_page_writes; Redis Software RAM uses AOF every write, one primary/no replica, and verified active 4× QPF.
- The [COPY execution analysis](../../postgresql-copy-execution.md) and separate WAL/syscall diagnostics explain batch boundaries without using profiled timings as benchmark medians.
- The [guarded Arrow experiment](../../prototypes/README.md) passed its safety checks but was 6.6% slower in the isolated staged-write phase. Its patches are archived; production source is unchanged from the pulled main revisions.
- This is one client, one primary and one wide, non-NULL fixture. Native transaction rollback, source collision behavior, index implementation and managed publication guarantees differ. No universal throughput or statistical-significance claim is made.


## Execution and recovery evidence

Redis already exposes batch execution through `MULTI`/`EXEC` (`pipeline(transaction=True)` in redis-py). Commands execute atomically; runtime errors do not roll back earlier successful commands. Durability here comes from verified AOF every write.

Separate syscall tracing observed 1,521 fdatasync calls for plain HSET pipelining, 10 for MULTI/EXEC at 1,000 rows/group, one at 10,000 rows/group, and 79 for HINSERT at 128. These are diagnostic observations affected by tracing and event-loop scheduling, not timing samples.

The exploratory hash-layout probe improved HINSERT median preencoded time by 27–32% when replacing listpacks with hashtables, at approximately 3.3× representative per-HASH memory. It used three measured trials per cell; the original threshold was restored. See [execution analysis](../../postgresql-copy-execution.md) for scope and wire-size measurements.

The original README run disabled Redis persistence and used different index coverage. This campaign is a new matched comparison; these results do not establish a speedup against that historical run.

Public JSON retains timings and benchmark-relevant configuration. Nonessential internal Search flags are omitted; unredacted operational evidence remains private. Frozen per-engine harnesses record the exact executed sources, including the corrected Redis-only supplemental reporting variable.

redis: acknowledged 10,000 × 105 values validated after SIGKILL/container restart. This checks process recovery, not VM/storage/zone loss. [Recovery evidence](redis/recovery.json).

postgresql: acknowledged 10,000 × 105 values validated after SIGKILL/container restart. This checks process recovery, not VM/storage/zone loss. [Recovery evidence](postgresql/recovery.json).

Both owned instances were terminated and both root volumes and primary network interfaces were confirmed deleted. Existing shared infrastructure was left unchanged. Estimated instance compute cost: $1.05; storage and applicable taxes are additional. This is an estimate, not an invoice. [Cleanup and cost evidence](cleanup.json).