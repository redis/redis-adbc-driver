# Bulk source reads, typed HASH writes, and immutable segments

This experiment follows the [COPY and Arrow profiling study](../profiling/README.md).
It tests two code candidates and compares existing immutable segment operations
with direct Arrow HASH and native Redis controls.

For rows shared by ADBC SQL and native Redis clients, the backing data remains
ordinary Redis HASHes. Both HASH optimizations work on those same application
keys. A live table uses a driver-owned definition and index, while an unmanaged
table uses an application-owned source index. Search-backed scans follow index
visibility. Native clients can also call the module's Arrow batch commands
directly. [Live SQL and Redis client example](../../../docs/live-hash-tables.md#sql-and-redis-client-example) ·
[Unmanaged table contract](../../../docs/unmanaged-tables.md)

The segment comparison measures immutable, module-owned storage. ADBC has a
separate internal segment projection path for managed data. A Redis client can
access segment pages with `ARROW.SEGMENT.*`. The HASH comparisons measure the
paths that retain ordinary `HGETALL` and `HSET` access to shared rows.

On the writer candidate, native `HGET` and `HGETALL` returned exact integer
and binary values after typed ADBC ingestion in both live and unmanaged modes.
A native-created key collision in a 128-row request preserved every existing
field and returned 127 positive row acknowledgments.

On the read candidate, a go-redis `HSET` on an already registered key was
visible to the next batched ADBC SQL scan. An ADBC SQL `UPDATE` on that key
was then visible through native `HGET` and `HGETALL`, including an unrelated
field that SQL preserved. All four live/unmanaged and index cases passed
with the race detector on Redis Software 8.8 with active 4× QPF.
[Interoperability test](https://github.com/redis/redis-adbc-driver/blob/1c8886858d1bc4a992fd911eff03635402121aa3/go/arrow_source_projection_integration_test.go)


Two task-exclusive EC2 `m7g.2xlarge` instances with default tenancy ran the same
workloads on
Redis Software 8.8 with active 4× QPF and one physical shard. Clients and servers
used CPUs 4–7 and 0–3 respectively, with memory limits of 4 GiB and 16 GiB.
The Redis data directory used encrypted gp3 storage provisioned at 3,000 IOPS
and 125 MiB/s. All cases used AOF with `appendfsync always` and direct plaintext
loopback TCP in the server network namespace. The Redis Software network proxy
was bypassed. Each case validates 105 fields across 1,000 or 10,000 rows.
Each instance runs eight operations per case, with operation zero excluded
from timing summaries. Reads are warm. Setup and validation stay outside
the timed operation.

- **Bulk SQL source reads.** Compare the baseline and candidate ADBC drivers
  against the same module build, for live and unmanaged SQL with both index
  settings. The fixture co-locates keys with a shared hash tag. Capture
  `ARROW.HMGET.PRESENT` and `ARROW.HGETALL` command counters to verify which path
  ran. Command deltas include untimed work and indicate path selection.
- **Typed HASH writes.** Compare the baseline and candidate modules with the
  same client binary and settings. Run direct typed writes and ADBC live and
  unmanaged loads, with and without secondary indexes.
- **Immutable segments.** Compare `ARROW.SEGMENT.SET.V3` and
  `ARROW.SEGMENT.PROJECT` with direct typed Arrow HASH and native
  `MULTI/EXEC` for unindexed load and read. The segment fixture stores typed
  immutable pages without publishing a SQL table or Redis Query Engine index.
  Compare those results with the storage and publication semantics in mind.

See the [harness instructions](../README.md) for replaying the public benchmark
modes. Per-case timings and checksums accompany the results.

## Immutable segment results

The cells show the range of the two host medians in milliseconds. Values
are rounded to two decimal places.

| Rows | Operation | Native Redis with MULTI/EXEC | Direct Arrow HASH | Immutable Arrow segments |
| ---: | --- | ---: | ---: | ---: |
| 1,000 | Load | 91.87–92.68 | 77.42–78.63 | 15.74–21.51 |
| 1,000 | Read | 56.73–57.43 | 18.07–18.17 | 3.80–4.16 |
| 10,000 | Load | 870.25–886.33 | 776.93–781.01 | 121.03–150.17 |
| 10,000 | Read | 557.64–570.02 | 180.58–183.33 | 41.42–42.95 |

At 10,000 rows, segments loaded **5.20–6.42×** faster and read
**4.27–4.36×** faster than direct Arrow HASHes on their respective hosts.
The segment loader acknowledged 8,192 and 1,808 rows in its two writes.
The three projections returned 4,096, 4,096, and 1,808 rows. The two
stored keys used 8,274,752 bytes according to `MEMORY USAGE`, and their
projections returned 8,813,848 bytes of IPC.

The measured shard CPU for segment loads was about one 10 ms accounting
tick at 10,000 rows, versus 700 ms for direct Arrow HASH writes. The read
CPU median fell below one tick. The benchmark records complete client-side
encoding and decoding, which helps explain why wall time is greater than
shard CPU. The existing segment commands already avoid the per-row HASH
work. This experiment measures those existing commands and extends the
benchmark harness.

## Typed HASH writer results

For 10,000 rows, the cells show the ranges of the two host medians in
milliseconds. Speedups compare paired hosts.

| Load path | Secondary indexes | Baseline ms | Candidate ms | Throughput ratio |
| --- | --- | ---: | ---: | ---: |
| Direct typed HASH | No | 776.93–781.01 | 714.11–728.90 | 1.07–1.09× |
| ADBC live | No | 857.79–871.66 | 811.26–822.84 | 1.06× |
| ADBC unmanaged | No | 1,786.05–1,802.08 | 1,740.24–1,754.57 | 1.03× |
| Direct typed HASH | Yes | 2,065.86–2,102.73 | 2,016.36–2,050.50 | 1.02–1.03× |
| ADBC live | Yes | 2,215.86–2,246.95 | 2,175.20–2,208.91 | 1.02× |
| ADBC unmanaged | Yes | 2,122.63–2,132.59 | 2,066.82–2,088.39 | 1.02–1.03× |

The 1,000-row unindexed direct path rose from 12.7–12.9k to 13.7k
rows/s, with smaller and mixed changes through ADBC. At 10,000 rows,
direct unindexed shard CPU dropped from 700 ms to 630–640 ms. The
sampled HASH used 1,767 bytes with listpack encoding before and after.
The Go client stayed at about 51.4 MiB allocated per direct 10,000-row
load because the change is inside the module.

The candidate validates borrowed typed columns and builds each row's
native write arguments when it submits the row. It retains native
`EXISTS` and `HSET` behavior and adds no public commands. The public module
HASH mutation API still reaches the same field search loop. A core change
would be needed to append distinct fields in one pass while preserving Redis
command effects. [Writer draft](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/118) ·
[Module HASH API source](https://github.com/redis/redis/blob/5a693aaed0842c4eef21c706b79fa49938ca9f6c/src/module.c#L5425) ·
[Listpack append source](https://github.com/redis/redis/blob/5a693aaed0842c4eef21c706b79fa49938ca9f6c/src/listpack.c#L1222)

## Bulk SQL source read results

The paired drivers ran against the same module binary. The table shows the
two host median ranges in milliseconds. The speedup range compares hosts
individually.

| Rows | SQL mode | Secondary indexes | Baseline ms | Candidate ms | Throughput ratio |
| ---: | --- | --- | ---: | ---: | ---: |
| 1,000 | Live | No | 126.81–128.47 | 106.21–109.88 | 1.17–1.19× |
| 1,000 | Live | Yes | 143.71–149.80 | 129.01–130.15 | 1.11–1.15× |
| 1,000 | Unmanaged | No | 81.90–82.58 | 62.37–62.51 | 1.31–1.32× |
| 1,000 | Unmanaged | Yes | 82.68–84.79 | 62.02–62.44 | 1.33–1.36× |
| 10,000 | Live | No | 1117.57–1149.46 | 930.79–950.85 | 1.20–1.21× |
| 10,000 | Live | Yes | 1256.09–1313.10 | 1069.29–1094.94 | 1.17–1.20× |
| 10,000 | Unmanaged | No | 725.98–749.59 | 538.37–545.37 | 1.35–1.37× |
| 10,000 | Unmanaged | Yes | 743.07–743.58 | 539.19–544.69 | 1.36–1.38× |

For 10,000 rows the baseline issued 10,000 `ARROW.HGETALL` commands per read.
The candidate issued 80 `ARROW.HMGET.PRESENT` calls for live scans and 79 for
unmanaged scans, with no per-row Arrow HGETALL calls in either case. The
new command returns the requested columns and a presence bit from the same
HASH image. This distinguishes vanished keys from existing rows whose selected
fields are all missing. The driver groups keys with a proven common hash tag.

Client bytes allocated during unindexed 10,000-row reads dropped from 575.7 to 555.5 MiB
per live read and from 207.5 to 186.2 MiB per unmanaged read. The benchmark
still pays for SQL coercion and evaluation. Untagged keys and keys with
different tags can continue to use the existing reader. [Module draft](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/117) ·
[Driver draft](https://github.com/redis/redis-adbc-driver/pull/1184)

## Verification and evidence

All 800 operations across 100 cases validated. Cases were shuffled within each module phase on each
instance. The timing summaries use
700 operations after excluding one warmup per case. Installed Redis module
binaries on both hosts matched the frozen packages. The measured segment
harness normalized row order before comparing values and digests. The
published harness also checks sequence order for segment projections.

The code was exercised against Redis Software with verified 4× QPF. The
presence path passed live and unmanaged SQL integration with both index
settings, ACL cases, the exact driver race suite, and the shared go-redis,
Lettuce, and redis-py contracts in RESP2 and RESP3. The writer passed 149
Rust tests with eight existing ignores, Go and packaging checks, and six
one-shard driver integration suites. The segment harness passed Go tests,
vet, and both full-size Redis Software fixtures.

The [summary](results/summary.csv) contains timing, CPU, memory and command
counts. [Provenance](results/provenance.json) records code, package, and
binary versions. The [evidence archive](results/evidence.tar.gz) contains the
per-operation journals, direct route proofs and selected server snapshots.
Its archive root can be passed to `summarize.py` to reproduce the summary.
Verify the files against [SHA-256 checksums](results/SHA256SUMS).

The [cleanup status](results/cleanup.json) records the terminated instances
and deleted network interfaces. At that check, AWS was still processing
deletion of both detached root volumes.
