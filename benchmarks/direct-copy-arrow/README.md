# PostgreSQL COPY, native Redis and Arrow over direct TCP

This standalone benchmark compares loading and reading 1,000 and 10,000 rows
with 105 typed columns. It uses the merged Redis ADBC dynamic-batching driver
and Arrow module. Results and verified settings are recorded under `results/`.
See the [merged-main rerun](results/2026-12-17-merged-main/README.md) for the
latest matched EC2 timings and observed request counts.
The [patched Redis core rerun](results/2026-12-17-patched-core/README.md)
uses the Redis Open Source prototype and compares the same full matrix with
PostgreSQL.

The default paths are PostgreSQL binary COPY FROM/TO, go-redis HSET/HMGET
pipelines, go-redis MULTI/EXEC pipelines, ARROW.HSET.TYPED/ARROW.HMGET, and explicit
ADBC live, unmanaged and managed modes. Managed mode is an end-to-end publication
control: its write path has different batching and snapshot semantics.
The direct Arrow headline uses the typed command, not ARROW.HSET.IPC. An optional
module-ipc path exists in the harness but is not part of the measured matrix.

## Data and timing

Every path receives identical data: 49 integer columns including the ID,
32 strings, 12 dates and 12 timestamps at microsecond precision. Every returned
field is checked and all engines must produce the same canonical SHA-256 digest.
There are no NULLs, duplicate IDs, updates or variable-width outliers.

Inputs start as prebuilt typed Go rows. Load timing includes constructing Arrow
records or native Redis arguments, client encoding, network submission and server
acknowledgment. PostgreSQL COPY uses one committed operation. Arrow and native
Redis may use multiple acknowledged batches. A separate `ready_seconds` includes
checking independent row/index visibility. Explicit connection/table/index setup, registration, fixture generation and Go
GC are outside the clocks. Lazy pool initialization and automatic managed
index-generation/publication work triggered by the operation remain timed.
Native Redis and pgx clients span the trial loop; ADBC handles are rebuilt per
trial to isolate table/catalog configuration. Each trial uses fresh data.

Read timing includes full transfer, decoding and conversion to canonical Go
strings. Validation and sorting by ID happen afterward. Reads are warm and follow
loads immediately. Native Redis and direct Arrow reads use known keys; ADBC and
PostgreSQL enumerate their tables. This is an application/API comparison, not a
claim of identical isolation, full-scan work, wire formats or maximum saturation.

With secondary indexes enabled, all 105 fields have Search NUMERIC/TAG indexes
or PostgreSQL B-trees. Without secondary indexes, PostgreSQL still has the ID
primary key; Redis still uses HASH keys, and ADBC may retain discovery/control
structures and nonindexed Search schema attributes. These are different index
implementations. ADBC managed tables include publication and snapshot metadata.

## Network and resources

Use task-exclusive instances of the same machine type and disk configuration.
The recorded EC2 instances use default AWS tenancy and are exclusive to this
task; they are not AWS physical Dedicated Hosts. Run both engines sequentially
on each host, in opposite orders across the two
hosts. Pin servers to CPUs 0–3 with 16 GiB; clients to CPUs 4–7 with 4 GiB and
GOMAXPROCS=4. Both data directories must be bind mounted from the same class of
persistent disk. Disable swap. Stop the inactive engine.

The benchmark client shares its server's network namespace:

```sh
docker run --rm --user 0 --network container:SERVER --cpuset-cpus 4-7 \
  --memory 4g --memory-swap 4g --env-file /private/benchmark.env \
  -e GOMAXPROCS=4 -v /private/run:/run/bench \
  --entrypoint /run/bench/bench-linux-arm64 PINNED_IMAGE \
  -engine redis -host host_a -exclusive-fixture \
  -output /run/bench/redis-measured.jsonl
```

