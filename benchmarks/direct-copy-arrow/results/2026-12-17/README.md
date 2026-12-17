# Direct-shard COPY, Redis and Arrow results

Completed 2026-12-17 UTC (2026-12-16 America/Los_Angeles). **392 measured trials**
plus 56 excluded warmups, on two task-exclusive m7g.2xlarge ARM64 EC2 instances.
Every returned field was validated and canonical data digests agree across all
paths and hosts. Another 48 request-shape probes were excluded from timings.

**Redis bypassed the network proxy.** Each client shared its server's network
namespace and used plaintext TCP on loopback. The Redis listener was owned by
`redis-server-8.8`; PostgreSQL's by `postgres`. Redis CONFIG port matched the
target physical-shard port. Runtime client namespace/resource proofs were also
captured. No Docker published-port forwarding carried benchmark data. The
Software proxy's configured TLS setting applies to its unused endpoint; the
measured native shard and PostgreSQL routes were both plaintext.

Servers received CPUs 0–3 and 16 GiB; clients CPUs 4–7 and 4 GiB, GOMAXPROCS=4,
with swap disabled. Both data directories were bind mounted on encrypted 100 GiB
gp3 root disks (3,000 IOPS, 125 MiB/s). Instances used default AWS tenancy,
exclusive to this task, not physical AWS Dedicated Hosts. Both engines ran on
both hosts, in opposite orders, with the inactive engine stopped.

Redis Software 8.8.0 had active verified 4x QPF and six Search workers. Its proxy
was bypassed, so proxy acceleration is not a result of this experiment. Redis
used AOF appendfsync=always, no replication, noeviction, 4 GiB database capacity,
and disabled automatic AOF rewrite. PostgreSQL 18.7 (Debian 18.7-1.pgdg13+5) used logged tables with
fsync, synchronous_commit and full_page_writes enabled, shared_buffers=4GB,
max_wal_size=8GB and checkpoint_timeout=1h. These are verified configuration
settings; this experiment did not simulate crashes or power loss.

## Throughput and latency

At 10,000 rows without secondary indexes, COPY loaded 8.43x and read 2.99x the
rows/s of the direct typed module path. With all 105 public fields indexed,
COPY load throughput was only 1.06x the direct typed path, while read throughput
was 3.07x. Direct typed Arrow loaded 5.85x faster than plain native pipelines
without secondary indexes, but only 1.06x faster than native MULTI/EXEC groups.
These ratios describe this experiment's end-to-end APIs and acknowledgment
boundaries; they do not isolate engine CPU or establish universal rankings.

Values below are pooled medians of 14 measured trials per cell (seven per host).
Rows/s is the median of each trial's rows divided by elapsed seconds. Latency
quartiles and individual host summaries are in [summary.csv](summary.csv) and
[summary.json](summary.json). One seeded shuffled warmup per cell is excluded.

Load includes record construction/conversion, client encoding, submission and
acknowledgment. Full read includes transfer, decoding and normalization to Go
strings. Explicit connection/table/index setup, registration, fixture generation,
sorting and independent validation are outside these clocks. Lazy pool
initialization and automatic managed index-generation/publication triggered by
an operation remain timed. Native Redis and pgx clients span the trial loop;
ADBC handles are rebuilt per trial to isolate table/catalog configuration.
Reads are warm, immediately after load.
All paths use identical 105-column data: 49 integers, 32 strings, 12 dates and
12 timestamps, with no NULLs or duplicate keys.

