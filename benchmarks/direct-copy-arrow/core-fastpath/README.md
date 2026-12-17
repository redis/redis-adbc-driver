# Redis core wide HASH creation prototype

The prototype speeds up `ARROW.HSET.TYPED` through Redis's existing native
`HSET` path. For a new HASH with 16–128 distinct fields that meets the compact
encoding thresholds, the candidate appends all field/value pairs to the listpack
in one pass. Existing HASH updates and duplicate-field writes follow the
original path. Redis uses the same reply, notification, memory accounting,
invalidation and propagation code on successful writes.
[Source patch and build instructions](prototype/BUILD.md)

## Results at 10,000 rows

The median direct typed load fell from **745.55 ms to
364.97 ms** for a 105-field row fixture without secondary
indexes. The tables show pooled medians over 14 timed operations for each
configuration, seven per host. Each operation loaded 10,000 new keys.

| Load path | Baseline (ms) | Prototype (ms) | Speedup |
| --- | ---: | ---: | ---: |
| Direct Arrow HASH | 745.55 | 364.97 | 2.04× |
| Direct Arrow HASH, all 105 fields indexed | 2,096.28 | 1,694.70 | 1.24× |
| ADBC live bulk ingestion | 813.92 | 426.09 | 1.91× |
| ADBC unmanaged bulk ingestion | 1,752.83 | 1,358.80 | 1.29× |
| Direct Arrow HASH with neighboring GETs | 742.25 | 348.19 | 2.13× |

Each operation issued three typed write commands. The driver and direct encoder
used the same 4,096-row discovered ceiling on the baseline and candidate.
The quiet rows above are complete timed loads, including client encoding and
write acknowledgment. Row validation, schema setup and memory sampling took
place outside the timing interval.

## Memory per HASH

The values below are the medians of per-trial medians. Each direct load sampled
100 evenly spaced row keys with native `MEMORY USAGE` and `OBJECT ENCODING`.
All sampled row keys used listpack encoding. These bytes are per HASH and
exclude the Search index's separate memory.

| Direct Arrow HASH samples | Baseline (bytes) | Prototype (bytes) |
| --- | ---: | ---: |
| No secondary indexes | 1,939 | 1,939 |
| All 105 fields indexed | 1,939 | 1,939 |

## Neighboring GET latency

The pressure case used a separate direct connection and offered 500 GETs per
second for a pre-existing string while the unindexed Arrow load ran. Each
trial also sampled one second of idle GET latency. Latency starts at a
request's scheduled time, includes delay before send and time through the
full reply, and retains replies that arrive after the load window ends.

| GET window | Statistic | Baseline (ms) | Prototype (ms) |
| --- | --- | ---: | ---: |
| Idle | p50 | 0.557 | 0.556 |
| Idle | p95 | 1.031 | 1.032 |
| Idle | p99 | 1.076 | 1.076 |
| During load | p50 | 107.487 | 41.543 |
| During load | p95 | 265.155 | 113.961 |
| During load | p99 | 285.255 | 125.518 |

| GET window | Build | Scheduled | Successful | Failed or unsent | Completed after window |
| --- | --- | ---: | ---: | ---: | ---: |
| Idle | Baseline | 6,986 | 6,986 | 0 | 0 |
| Idle | Candidate | 6,986 | 6,986 | 0 | 0 |
| During load | Baseline | 5,179 | 5,179 | 0 | 361 |
| During load | Candidate | 2,436 | 2,436 | 0 | 146 |

## ADBC SQL and native Redis on the same keys

The targeted compatibility test passed on both exact Redis Open Source
builds with their matching Search module. It also passed on stock Redis
Software 8.8 with active 4× QPF as a separate compatibility control. Both
live and unmanaged ADBC ingested native HASHes through typed Arrow. Native
`HSET` changes appeared in SQL `SELECT`, SQL `UPDATE` changes appeared in native
`HGETALL`, Search indexed the rows, and native-created collisions preserved
the original HASH and acknowledged the surviving write.
[Shared-key regression](../../../go/core_hash_interop_integration_test.go)

On both builds the direct typed smoke test returned identical serialized
HASHes and exact binary values. The rows and a subsequent native update
survived AOF restart. A debugger on the unstripped candidate verified that
eligible Arrow writes hit the new listpack path, while existing-key and
duplicate-field writes took the ordinary path.
[AOF smoke test](prototype/smoke-direct.json) · [Fast path proof](prototype/eligible-path-proof.json)

## Environment and evidence

Two task-exclusive ARM64 `m7g.2xlarge` EC2 instances with default tenancy ran
both Redis Open Source 8.8.0 builds in opposite orders. The baseline was
public Redis commit `5a693aa`; the candidate was `1579c1a`. Both used the same
Search 8.8.0 and Arrow module binaries, durable AOF with `appendfsync always`,
and direct loopback TCP inside the server's network namespace. Redis server
and client workloads ran on separate CPU sets. The Redis server had 16 GiB,
the client had 4 GiB, and both used the same 100 GiB encrypted gp3 class and
provisioning. This comparison measures the Redis Open Source prototype;
Software compatibility comes from the separate stock Software control.

The reported cohort includes 140 measured operations and 20 excluded warmups
across 20 cases. Every field validated and the same canonical digest matched
across variants. The initial profiled pass was excluded. The reported runs
disabled both CPU and allocation profiling. The driver benchmark harness was
built from `a848572d`, based on driver main `459a0886`, using the merged Arrow
module from `130d2dd`.

- [Per-host and pooled summaries](results/summary.json)
- [Server settings and binary hashes](results/server-proofs.json)
- [Per-operation evidence and direct route proofs](results/evidence.tar.gz)
- [File checksums](results/SHA256SUMS)

Both EC2 instances, network interfaces and root volumes were verified removed. [Cleanup receipt](results/cleanup.json)
