# What PostgreSQL COPY does that is useful for Redis

The measured server is PostgreSQL 18.7, with logged tables, `wal_level=replica`,
`fsync=on`, `full_page_writes=on` and `synchronous_commit=on`. This analysis uses
that version's source and a separate diagnostic on the same dedicated host.
It does not infer a COPY plan from EXPLAIN: COPY is a utility command.

```mermaid
flowchart LR
  A[COPY FROM STDIN] --> B[Parse with cached column metadata]
  B --> C[Bounded tuple buffers]
  C --> D[Insert several tuples per table page]
  D --> E[Update indexes for each row]
  E --> F[Flush WAL as needed and at durable commit]
```

`copyfrom.c` prepares type input routines and tuple slots for the operation. Its
multi-insert buffer flushes at 1,000 tuples or 65,535 input bytes, so this wide
fixture reaches the byte limit first. It calls `table_multi_insert`, then
`ExecInsertIndexTuples` for each row. Indexes remain maintained during loading.
[PostgreSQL 18.7 COPY implementation](https://github.com/postgres/postgres/blob/REL_18_7/src/backend/commands/copyfrom.c)

The heap implementation inserts multiple tuples per page with fewer page locks
and a WAL record covering several tuples. This is a storage-level batch, beyond
bundling network requests. PostgreSQL can acknowledge a durable commit after WAL
persistence; it does not require all dirty table and index pages to be written
at that point. [Heap multi-insert](https://github.com/postgres/postgres/blob/REL_18_7/src/backend/access/heap/heapam.c#L2218),
[transaction commit](https://github.com/postgres/postgres/blob/REL_18_7/src/backend/access/transam/xact.c)

The text parser reuses input/line/attribute buffers and avoids an encoding-copy
stage when client and server encodings match. Binary COPY follows a simpler
input path. The benchmark uses text COPY throughout, including the preencoded
control. [COPY parser](https://github.com/postgres/postgres/blob/REL_18_7/src/backend/commands/copyfromparse.c)

## Observed commit-granularity diagnostic

One run per case; these are not the benchmark medians. All cases loaded and
validated the same 10,000 rows with 105 columns. The table below omits secondary
indexes but retains the primary key. The same bytes and durability settings were
used in each case.

| Rows per COPY transaction | Transactions requested | Elapsed seconds | Observed WAL fsyncs |
|---:|---:|---:|---:|
| 1 | 10,000 | 12.877 | 10,009 |
| 128 | 79 | 0.340 | 79 |
| 1,000 | 10 | 0.183 | 12 |
| 10,000 | 1 | 0.160 | 1 |

WAL counters are instance-wide and can include background activity. They are
not a promise of exactly one fsync per transaction: a large operation can require
additional WAL flushes. WAL inspection also observed heap `MULTI_INSERT` records:
10,000 records in the one-row case versus about 1,400 records in the larger
batches. Index WAL records remain present. Timing counters were disabled, so
zero `write_time`/`fsync_time` values do not mean zero I/O time.

## Consequences for the Redis implementation

1. **Measure MULTI/EXEC before attributing the durable gap to storage.** Plain
   `pipeline(transaction=False)` batches transport only. A transactional pipeline
   supplies a batch execution boundary. The comparison includes both. Redis
   runtime errors do not roll back earlier successful commands, so transaction
   failure guarantees remain different from PostgreSQL's.
   [Redis transactions](https://redis.io/docs/latest/develop/using-commands/transactions/)
2. **Send a field dictionary once per bounded batch.** Upstream `ARROW.HINSERT`
   already does this, reuses native field strings, and reports acknowledged rows.
   Its create-only/source-write semantics preserve collision checks. Compare it
   with transactional pipelining to distinguish encoding from commit batching.
3. **Keep managed publication and durable outcomes.** Managed row functions
   already group native writes in bounded commands. The rejected opt-in HASHDECODE
   transport tests whether Arrow IPC reduces their repeated field-name framing;
   it does not remove any lease, ACL, directory, import or outcome check.
4. **Treat storage-level batching as a separate project.** A compact wire format
   still propagates native HSETs to AOF in the current module. PostgreSQL's compact
   heap/WAL batching is deeper. Any future packed AOF or direct HASH mutation
   path needs its own replication, recovery and Search-notification contract.

The measurements distinguish server-side batching from client conversion and
index maintenance. They do not establish that a new transport is faster merely
because it is binary, Arrow-based, or a single API call.

A future Arrow experiment should preserve compatible columnar buffers through
the driver instead of re-encoding already-materialized stored strings into Arrow
Binary and decoding them back. The rejected prototype adds that representation
change while retaining the same native writes. A direct typed route would need
explicit eligibility rules for NULLs, coercion, exact integers, dates/timestamps,
constraints and provenance. This is a proposed next experiment, not a measured
or shipped optimization. Managed ingestion already stages bounded private writes
and publishes a snapshot; a larger BindStream input can retain one publication
without making one unbounded Redis command. Its API-shape benefit was not timed
in this comparison.

## Redis execution and representation diagnostics

A separate `strace` run observed the physical primary's `fdatasync` calls.
These profiled runs are diagnostics, not benchmark timing samples. Every run
validated all values and used preencoded requests without secondary indexes.

| Redis path | Rows/group | Observed fdatasync calls |
|---|---:|---:|
| Plain HSET pipeline | 1,000 | 1,521 |
| HSET MULTI/EXEC | 1,000 | 10 |
| HSET MULTI/EXEC | 10,000 | 1 |
| ARROW.HINSERT | 128 | 79 |

Plain pipelining already coalesces some persistence work through event-loop
scheduling. Tracing affects that scheduling, so 1,521 is an observation rather
than a fixed property. MULTI/EXEC supplies an explicit execution boundary;
AOF every write supplies the durability policy. Neither implies PostgreSQL-style
rollback on a command error.

For the same fixture at 128 rows/group, application data-request bytes were
30,996,883 for HSET, 13,195,734 for text COPY, 14,829,044 for HINSERT, and
15,739,678 for Arrow ingestion. These counts exclude TLS, responses and PostgreSQL
control framing; they are not full network captures. Repeating 105 field names
per HSET contributes overhead that schema-once formats avoid.

A separate exploratory HINSERT probe forced hashtables instead of the default
listpacks. With three measured trials per cell, median preencoded time fell
from 1.037 to 0.704 seconds without secondary indexes and from 2.365 to 1.722
seconds with indexes. Representative per-HASH memory rose from about 1,760 to
5,825 bytes (3.3×); this is not total database memory. All values were validated,
and the original listpack threshold was restored. This is a CPU/memory tradeoff,
not a proposed default change. [Redis memory optimization](https://redis.io/docs/latest/operate/oss_and_stack/management/optimization/memory-optimization/)

The historical README comparison used Redis with persistence disabled and
PostgreSQL with a primary key plus ordinal index. This campaign changes those
conditions deliberately to match durability and secondary-index coverage. Its
results must not be presented as a speedup over that historical run. PostgreSQL's
schema reuse, client conversion, dispatch and storage batching remain useful
implementation leads; this campaign does not isolate every cause of that older gap.
