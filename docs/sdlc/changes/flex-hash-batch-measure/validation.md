# Validation

2026-12-09 (UTC), on `main` `ba2ece47`. See [intent](intent.md),
[spec](spec.md) and [plan](plan.md). Raw records are in [results](results/);
[fbm_summary.py](fbm_summary.py) produces the scan tables below from them.

## Outcome

**Keep batch reads refused in Flex mode.** Batch reads were slower or no
faster in every measured shape: up to 21% slower on a table more than five
times the RAM tier, and 11–80% slower on one held in the RAM tier. Every
call succeeded, and none blocked the shard. Batches also raised other
clients' latency and the shard's CPU per row. Under the decision rule, the
refusal stays. So there is no enabling branch, and `make -C go
test-flex-uri` was not needed: production behavior is unchanged.

## Environment

- **Fixture.** A dedicated `flex-setup.sh` fixture with its own Compose
  project, container name and ports. Redis Software 8.2.6-58
  (`redislabs/redis:latest`, image created 2026-11-18), aarch64, 16 cores,
  in Docker Desktop on macOS. The management API reported the following
  before any run ([fixture.json](results/fixture.json)): database `adbc-flex`,
  version 8.8.0, Search 8.8.8, Flex v2 (`bigstore_version` 2) with
  `search_on_bigstore`, 16 GiB with a 1 GiB RAM tier, one shard,
  `noeviction`, TLS, QPF active with `scaling_factor` 4, 6 Search workers,
  `mnp`, 32 proxy connections.
- **Client.** The Linux arm64 test binary
  (`GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c`) ran in an
  `ubuntu:24.04` container on the fixture's network namespace
  (`--network container:<fixture>`). It connected to `rediss://…@localhost:12000`
  through the Software proxy, with no published port and no macOS network
  route in the path.
- **Host.** During the scans, primitives and limits checks, the macOS
  compressor held 16.6–19.3 GiB. Per run, compression stayed at or below
  23 MiB/s and decompression at or below 46 MiB/s, with no swapouts. Runs
  that [mac-host-memory-timing](../mac-host-memory-timing/validation.md)
  found host-limited decompressed 383–1,437 MiB/s. So host memory was steady. One
  other Software container shared the Docker VM, at 20–34% of one CPU, and
  so did short-lived containers. Runs alternated modes (A B B A A B), so
  neither mode got the quieter periods.
- **Flash.** Flash is a file inside the Docker VM, cached by the VM and
  the Mac. Absolute rates are not EC2 NVMe rates. Only the comparison between
  modes on the same fixture is evidence.

## Tables

Both tables were created by one Arrow `create` (one segment), with ClickBench's
105 `hits` columns and generated values, indexing only `watchid`
([loads.jsonl](results/loads.jsonl)).

| Table | Rows | Load | `MEMORY USAGE` per row | Placement |
|---|---:|---:|---:|---|
| `fbm_ram` | 60,000 | 16.3 s | ~6.2 KB | All cached after one cold pass |
| `fbm_flash` | 900,000 | 254.8 s | ~6.2 KB | ~5.6 GB in RAM form; every scan reads ~900k values from flash |

Flex's average flash value was about 1.9 KB. After `fbm_ram` was loaded, all
of its rows were on flash: the cached-value cap (`max_ram_by_data_ratio`) was
189 MB then. Once the 900k-row load raised the cap, one cold pass (11.17 s,
60,009 flash fetches) cached all of `fbm_ram`. The cap's growth with dataset
size is the same behavior recorded in [Flex scope](../../../redis-flex.md).

## Scans

Medians of three runs, with all three values in parentheses. "Batch" is
`adbc.redis.hash_batch_reads=true` with the test-only gate set; "legacy" is
the per-row `HMGET` pipeline that Flex mode uses today. Every run of a shape
returned the same digest in both modes. CPU is from the shard's threads in
`/proc` over the run. The probe is a `GET` of a small hot key every 5 ms on
its own connection.

