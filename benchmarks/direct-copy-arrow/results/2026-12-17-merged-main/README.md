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

## Load and full-read throughput

Values are pooled medians of 14 measured trials per cell, seven per host.
Load includes client encoding and the server acknowledgment. Full read
includes all transfer, decoding and conversion to canonical Go strings.
Reads are warm, immediately after load and a readiness check. Setup,
validation and the warmup are excluded. The separate MONITOR probes are
excluded from timing.

| Rows | Secondary indexes | Path | Load rows/s | Read rows/s | Load ms | Read ms |
| ---: | --- | --- | ---: | ---: | ---: | ---: |
| 1,000 | None | PostgreSQL binary COPY | 87,078 | 60,941 | 11.48 | 16.41 |
| 1,000 | None | Native Redis pipeline | 1,890 | 18,176 | 528.98 | 55.02 |
| 1,000 | None | Native Redis MULTI/EXEC | 11,141 | 18,005 | 89.76 | 55.54 |
| 1,000 | None | Direct Arrow HASH | 13,968 | 50,485 | 71.59 | 19.81 |
| 1,000 | None | ADBC live | 10,975 | 9,315 | 91.12 | 107.36 |
| 1,000 | None | ADBC unmanaged | 5,439 | 15,804 | 183.85 | 63.27 |
| 1,000 | None | ADBC managed | 3,921 | 17,716 | 255.06 | 56.47 |
| 1,000 | All | PostgreSQL binary COPY | 5,685 | 59,727 | 175.92 | 16.74 |
| 1,000 | All | Native Redis pipeline | 1,506 | 18,163 | 664.23 | 55.06 |
| 1,000 | All | Native Redis MULTI/EXEC | 4,563 | 18,058 | 219.15 | 55.38 |
| 1,000 | All | Direct Arrow HASH | 5,037 | 50,899 | 198.51 | 19.65 |
| 1,000 | All | ADBC live | 4,461 | 7,680 | 224.19 | 130.20 |
| 1,000 | All | ADBC unmanaged | 4,775 | 15,949 | 209.41 | 62.70 |
| 1,000 | All | ADBC managed | 2,405 | 17,621 | 415.88 | 56.75 |
| 10,000 | None | PostgreSQL binary COPY | 108,443 | 57,218 | 92.22 | 174.77 |
| 10,000 | None | Native Redis pipeline | 1,848 | 17,776 | 5411.87 | 562.54 |
| 10,000 | None | Native Redis MULTI/EXEC | 11,379 | 17,274 | 878.83 | 578.89 |
| 10,000 | None | Direct Arrow HASH | 13,743 | 50,856 | 727.66 | 196.63 |
| 10,000 | None | ADBC live | 12,283 | 10,201 | 814.17 | 980.27 |
| 10,000 | None | ADBC unmanaged | 5,753 | 18,230 | 1738.17 | 548.55 |
| 10,000 | None | ADBC managed | 4,621 | 39,643 | 2164.20 | 252.25 |
| 10,000 | All | PostgreSQL binary COPY | 4,950 | 58,741 | 2020.42 | 170.24 |
| 10,000 | All | Native Redis pipeline | 1,437 | 17,263 | 6958.56 | 579.28 |
| 10,000 | All | Native Redis MULTI/EXEC | 4,452 | 17,600 | 2246.18 | 568.22 |
| 10,000 | All | Direct Arrow HASH | 4,930 | 50,750 | 2028.28 | 197.05 |
| 10,000 | All | ADBC live | 4,525 | 8,838 | 2210.10 | 1131.45 |
| 10,000 | All | ADBC unmanaged | 4,814 | 18,360 | 2077.39 | 544.65 |
| 10,000 | All | ADBC managed | 2,568 | 38,136 | 3894.64 | 262.22 |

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