Redis must target `127.0.0.1:<physical-shard-port>`, **bypassing the Redis Software
network proxy**. Use an explicitly authenticated shard-local ACL user on an
owned disposable fixture. Confirm the target listening socket is owned by
`redis-server`. The harness also requires CONFIG port to match the client target;
it refuses proxy/port-mapped endpoints. PostgreSQL uses `127.0.0.1:5432` in its own
container namespace, with the target listener owned by `postgres`. Both routes
use plaintext loopback TCP without Docker published-port forwarding. Management
ports and a Software proxy may exist for setup but carry no benchmark data.

Redis Software must have active verified 4x QPF and six Search workers. The proxy
is bypassed, so these results must not attribute speedups to proxy acceleration.
Require Redis native appendonly=yes/appendfsync=always and PostgreSQL
fsync/synchronous_commit/full_page_writes=on. Disable automatic AOF rewrite;
use PostgreSQL shared_buffers=4GB, max_wal_size=8GB and checkpoint_timeout=1h.
This verifies configured durability, not simulated crash recovery.

## Dynamic batches and request accounting

ADBC uses `adbc.redis.arrow_insert_batch_rows=auto` and the fastest Arrow profile.
Direct module calls rediscover ARROW.LIMITS before each batch and respect row,
value and byte limits. The default comparison uses 4,096 rows, 1,048,576 values,
an 8 MiB request budget and a 16 MiB reply budget on one physical shard.

Native Redis uses a 4,096-row target and an 8 MiB complete RESP request-buffer
budget. The module budget counts payload/key/guard data rather than the entire
RESP frame. Actual native write batches may therefore contain fewer rows. This
budget-scope difference is explicit; requests are not assumed to have equal byte
sizes. Native read requests use HMGET pipelines, and direct module reads discover
projection limits. The fixture puts its source HASH keys under a common hash tag.
On the merged fastest driver, eligible live and unmanaged reads use
`ARROW.HMGET.PRESENT` in bounded pages. The driver retains its per-row
`ARROW.HGETALL` reader for other key layouts. Managed reads have their own
projection and snapshot protocol. Report the observed read and publication
batches alongside the insert limits.

Use `-shape-probe` for **separate untimed** MONITOR instrumentation. Only sanitized
command names, argument byte counts and row counts are journaled; no keys or
payloads. Never enable MONITOR during measured trials. Measured trials also record
INFO commandstats deltas and their effective ARROW.LIMITS snapshots.

## Build, run and summarize

From this directory, using the repository's declared Go toolchain:

```sh
go test -count=1 ./...
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags '-s -w' -o bench-linux-arm64 .
```

Set REDIS_URL to the direct shard URI with explicit username/password, plus
REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed after verifying the owned fixture's
policies; keep these in a private environment file. PostgreSQL uses PG_URL with
sslmode=disable. Never commit credentials or operational cloud metadata.

Run the example above with `-engine postgresql` and a fresh output filename for
PostgreSQL, and separately with `-shape-probe` for request verification. The
harness refuses existing output files. `-exclusive-fixture` acknowledges that
Redis data/indexes or the benchmark PostgreSQL table will be destroyed. Defaults
are both record counts, both index modes, all applicable paths, one warmup and
seven measured repeats with seeded shuffled order.

Collect each host's measured journals as `host_a-redis-measured.jsonl`,
`host_a-postgresql-measured.jsonl`, and corresponding host_b files. Then run:

```sh
python3 summarize.py results/RUN_DATE
```

The summary rejects missing/duplicate trials, unexpected dynamic limits, invalid
rows and mismatched cross-engine digests. It excludes warmups and shape probes,
and emits per-host and pooled medians, latency quartiles and throughput. Pooled
cells contain 14 measured trials; host-specific cells contain seven.

`BENCH_ALLOW_NONDURABLE_SMOKE=1` exists only for correctness smoke checks on
local disposable fixtures. Results using it are not accepted performance evidence.
No compatibility or speed claim should be drawn from such smoke timings.