### RAM tier: `fbm_ram`, 20 passes per run (1.2M rows)

From [ram-repeat.jsonl](results/ram-repeat.jsonl):

| Query | Workers | Mode | Seconds | Rows/s | Shard main CPU s | Probe p99 ms |
|---|---:|---|---:|---:|---:|---:|
| narrow | 1 | legacy | 4.91 (5.03, 4.91, 4.91) | 244,506 | 4.1 | 1.30 |
| narrow | 1 | batch | 5.47 (5.60, 5.47, 5.43) | 219,181 | 4.7 | 1.84 |
| narrow | 32 | legacy | 4.23 (4.23, 4.23, 4.24) | 283,449 | 4.2 | 19.79 |
| narrow | 32 | batch | 4.81 (4.92, 4.80, 4.81) | 249,376 | 4.7 | 44.93 |
| wide | 1 | legacy | 20.66 (20.08, 21.02, 20.66) | 58,086 | 19.2 | 1.37 |
| wide | 1 | batch | 37.09 (37.09, 38.30, 37.09) | 32,356 | 30.3 | 7.25 |

Batch reads were 11% slower on narrow reads with one worker, 14% slower
with 32, and 80% slower on `SELECT *`. They also took more main-thread
CPU, the most on 107-field replies. That matches the broad-query regression
in the EC2 RAM-mode experiment that
[hash-batch-reads](../../../hash-batch-reads.md) records. Single-pass runs ([ram-single.jsonl](results/ram-single.jsonl))
agree, for example wide 1.03 s legacy against 1.85 s batch. `SELECT *` runs
on one reader (`select_scan`, worker grant 0), so 32 workers equal one. The
repeat set has no wide 32-worker row.

### Beyond the RAM tier: `fbm_flash`, one pass per run (900k rows)

From [flash.jsonl](results/flash.jsonl):

| Query | Workers | Mode | Seconds | Rows/s | IO-thread CPU s | Main CPU s | Read IO queue | Probe p99 ms |
|---|---:|---|---:|---:|---:|---:|---:|---:|
| narrow | 1 | legacy | 174.64 (170.52, 174.64, 175.00) | 5,153 | 1,051 | 36.2 | 43–45 | 1.23 |
| narrow | 1 | batch | 180.66 (182.48, 180.66, 179.03) | 4,982 | 1,078 | 38.3 | 107–108 | 3.54 |
| narrow | 32 | legacy | 179.69 (150.83, 179.69, 181.18) | 5,009 | 1,135 | 36.1 | 119–155 | 1.32 |
| narrow | 32 | batch | 179.57 (179.43, 179.57, 179.86) | 5,012 | 1,132 | 36.8 | 3,931–3,988 | 2.33 |
| wide | 1 | legacy | 151.39 (148.47, 151.39, 156.56) | 5,945 | 573 | 58.0 | 6–58 | 1.40 |
| wide | 1 | batch | 183.32 (183.32, 181.21, 184.55) | 4,909 | 1,089 | 56.0 | 88–89 | 3.34 |

"Read IO queue" is the range of `bigstore_inst_avg_read_io_queue` means
over the runs.

- Every run fetched about 900,000 values from flash, at 5,000–6,000 per
  second in both modes. The exception was the first legacy 32-worker run. It
  fetched 754k values from flash, the rest were cached, and it took
  150.83 s. Each run also counted about 900k dirty evictions, yet wrote only
  about 26 MB (metadata) against 1.70 GB read.
- The shard's eight `bigstore` IO threads used about 6 cores, almost all of
  it user CPU (thread state R, rarely D), except in legacy `SELECT *`: under
  4 cores, at the highest fetch rate. The main thread was mostly idle. The
  fetch rate stayed in the same range however many cores the IO threads
  used. So the limit is the flash fetch path (the IO threads and the
  VM-backed flash file), not round trips or command dispatch, which are all
  that batching removes.