| Rows | Secondary indexes | Path | Load rows/s | Read rows/s | Load ms | Read ms |
| ---: | --- | --- | ---: | ---: | ---: | ---: |
| 1,000 | none | adbc-live | 11,001 | 8,182 | 90.90 | 122.22 |
| 1,000 | none | adbc-managed | 4,467 | 18,552 | 223.88 | 53.90 |
| 1,000 | none | adbc-unmanaged | 5,464 | 12,656 | 183.02 | 79.02 |
| 1,000 | none | module-typed | 12,401 | 19,878 | 80.64 | 50.31 |
| 1,000 | none | native-pipeline | 3,301 | 18,212 | 302.98 | 54.91 |
| 1,000 | none | native-tx | 11,070 | 18,093 | 90.34 | 55.27 |
| 1,000 | none | postgresql-copy-binary | 84,897 | 61,279 | 11.78 | 16.32 |
| 1,000 | all | adbc-live | 4,459 | 6,856 | 224.28 | 145.85 |
| 1,000 | all | adbc-managed | 2,450 | 17,976 | 408.23 | 55.71 |
| 1,000 | all | adbc-unmanaged | 4,755 | 12,683 | 210.32 | 78.85 |
| 1,000 | all | module-typed | 4,858 | 19,841 | 205.86 | 50.40 |
| 1,000 | all | native-pipeline | 2,223 | 17,681 | 450.01 | 56.56 |
| 1,000 | all | native-tx | 4,595 | 18,031 | 217.62 | 55.46 |
| 1,000 | all | postgresql-copy-binary | 6,092 | 60,333 | 164.15 | 16.57 |
| 10,000 | none | adbc-live | 11,521 | 8,549 | 868.02 | 1169.73 |
| 10,000 | none | adbc-managed | 4,743 | 39,048 | 2108.44 | 256.09 |
| 10,000 | none | adbc-unmanaged | 5,596 | 13,629 | 1786.85 | 733.73 |
| 10,000 | none | module-typed | 11,915 | 19,201 | 839.29 | 520.82 |
| 10,000 | none | native-pipeline | 2,037 | 17,669 | 4910.34 | 565.97 |
| 10,000 | none | native-tx | 11,269 | 17,891 | 887.38 | 558.95 |
| 10,000 | none | postgresql-copy-binary | 100,401 | 57,338 | 99.60 | 174.40 |
| 10,000 | all | adbc-live | 4,437 | 7,638 | 2253.79 | 1309.20 |
| 10,000 | all | adbc-managed | 2,634 | 38,388 | 3796.49 | 260.50 |
| 10,000 | all | adbc-unmanaged | 4,711 | 13,541 | 2122.76 | 738.49 |
| 10,000 | all | module-typed | 4,641 | 19,114 | 2154.85 | 523.16 |
| 10,000 | all | native-pipeline | 1,537 | 17,431 | 6507.97 | 573.71 |
| 10,000 | all | native-tx | 4,430 | 17,476 | 2257.25 | 572.26 |
| 10,000 | all | postgresql-copy-binary | 4,899 | 58,768 | 2041.24 | 170.16 |

## Effective batch sizes

Dynamic ARROW.LIMITS discovery remained enabled. No larger-limit changes from
other development branches were used. Effective defaults were 4,096 rows,
1,048,576 values, 8 MiB request budget and 16 MiB reply budget. For every host and
index setting, observed typed Arrow writes were:

- 1,000 rows: one request of 1,000 rows.
- 10,000 rows: 4,096 + 4,096 + 1,808 rows.

Live ADBC used ARROW.HSET.TYPED.IF; unmanaged ADBC and direct module writes used
ARROW.HSET.TYPED. Measured commandstats deltas confirm the write and discovery
counts; separately marked MONITOR probes verify actual request row counts.
MONITOR was absent from measured trials. The module does not auto-tune limits
to hardware; the driver dynamically discovers configured shard limits.

Native Redis used a 4,096-row application target bounded by 8 MiB of complete
RESP request bytes. At 10,000 rows this produced:

- Pipeline writes: 2,729 + 2,702 + 2,686 + 1,883 rows.
- MULTI/EXEC writes: 2,729 + 2,702 + 2,685 + 1,884 rows.
- Native HMGET pipelines and direct ARROW.HMGET reads: 4,096 + 4,096 + 1,808 rows.

