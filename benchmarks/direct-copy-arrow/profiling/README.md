# COPY versus Redis/Arrow: profiling and fixes

Completed 2026-12-17 UTC. PostgreSQL’s unindexed load advantage comes mainly from
storage and execution work, rather than Arrow IPC itself. COPY feeds typed tuples
into a storage-level bulk insertion path. The Arrow HASH path batches transport,
then converts values to ordinary Redis HASH strings and performs native row/field
operations. Wide compact HASHes repeatedly search the same listpack.

The investigation produced two changes: a driver fix that honors larger discovered
insert limits, and a module optimization that scans eligible wide HASH projections
once. The latter improved this experiment’s 10,000-row direct bulk read throughput
**2.90× without increasing sampled row memory**. Neither change establishes an
8× load improvement or fixes every SQL read path.

## Sources and experiment

There are **139 diagnostic cases and 1,608 validated operations** across four
separately identified cohorts:

| Cohort | Driver | Module | Cases / operations |
| --- | --- | --- | ---: |
| Historical benchmark versions | `b1750038` | `a4a3154` | 79 / 1,108, including PostgreSQL |
| Updated main | `1b27646b` | `584b7f7` | 22 / 176 |
| Dynamic conversion fix | `915597d1` (production change `0f841a77`) | `584b7f7` | 24 / 200 |
| Wide projection optimization | Same fixed driver binary | `dd257b4` | 14 / 124 |

Two fresh, task-exclusive `m7g.2xlarge` EC2 instances used default AWS tenancy.
Servers had CPUs 0–3 and 16 GiB; clients CPUs 4–7, 4 GiB and GOMAXPROCS=4.
Pinned Redis Software 8.8 and PostgreSQL 18.7 images, disk configuration and full
source/binary hashes are recorded in [provenance](results/2026-12-17/provenance.json).
Redis Software had verified active 4× QPF and six Search workers.

**Redis bypassed the Software network proxy.** Clients shared their respective
server network namespaces and used direct plaintext TCP on loopback; Redis’s
target port matched its physical shard listener. PostgreSQL likewise used its
direct loopback listener. Neither route used published-port forwarding. Baseline
durability was Redis AOF always and PostgreSQL fsync/synchronous commit/full-page
writes enabled. Explicit `aof-off` and `async-commit` controls are nondurable
experiments, not replacement throughput results.

The fixture contains 1,000 or 10,000 identical rows with 105 columns: 49 integers,
32 strings, 12 dates and 12 microsecond timestamps. Every returned field and
cross-case digest was validated. Setup, registration, readiness checks and
validation remain outside operation timers. Reads are warm. Iteration 0 is
excluded from medians. Sampled profiles and unsampled controls remain separate.
The diagnostic runs supplement the [original benchmark](../results/2026-12-17/README.md);
they do not rewrite its historical measurements.

## Why PostgreSQL loads faster