- Per value fetched, narrow per-row reads cost the IO threads about twice
  the CPU of wide ones, here and in the primitives below. This was not
  explained.
- Batch reads made the read IO queue deeper, 25–33 times with 32 workers,
  without raising the fetch rate. On `SELECT *` they nearly doubled
  IO-thread CPU (1,089 against 573 s) and ran 21% slower.
- 32 workers were no faster than one in either mode.
- `SELECT *` runs' driver diagnostics are partial in both modes (1,838
  `FCALL_RO` in batch runs, 69,634 `HMGET` in legacy runs): a streamed query
  writes them when `ExecuteQuery` returns. The shard's fetch counters cover
  the whole scan.

## Primitives on `fbm_flash`

One call at a time over a cold 20,000-row range, then the same range again
(now cached), with the probe running. There were two passes, each over its
own ranges ([primitives.jsonl](results/primitives.jsonl)). Narrow reads take
4 fields, wide reads 107.

| Pattern | Rows per call | Cold rows/s | Cold call p50 / max ms | Hot rows/s | Probe max ms |
|---|---:|---:|---:|---:|---:|
| `HMGET` pipeline, narrow | 1,000 | 5,168–5,206 | 192–195 / 203 | 207,509–243,767 | 2.9 |
| `HMGET` pipeline, narrow | 128 | 5,136–5,167 | 25 / 32 | 187,050–191,277 | 1.4 |
| `FCALL_RO`, narrow | 128 | 4,952–4,991 | 26 / 35 | 164,790–180,683 | 1.8 |
| `HMGET` pipeline, wide | 1,000 | 5,534–5,971 | 168–181 / 196 | 48,453–52,741 | 1.9 |
| `HMGET` pipeline, wide | 38 | 5,787–5,817 | 6 / 17 | 39,279–39,625 | 2.4 |
| `FCALL_RO`, wide | 38 | 4,969–5,063 | 7–8 / 16 | 24,605–26,999 | 4.1 |
| `FCALL_RO`, wide | 128 requested | 4,306–4,531 | 14–15 / 29 | 25,319–26,883 | 3.0 |

Cold, batching was 3–5% slower than per-row reads at four fields and 12–15%
slower at 107. Requesting 128 wide rows returned a confirmed prefix of about
64 per call (310 calls). The next call declared the rows it had not returned
again, by then in RAM, and these calls were 9–15% slower than 38-row calls. Hot, batching was
3–14% slower narrow and 31–38% slower wide.

## Blocking and refusal

- No call was refused, cold or hot, at any key count or row size, and none
  of the RAM-tier or flash scans failed.
- A cold `FCALL_RO` took 7–35 ms, waiting for its declared keys to load. The
  probe on another connection never exceeded 4.1 ms during the primitives,
  and no probe passed 10 ms. Waiting for flash blocks only the calling
  client; the main thread keeps serving others.
- During scans, batch reads raised the probe's tail latency: narrow 32
  workers on the RAM tier 44.9 ms p99 against 19.8, and `SELECT *` 7.25
  against 1.37. On the flash table it was 2.3–3.5 against 1.2–1.4 ms. The
  maximum stayed at or below 28 ms in both modes there. A function call
  holds the main thread longer than one `HMGET`, so other clients' commands
  wait behind it.

## Function limits

These checks called the function directly on synthetic canonical row keys in
a throwaway schema ([limits.jsonl](results/limits.jsonl)).

- **Arguments.** A request stays under the client's 64 KiB target, which
  covers 128 keys and the field list. So the 24 MiB function-argument ceiling
  on Flex never applies.