## Profiling and historical encoder correction

See [the load/read profiling study](profiling/README.md) for CPU, allocation,
persistence and storage-layout controls plus tested driver/module improvements.

The original December17 direct-module encoder unnecessarily converted numeric
values to decimal strings and parsed them back. Its measured overhead is retained
in the historical journals and sealed baseline source archive. Current normal
runs encode numeric Go values directly; wire-equivalence tests verify identical
payload bytes. `profile -encoder original` explicitly retains the old encoder
for attribution, while `profile -encoder typed` uses the corrected control.
The production ADBC encoder already kept numeric data typed and did not have
this harness artifact. Current source changes do not rewrite historical timings.


### Immutable segment control

The [dedicated EC2 follow-up](follow-up/README.md) compares segments, native
Redis and direct Arrow HASHes at 1,000 and 10,000 rows. It also measures bulk
SQL source projection and the typed HASH writer candidate.

The profiling harness also supports `-mode module-segment` on a disposable
Redis Software fixture. Run 1,000- and 10,000-row load and read cases on the
same direct shard listener as the unindexed `module-typed` and `native-tx`
controls. For example, with the direct-shard credentials in `REDIS_URL`:

```sh
go run . profile -engine redis -mode module-segment -stage load -rows 10000 \
  -iterations 8 -cpu-profile=false -alloc-profile=false -exclusive-fixture \
  -out-dir /tmp/segment-load-10000
```

This mode builds the same 105-column fixture as immutable V3 IPC pages, using
Int64, dictionary UTF-8 and native microsecond timestamps. Date values store
signed epoch days and Int32 values widen to Int64. It checks command
acknowledgments, stored page count, projected types, row order and each value.
The normalized digest matches the HASH modes. Run each case in a fresh output
directory. Iteration 0 is the warmup, as in the other profile modes.

Each load includes shard limit discovery, record construction, IPC encoding
and durable `ARROW.SEGMENT.SET.V3` acknowledgments. Each read includes discovery,
`ARROW.SEGMENT.PROJECT` for all fields, IPC decoding and value normalization.
The client bounds page sizes with the discovered row and byte budgets and the
structural 8 MiB IPC limit, with reply headroom for re-encoding. It slices reads
at the discovered segment output ceiling. The journal records per-command rows
and argument bytes, total projection reply bytes and summed Redis
`MEMORY USAGE` for segment pages. The memory queries and full value validation
run outside the operation timer.

The segment result measures a different application storage contract. One
immutable module key contains many rows. Native per-row HASH updates, Search
index maintenance, ADBC catalog publication and snapshot work are outside this
control. Pass the ordinary comparison's separate managed ADBC mode to measure
those driver publication costs.

### Neighbor GET latency during a typed load

See the [Redis core fast-path experiment](core-fastpath/README.md) for the
matched 10,000-row load, HASH memory, and GET latency comparison.

Use the direct `profile` runner with `-engine redis -mode module-typed
-encoder typed -stage load -rows 10000`. Keep the same discovered limits and
durability settings across compared servers. For a separate pressure run, add
`-neighbor-get-rate 500 -neighbor-get-idle 1s`. For per-HASH memory, add
`-hash-memory-samples 100` to either run. Disable CPU and allocation profile
collection for the throughput and latency comparison.

The pressure run performs an idle control immediately before each load and
schedules matching `GET` requests throughout the timed load. The sampler reads
an existing string over a separately authenticated loopback connection. It
measures latency from the scheduled request time through the full response,
including delay before send. Responses are drained after the load ends so
requests queued behind a long write remain represented. The journal includes
scheduled, sent, successful, failed or unsent, and after-window counts, plus
raw successful latency samples in nanoseconds. Compare pooled quantiles from
those samples and report failures separately. The native `MEMORY USAGE`
samples span the row keys at even intervals and record the reported encoding
for every sample. Memory queries and row validation run outside the timed
load and GET windows.