[PostgreSQL source review](postgres-copy-source.md) traces immutable release
commit `f5c41f6681c910b3f69951bf6fb97c6d74605d25`. COPY buffers up to 1,000 tuples,
reuses slots and calls [`table_multi_insert`](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/commands/copyfrom.c#L544).
[`heap_multi_insert`](https://github.com/postgres/postgres/blob/f5c41f6681c910b3f69951bf6fb97c6d74605d25/src/backend/access/heap/heapam.c#L2371)
shares WAL records and page-lock work across tuples on a page. Cached binary
converters preserve typed numeric values; rows do not repeat HASH field names.
COPY still performs validation and index maintenance. COPY TO sends per-row
protocol messages through a streaming operation, not one client round trip per row.

The original typed module path still executes 10,000 native EXISTS/HSET pairs
for 10,000 rows. Server userspace cycle samples put **48.05% of direct load** and
**63.97% of direct read** in `lpFind`. This is repeated linear field searching,
not a finding that the Arrow format is intrinsically slow.

Unsampled 10,000-row controls isolate the costs:

| Direct typed module control | Load ms | Read ms | Sample HASH bytes |
| --- | ---: | ---: | ---: |
| Original listpack path | 887.66 | 518.75 | 1,767 |
| Forced hashtable encoding | 549.57 | 189.45 | 5,829 |
| AOF disabled | 694.27 | Not a paired read control | 1,767 |
| Corrected client encoder | 797.33 | Not a read change | 1,767 |

Hashtable conversion cuts CPU work but costs approximately 3.3× sampled row
memory. It is an isolation experiment, not an automatic global recommendation.
Disabling AOF removes only part of the direct-load cost. Sampled direct load
averages about 7.12 billion instructions and three fdatasync calls per operation;
its hashtable control averages 3.20 billion instructions with the same three
flush calls.

Command grouping matters for native Redis: plain pipelines generated about
1,544.5 fdatasync calls per 10,000-row sampled operation, versus four for
MULTI/EXEC groups. Corresponding unsampled load medians were 5,529.94 and
888.25 ms. AOF-disabled pipeline load took 724.34 ms. These are different
acknowledgment/atomicity behaviors, not interchangeable transaction semantics.

The original direct-module harness also stringified and reparsed numeric input.
Removing that redundant conversion reduced client CPU from 196.24 to 105.65 ms
and allocations from 779,478 to 49,932 per load, but wall time improved only
10.2%. Production ADBC already keeps those input columns typed.

## Larger driver requests now work

[Driver PR #1182](https://github.com/redis/redis-adbc-driver/pull/1182) removes the
accidental 4,096-row typed conversion ceiling. Eligible live/unmanaged fastest
`auto` ingestion follows fresh shard limits up to 16,384. Actual submissions
remain bounded by row, byte and value budgets; the initial discovery budget is
consumed by its first write. Smaller budgets retain the existing minimum key
preflight fence, while generic row conversion and managed publication retain
their bounded paths. Positive acknowledgments, collision checks and uncertain
reply behavior are preserved.

With a 16,384-row ceiling, 2,097,152-value budget and 16 MiB request budget,
EC2 live and unmanaged loads each changed from **three commands to one** per
10,000-row operation. All eight operations per case validated. Local integration
also captured one request containing 16,384 × 105 fields in both modes.

That fixes functionality, not the dominant storage CPU cost. Wide-configured
live load was 878.15 ms on main versus 884.76 ms with the fix; unmanaged was
1,812.89 versus 1,827.41 ms. These loopback results show no useful load gain from
command reduction alone. Default module settings still produce 4,096-row batches.

## One-pass module projection

[Module PR #116](https://github.com/Redislabs-Solution-Architects/apachearrow-module/pull/116)
reuses the wide HASH traversal strategy for eligible unfiltered external
projections. It preserves existing command arguments/replies and native fallback,
with authorization, expiration, missing/wrong-type keys and duplicate projection
behavior covered by correctness tests.

The matched comparison uses the **same fixed driver binary**, normal listpack
storage and durable settings:

| Total rows | Previous module read ms | Optimized module read ms | Throughput ratio |
| ---: | ---: | ---: | ---: |
| 1,000 | 50.6065 | 18.3187 | 2.76× |
| 10,000 | 521.7037 | 179.7552 | 2.90× |

The sampled 10,000-row HASH remains 1,767 bytes. This removes repeated projection
searches without the hashtable experiment’s memory increase. It does not change
load storage work or automatically accelerate SQL paths using other commands.

## Remaining read and index costs

Live/unmanaged SQL reads still issue one ARROW.HGETALL stream per row in bounded
pipelines. Live read allocated about 575.7 MiB/4.72 million objects per 10,000 rows;
unmanaged allocated 207.5 MiB/3.66 million. Profiles identify decoding, maps,
coercion and evaluation work. Hashtable conversion did not improve these paths.
After the module change they remain approximately **1,144/748 ms**. Future bulk
source reads must preserve vanished-key versus missing-field semantics, per-row
images and shard routing; substituting a projection blindly is insufficient.

PostgreSQL read results also include substantial benchmark-client overhead:
`decodeCopy` accounts for 84.91% of labeled 10,000-row read CPU, with about
97.3 MB/3.17 million client allocations. That is decoder/normalization work,
not PostgreSQL heap storage cost.

With all 105 fields indexed, PostgreSQL client encoding remains around 67 ms
while server CPU rises to roughly 2.09 seconds. Samples show B-tree comparison
and locale collation, including `__strcoll_l` at 25.59%. The database uses libc
`en_US.utf8` collation and UTF8 encoding; these TEXT comparison semantics differ
from Redis TAG matching. Unmanaged NOINDEX schemas likewise still incur Search
field-processing work. Neither comparison means index work was disabled.

## Evidence and interpretation

See [summary.csv](results/2026-12-17/summary.csv),
[derived evidence](results/2026-12-17/evidence.tar.gz),
[provenance](results/2026-12-17/provenance.json) and
[cleanup verification](results/2026-12-17/cleanup.json).

Server flat percentages are userspace cycle samples. Go phase filters can omit
pre-existing unlabelled workers; process CPU and allocation counters provide
additional scope. CPU totals overlap wall time and must not be added into a
wall-time partition. Gated perf counters include all iterations and declared
server-process/background work. Case-wide snapshots are not load-only counters.
Some native stacks unwind imperfectly, so inclusive call-tree percentages are
not treated as a complete cost decomposition. Raw profiles and operational
artifacts remain private; derived evidence is published without credentials,
cloud identifiers or ownership policy records.
