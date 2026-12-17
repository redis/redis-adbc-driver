# What PostgreSQL COPY does differently

Source review: 2026-12-17 UTC. PostgreSQL `REL_18_7` resolves to immutable commit
[`f5c41f6681c910b3f69951bf6fb97c6d74605d25`](https://github.com/postgres/postgres/commit/f5c41f6681c910b3f69951bf6fb97c6d74605d25).
This review identifies mechanisms and experiments, not measured attribution of
the earlier throughput gap. No PostgreSQL code was copied into production.

## Load path

COPY FROM buffers tuple slots, then calls the table access method's
`table_multi_insert`, rather than submitting independent SQL INSERT statements.
The implementation caps a buffer at **1,000 tuples**, creates slots on demand
and reuses them. A `BulkInsertState` survives buffer flushes.
Sources: [buffer definitions](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/commands/copyfrom.c#L54),
[slot reuse](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/commands/copyfrom.c#L738),
[storage insertion](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/commands/copyfrom.c#L544).

`heap_multi_insert` groups tuples on heap pages. Its implementation explicitly
shares a WAL record and a page lock/unlock cycle across tuples on the same page.
This is storage-level batching, beyond putting many ordinary commands inside
one network request. See [heap insertion](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/access/heap/heapam.c#L2371).

Binary COPY passes length-delimited values to cached binary receive functions.
Integers, dates and timestamps need not become decimal strings before storage.
Type metadata is prepared once per column. This avoids the module's current
binary-number to Redis-string conversion, although PostgreSQL still converts,
validates and copies data. Sources: [converter setup](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/commands/copyfrom.c#L1755),
[binary field input](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/commands/copyfromparse.c#L2017).

Heap tuples store a header, optional NULL bitmap, alignment and user data;
column names belong to the schema, rather than being repeated in each row.
Deforming a tuple produces position-addressed value/null arrays. Variable-length
columns mean this is not a promise of fixed offsets for every field. See
[tuple layout](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/include/access/htup_details.h#L65).

COPY **still updates indexes per row** after inserting a heap batch. It does not
skip all 105 indexes or rebuild them after the timed load. This mechanism could
help explain why its advantage shrinks with all fields indexed, but does not
quantify that effect. See [index maintenance](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/commands/copyfrom.c#L565).

The harness calls `pgx.CopyFrom` once for the whole trial, using an implicit
transaction. Synchronous commit flushes WAL through the transaction's final
record. This does **not** imply exactly one physical fsync: WAL writes and
flushes can also occur during the stream. See [commit flush](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/access/transam/xact.c#L1502).

## Read path

The benchmark uses `COPY (SELECT ...) TO STDOUT (FORMAT BINARY)`, so PostgreSQL
runs the SELECT executor with a COPY destination receiver. Verify its physical
scan with EXPLAIN; the COPY source alone does not prove the selected scan.
See [executor integration](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/commands/copyto.c#L1106)
and [tuple receiver](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/commands/copyto.c#L1403).

COPY TO prepares binary output functions once, reuses a row buffer and uses a
resettable row allocation context. Values are serialized from position-addressed
tuple slots. See [buffer and converter setup](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/commands/copyto.c#L1050)
and [binary output](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/commands/copyto.c#L345).

Two caveats matter:

- COPY TO emits **one CopyData protocol message per row**, rather than one
  full-table message. It streams without a client request/response round trip
  per row; socket buffering may combine messages. See
  [frontend output](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/commands/copyto.c#L485).
- COPY defines a 65,535-byte input-size buffering threshold, but the buffer
  accounting receives `line_buf.len`; binary row parsing does not populate that
  text-line buffer. Do not claim binary COPY flushes every 64 KiB of tuples.
  The 1,000-tuple ceiling is clear. See
  [buffer accounting call](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/commands/copyfrom.c#L1383)
  and [binary row parser](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/commands/copyfromparse.c#L1090).

## Ideas to test and their constraints

| Idea | Required constraints |
| --- | --- |
| Replace repeated command dispatch with supported native module HASH access where beneficial | Preserve command/key ACLs, collisions, TTL semantics, Search notifications, AOF and replication. Direct access is not automatically an equivalent implementation. |
| Reuse numeric formatting scratch space and bounded allocations | Preserve exact stored strings and ordinary Redis client compatibility. Validate the complete input before mutation where that is today's contract; keep partial-success replies correct. |
| Traverse wide HASHes once and map fields to projection positions | Preserve missing fields, NULLs, order, duplicate projections and authorization semantics. Profile compact listpack versus hashtable storage separately. |
| Batch live/unmanaged full-table reads into bounded projection pages | Preserve externally owned keys, registration guards, row changes, TTLs, limits and cancellation. Avoid importing managed snapshot semantics implicitly. |
| Keep values typed in existing segment/page storage | This is a separate storage/API comparison. Silently putting private binary values into ordinary HASH fields would break native client interoperability. |
| Amortize persistence and acknowledgment work | Measure WAL/AOF bytes, flush counts and waits first. Do not weaken durability or equate PostgreSQL transaction rollback with Redis batch partial success. |

These hypotheses require client CPU/allocation profiles, server samples, syscall
or persistence counters and controlled experiments. Source inspection alone
cannot apportion the observed performance difference.