- **Replies and the Lua heap.** The function reads a row into the Lua heap,
  then checks the reply budget. It stops at the first row that would exceed
  it, so a call holds at most one oversized row beyond its confirmed prefix.
  - 128 rows of 107 fields, about 7.7 KB of reply each, returned a 34-row
    prefix in 2.1–6.8 ms (38 requested keys: 34 too).
  - On `adbc-flex`, with a 256 MiB effective Lua limit (25% of the RAM tier),
    12 calls of 8 keys over 20 MiB rows returned a two-row prefix or no rows
    in 27–33 ms.
    For a call with no rows, the client reads that row with `HMGET`.
  - 7 MiB rows that a full scan had evicted to flash (130 flash fetches,
    15.4 MB) took 9–22 ms per call.
  - A second database, `adbc-flex-small` (1 GiB with a 256 MiB RAM tier,
    effective Lua limit 64 MiB, QPF 4x verified), ran 12 back-to-back
    calls on 24 MiB rows in 32–39 ms.
  - Nothing was refused. `used_memory_vm_functions` was 21.4 MB on
    `adbc-flex` and 25.6 MB on the small database afterwards. `INFO`'s
    `used_memory_lua` stayed 32,768 bytes, because it measures the EVAL VM,
    not the Functions VM.
- So the limits do not block batch reads on Flex. The refusal stays for
  speed and other clients' latency.

## Why batching does not help on Flex

On Flex, each row costs one value fetch: from flash through the IO threads,
or from the RAM cache. Batching removes per-row round trips and command
dispatch, and they were not the bottleneck here. In its place it adds Lua
reply construction on the main thread and deeper IO queues. A faster Flex
scan has to reduce the value fetches or the IO-thread work per row.

## Checks

- `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: all packages ok
  (root package 48.8 s).
- `gofmt -l` on the changed Go files: no output. `go vet ./...`: no
  findings.
- On the Flex fixture, through the network-namespace runner: all ten
  `TestHashBatch*` tests passed, including `TestHashBatchEligibility` (Flex
  refusal, gate unset) and `TestHashBatchSoftwareSQLVisibilityAndCorruption`.
  `TestFlexHashBatchMeasure` skips without `FBM_ACTION`.
- Every scan's digest matched across modes and runs.
- Three early `fbm_ram` narrow 32-worker legacy runs exited 1 under a check
  later corrected. That check required exactly zero `FCALL_RO` in legacy
  mode, but snapshot pins issue 2–33. Their data and digests are valid. The
  test now compares `HMGET` commands with processed rows instead.

## Not run and limits

- `make -C go test-flex-uri`: production behavior is unchanged. Only the
  measurement test sets the gate, and `TestHashBatchEligibility` fails if
  anything leaves it set.
- EC2 NVMe flash, more than one shard, the Cluster API, larger RAM tiers and
  real ClickBench data were not measured. NVMe would make flash reads
  cheaper. That favors batching only if the fetch path stops being the
  limit, which this host cannot show.
- The RAM default of `adbc.redis.hash_batch_reads` was not revisited.

## Reproducing

From `go/`, with a disposable Flex fixture:

```bash
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go test -c -o build/fbm/redis.test .
```

```bash
FBM_BIN=$PWD/build/fbm FBM_CA=$PWD/build/flex-test-tls/ca.pem FBM_URI='rediss://default:<password>@localhost:12000/0' python3 ../docs/sdlc/changes/flex-hash-batch-measure/fbm_measure.py out flash-legacy:FBM_ACTION=scan,FBM_TABLE=fbm_flash,FBM_MODE=legacy,FBM_QUERY=narrow,FBM_WORKERS=1
```

```bash
python3 ../docs/sdlc/changes/flex-hash-batch-measure/fbm_summary.py out/results.jsonl
```

The runner reads the fixture container, shard and management API from
`FBM_CONTAINER`, `FBM_SHARD`, `FBM_API` and `FBM_API_AUTH`. Load the tables
first with `FBM_ACTION=load` (`FBM_TABLE`, `FBM_ROWS`). The comments on
`fbmPrimitive` and `fbmLimits` in the test describe the `primitive` and
`limits` actions.