The module byte budget counts payload/key/guard data, while the native harness
counts full RESP framing. They therefore do not imply equal rows or encoded
bytes per request. Socket buffers retain library defaults (go-redis ordinary
buffers 32 KiB, its dedicated pipeline buffer default 128 KiB); the 8 MiB budget
is an application request-group bound, not a socket buffer setting.

The merged live/unmanaged ADBC read path uses one ARROW.HGETALL per source row,
plus enumeration and catalog operations. Dynamic insert batching does not change
that read strategy. Managed reads use ARROW.HMGET.WIDE in 256 + 256 + 256 + 232-row projections
at 1,000 rows, and ARROW.HMGET.TYPED in nine 1,024-row projections plus 784
rows at 10,000 rows. Managed writes use
their FCALL/publication protocol, not ARROW.HSET.TYPED. PostgreSQL streams the
whole trial through one binary COPY operation in each direction. See the
`*-redis-shapes.jsonl` files and commandstats in the measured journals.

## What comparisons mean

These are single-writer application/API timings, not saturated engine throughput
or a concurrent-writer benchmark. PostgreSQL COPY commits the whole load. Redis
pipelines, transactional groups and Arrow commands have different atomicity and
partial-success semantics. MULTI/EXEC has no general rollback for runtime errors.
AOF-always acknowledgment makes command grouping part of the measured behavior;
no fsync syscall trace was collected to assign a specific cause to timing gaps.

Managed ADBC adds owned storage, staging, generation publication and snapshot
metadata. Live/unmanaged write application HASHes directly. The live guard checks
the expected registration before a batch; it is not a persistent table/row lock
or a whole-load snapshot. Managed ingestion's different guarantees and write path
are why all three ADBC modes are listed separately.

Native Redis and direct module reads receive known keys. PostgreSQL and ADBC
perform full-table enumeration. Physical formats, isolation, discovery and
conversion work differ. No-secondary-index PostgreSQL retains its ID primary
key; managed/live retain internal Search fields, while unmanaged uses 105 public
NOINDEX attributes. With all indexes enabled, PostgreSQL has 105 B-trees; Search
indexes all 105 public fields using their respective typed definitions, plus
mode-specific internal fields. The harness verified public index coverage for
live/unmanaged and counted PostgreSQL ready/valid indexes; separate local
correctness checks verified all three ADBC index-setting variants, recorded in
[local-index-validation.json](local-index-validation.json). Those local checks
were nondurable and provide no performance evidence.

The direct module path is typed Arrow, not IPC ingestion. Optional module-ipc
was not measured. Results apply to these fixture widths, warmed reads, machine
budgets, local network routes and durability settings; they do not establish WAN,
TLS, multi-shard, multi-writer or 16,384/163,840-row-request performance.

## Readiness, evidence and reproduction

An independent row/index readiness check ran immediately after load acknowledgment.
Its cumulative load-plus-readiness timing is available as `ready_seconds` in the
raw journals and `ready_*` in summaries. In particular, live-table COUNT can scan
source rows; readiness costs must not be mistaken for write acknowledgment costs.

- [Harness and protocol](../../README.md), [summary generator](../../summarize.py).
- [Source, binary and disk provenance](provenance.json), [Go build metadata](binary-build-info.txt).
- Per-host `*-measured.jsonl`: complete validated trials, effective limits,
  command counts, known request sizes and cross-engine digests.
- Per-host `*-route.json` and `*-client-route.json`: verified listener ownership,
  direct namespace routing and resource limits.
- Per-host `*-verification.json`: actual persistence, server and QPF settings.
- Per-host `*-redis-shapes.jsonl`: separate untimed probes, excluded from medians.

Operational cloud identifiers, credentials, ownership policy receipts and raw
infrastructure logs are private. [Cleanup verification](cleanup.json) confirms both instances terminated and both
root volumes and network interfaces deleted. The owned local Docker smoke fixture
was also removed.
