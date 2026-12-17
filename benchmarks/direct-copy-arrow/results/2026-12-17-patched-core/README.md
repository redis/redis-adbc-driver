# COPY, Redis and ADBC with the patched Redis core

The Redis runs use the tested Redis Open Source 8.8.0 prototype
`1579c1a`, the merged Arrow module `130d2dd`, and driver `8b5a7ca0`.
All Redis rows in the shared paths are native HASHes. The prototype is in
native `HSET`, so direct Arrow, native Redis and ADBC all run
against the same patched server. The [paired Redis core experiment](../../core-fastpath/README.md)
isolates the patch's effect. This rerun compares complete application paths
against PostgreSQL.

[Redis upstream #15345](https://github.com/redis/redis/pull/15345) already
merged a related one-pass fresh HASH builder into `unstable`. That implementation
resolves duplicate fields in the fast path. The binary measured here is the
previously validated local prototype, which uses the ordinary path for
duplicates. [Source patch and build instructions](../../core-fastpath/prototype/BUILD.md)

## Elapsed time for the full batch

Each cell shows the pooled median in milliseconds from 14 measured trials,
seven per host. **Lower is faster.** Load includes client encoding and write
acknowledgment. ADBC loads use bulk ingestion and reads use SQL SELECT.
Native Redis and direct Arrow reads start with known keys. SQL and COPY
enumerate their tables. Setup, sorting, validation, warmups and the separate
MONITOR probes stay outside the measured times.

### Without secondary indexes

| Path | Load 1,000 rows (ms) | Read 1,000 rows (ms) | Load 10,000 rows (ms) | Read 10,000 rows (ms) |
| --- | ---: | ---: | ---: | ---: |
| PostgreSQL binary COPY | 11.47 | 16.83 | 91.59 | 172.87 |
| Direct typed Arrow | 35.25 | 19.41 | 348.86 | 203.99 |
| Native Redis MULTI/EXEC | 52.57 | 54.43 | 502.24 | 552.12 |
| Native Redis pipeline | 421.94 | 53.98 | 4,781.34 | 553.99 |
| ADBC live | 48.34 | 103.47 | 429.36 | 969.63 |
| ADBC unmanaged | 143.04 | 62.42 | 1,346.16 | 553.62 |
| ADBC managed | 175.32 | 50.93 | 1,692.15 | 256.13 |

### With all 105 fields indexed

| Path | Load 1,000 rows (ms) | Read 1,000 rows (ms) | Load 10,000 rows (ms) | Read 10,000 rows (ms) |
| --- | ---: | ---: | ---: | ---: |
| PostgreSQL binary COPY | 163.46 | 17.14 | 2,027.83 | 172.48 |
| Direct typed Arrow | 159.53 | 19.43 | 1,710.25 | 205.25 |
| Native Redis MULTI/EXEC | 172.37 | 54.45 | 1,790.81 | 541.78 |
| Native Redis pipeline | 531.56 | 53.73 | 6,262.71 | 562.09 |
| ADBC live | 180.92 | 123.27 | 1,831.21 | 1,098.04 |
| ADBC unmanaged | 169.98 | 60.59 | 1,731.46 | 551.48 |
| ADBC managed | 355.38 | 51.38 | 3,282.49 | 259.15 |

PostgreSQL retains its ID primary key with secondary indexes disabled.
Redis and ADBC retain the discovery and control structures their modes need.
Indexed runs use each engine's native index type across all 105 public fields.
The managed ADBC path also includes its publication and snapshot work.
[Per-host and pooled throughput](summary.csv)

## Dynamic batches

The direct Arrow client and fastest ADBC driver discover `ARROW.LIMITS` on
the target instance. The effective insert ceiling was 4,096 rows, with
1,048,576 decoded values, 8 MiB of request data and 16 MiB of reply data.
Direct typed Arrow and live/unmanaged ADBC sent one 1,000-row write
and 4,096 + 4,096 + 1,808 rows for 10,000. Native Redis used a 4,096-row
application target and an 8 MiB complete-RESP request budget.

| Native 10,000-row load | Rows per request group |
| --- | --- |
| Pipeline | 2,729 + 2,702 + 2,686 + 1,883 |
| MULTI/EXEC | 2,729 + 2,702 + 2,685 + 1,884 |

| ADBC SQL read path | Bulk projections at 1,000 rows | Bulk projections at 10,000 rows | Per-row Arrow calls at 1,000 / 10,000 |
| --- | ---: | ---: | ---: |
| Live | 8 | 80 | 1 / 0–1 |
| Unmanaged | 8 | 79 | 0 / 0 |

Bulk projection counts are for `ARROW.HMGET.PRESENT`; the fixture shares one
hash tag. Managed ADBC uses separate publication and read batches.
[Full request measurements](batch-observations.json)

## Test environment and evidence

Two task-exclusive ARM64 `m7g.2xlarge` EC2 instances with default tenancy
ran both engines in opposite orders. Each server used CPUs 0–3 and 16 GiB,
and each client used CPUs 4–7, 4 GiB and GOMAXPROCS=4. Data volumes were
bind mounted from 100 GiB encrypted gp3 storage with 3,000 IOPS and
125 MiB/s. Redis used matching Search 8.8.0, native AOF always and disabled
automatic AOF rewrite. PostgreSQL 18.7 (Debian 18.7-1.pgdg13+5) used fsync,
synchronous commit and full-page writes.

Both clients connected to a server-owned listener over plaintext loopback
TCP in the server's network namespace. Redis traffic bypassed any network
proxy. Each run validated every returned field of its 105-column fixture.
The run includes 392 measured trials, 56 warmups, and 48 shape probes.
Canonical digests agree across paths and hosts for each size.

[Source and binary provenance](provenance.json) ·
[Go build information](binary-build-info.txt) · [File checksums](SHA256SUMS)

The per-host journals contain raw timings, row digests, command statistics
and batch shapes. Route and settings proofs record the actual listener,
Docker network, resource configuration and installed core and module hashes.

Both EC2 instances terminated and both network interfaces were removed. AWS was still deleting detached root volumes at the last check. [Cleanup status](cleanup.json)
