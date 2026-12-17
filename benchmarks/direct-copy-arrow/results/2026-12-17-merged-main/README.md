# Merged-main COPY, Redis and ADBC rerun

This campaign tested driver `4dbdb903` and Arrow module
`130d2dd2`. It completed **392 measured trials**, 56 warmups
and 48 separate request-shape probes. Every trial checked all 105 returned
fields against the same typed fixture. For each record count, validated digests matched
across all paths and both hosts.

Both task-exclusive `m7g.2xlarge` instances used default AWS tenancy and
encrypted 100 GiB gp3 (3,000 IOPS, 125 MiB/s). Servers had CPUs 0–3 and
16 GiB. Clients had CPUs 4–7, 4 GiB and GOMAXPROCS=4. Each host ran both
engines sequentially, with opposite engine orders across hosts.

**Redis bypassed the network proxy.** Clients shared their server's network
namespace and used direct plaintext TCP loopback. The Redis target listener
was owned by the physical Redis shard and matched its CONFIG port.
PostgreSQL used its own PostgreSQL-owned listener. The configured Redis
Software proxy carried no benchmark traffic.

Redis Software 8.8.0 used active 4× QPF, six Search workers, a
single physical shard, AOF with `appendfsync always`, and disabled automatic
AOF rewrite. PostgreSQL 18.7 (Debian 18.7-1.pgdg13+5) used logged tables with
`fsync`, `synchronous_commit`, and `full_page_writes` enabled.
[Server and binary provenance](provenance.json)

## Load and read times

Each cell shows the median milliseconds to finish the whole batch, based on
14 measured trials (seven per host). **Lower is faster.** Load includes
client encoding and server acknowledgment. Read includes full transfer,
decoding and conversion to canonical Go strings. Reads are warm and follow
a readiness check. Setup, validation, warmups and MONITOR probes are
excluded from timing.

### Without secondary indexes

| Path | Load 1,000 rows (ms) | Read 1,000 rows (ms) | Load 10,000 rows (ms) | Read 10,000 rows (ms) |
| --- | ---: | ---: | ---: | ---: |
| PostgreSQL binary COPY | 11.48 | 16.41 | 92.22 | 174.77 |
| Direct Arrow HASH | 71.59 | 19.81 | 727.66 | 196.63 |
| Native Redis MULTI/EXEC | 89.76 | 55.54 | 878.83 | 578.89 |
| Native Redis pipeline | 528.98 | 55.02 | 5,411.87 | 562.54 |
| ADBC live | 91.12 | 107.36 | 814.17 | 980.27 |
| ADBC unmanaged | 183.85 | 63.27 | 1,738.17 | 548.55 |
| ADBC managed | 255.06 | 56.47 | 2,164.20 | 252.25 |

### With all 105 secondary indexes

| Path | Load 1,000 rows (ms) | Read 1,000 rows (ms) | Load 10,000 rows (ms) | Read 10,000 rows (ms) |
| --- | ---: | ---: | ---: | ---: |
| PostgreSQL binary COPY | 175.92 | 16.74 | 2,020.42 | 170.24 |
| Direct Arrow HASH | 198.51 | 19.65 | 2,028.28 | 197.05 |
| Native Redis MULTI/EXEC | 219.15 | 55.38 | 2,246.18 | 568.22 |
| Native Redis pipeline | 664.23 | 55.06 | 6,958.56 | 579.28 |
| ADBC live | 224.19 | 130.20 | 2,210.10 | 1,131.45 |
| ADBC unmanaged | 209.41 | 62.70 | 2,077.39 | 544.65 |
| ADBC managed | 415.88 | 56.75 | 3,894.64 | 262.22 |

Without secondary indexes PostgreSQL still maintains the ID primary key.
Redis and SQL paths retain the HASH keys and discovery or control structures
their modes need. With secondary indexes enabled both engines index the
105 public fields using their respective index types. Native Redis and
direct Arrow reads take a known key list. SQL and COPY reads enumerate their
tables. Managed ADBC includes its publication and snapshot work.
[Timing protocol](../../README.md)

## Observed batches

The driver used the fastest profile with `adbc.redis.arrow_insert_batch_rows=auto`.
The direct module client discovered `ARROW.LIMITS` before sending batches. The
shard advertised 4,096 insert rows, 1,048,576 values, an 8 MiB request budget
and a 16 MiB reply budget. Direct typed Arrow, live ADBC and unmanaged ADBC
used one 1,000-row request for the small load and **4,096 + 4,096 + 1,808**
for the large load. The native client grouped requests under an 8 MiB
full-RESP byte budget and a 4,096-row application target. PostgreSQL used one
binary COPY stream per operation.

| Native 10,000-row load | Observed rows per request group |
| --- | --- |
| Pipeline | 2,729 + 2,702 + 2,686 + 1,883 |
| MULTI/EXEC | 2,729 + 2,702 + 2,685 + 1,884 |

The merged driver read the shared HASHes with `ARROW.HMGET.PRESENT` on both
index settings. Each measured live and unmanaged read used the following
request counts. The fixture keys share one hash tag, and all observed bulk
pages contained at most 128 rows. At 1,000 rows some live scans also used
one per-row Arrow read. At 10,000 rows both modes used only bulk Arrow reads
for the returned HASHes.

| SQL path | 1,000 rows | 10,000 rows |
| --- | ---: | ---: |
| ADBC live | 8–9 | 80 |
| ADBC unmanaged | 8 | 79 |

Managed ADBC used its own publication protocol and separate Arrow read
shapes. The raw journals identify the actual commands per mode and trial.
[Batch shapes](batch-observations.json)

## Reproduction and evidence

- [Summary by host and pooled](summary.csv), [summary JSON](summary.json).
- Per-host measurement and shape journals retain effective limits, command
  counts, trial timings and validation digests.
- Per-host route proofs record the server listener and Docker namespace.
  Installed module binaries on both hosts matched the package built from
  merged main.
- [Go build metadata](binary-build-info.txt) and [checksums](SHA256SUMS).

The benchmark harness recognizes the new projection command in its untimed
shape probe. The driver and module were built from merged production sources.

Both EC2 instances terminated and both network interfaces were removed. AWS
reported the detached root volumes as deleting at the last check. [Cleanup status](cleanup.json)
