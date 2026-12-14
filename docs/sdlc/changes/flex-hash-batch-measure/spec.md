# Spec

2026-12-09 (UTC). See [intent](intent.md), [plan](plan.md) and
[validation](validation.md).

## Measured paths

- **Per-row reads (Flex mode today).** `fetchHashValues` falls back to
  `legacyHashValues`: one pipelined `HMGET` per row, `pipelineChunk` rows per
  round trip.
- **Batch reads.** `hashBatchRead` (`FCALL_RO`, `no-writes`): up to 128
  declared row keys per call, at most 128 fields, a 64 KiB request target and
  a 256 KiB reply target. At 107 fields (`__rowid`, ClickBench's 105 columns
  and the deletion marker) the client puts `262144 / (64 × 107)` = 38 rows in
  a call; at five fields, 128.

## Test-only gate

`hashBatchFlexMeasurement` (an `atomic.Bool` in `go/hash_batch_read.go`)
lets `hashBatchEligible` admit Flex mode. Only
`TestFlexHashBatchMeasure` sets it, and only with `FBM_ACTION` set; every
other eligibility rule is unchanged, so production behavior is unchanged and
`TestHashBatchEligibility` still requires the Flex refusal.

## Workload

- ClickBench's `hits` schema (105 columns, lower-cased names, BIGINT/INTEGER/
  SMALLINT/TEXT/TIMESTAMP/DATE) with deterministic generated values: URLs over
  64 bytes (so row HASHes use the hashtable encoding, as real `hits` rows do),
  titles, sparse referers and search phrases, short codes and empty strings.
  `MEMORY USAGE` of a row is about 6.2 KB; Flex's average flash value is about
  1.9 KB.
- Managed tables created by one Arrow `create` (one segment), indexing only
  `watchid`. The pilot indexed all 105 columns; the scans below don't use
  the index, and a 105-column disk index is a separate load cost.
- `fbm_ram`: 60,000 rows, about 374 MB in RAM form, under the 1 GiB RAM tier.
- `fbm_flash`: 900,000 rows, about 5.6 GB in RAM form, over five times it.
- Queries: **narrow**, ClickBench Q3's shape
  (`SELECT SUM(advengineid), COUNT(*), AVG(resolutionwidth)`, five fields per
  row, 128 rows per call); **wide**, `SELECT *` fully fetched (107 fields,
  38 rows per call). One worker (`query_workers=1`) and 32.

## Measurements per run

- Wall time from `ExecuteQuery` to the released reader, rows, and a result
  digest that must match across modes.
- The driver's diagnostics: `redis_fcall_ro_commands`,
  `redis_hmget_commands`, `redis_pipeline_executions`, processed rows,
  worker grant and plan.
- A probe: one `GET` of a small hot key every 5 ms on its own connection.
  A request queued behind a busy shard main thread waits, so its tail
  latency shows whether a call blocks the shard.
- Shard `INFO` deltas: process and main-thread CPU, `big_io_reads`,
  `big_io_read_bytes`, `ram_fetch_hit_ratio_flash`/`_ram` (fetch counts),
  clean and dirty evictions, prefetch and head-of-line counters.
- Shard CPU by thread name (`/proc/<pid>/task`): main, `bigstore:N` IO
  threads, `speedb`, Search workers.
- The management API's 1-second Flex rates, sampled every 2 s:
  `big_fetch_flash`, `big_fetch_ram`, `big_blocking_reads`,
  `bigstore_inst_avg_read_io_queue`, `big_ram_dirty_evictions`.
- The macOS host's `vm_stat` (compressor size, compression rates) at each
  run's start and end: runs with heavy compression are host-limited.

## Limits checks

The function is called directly on synthetic canonical row keys (schema
`fbmlimits`): 128 rows of 107 fields in one call (beyond the client's own
38-row bound), and rows of 20 MiB and 7 MiB, which the function reads into
the Lua heap before its reply budget stops it, repeatedly, with RAM-resident
and flash-resident values. A second, smaller database (1 GiB with a 256 MiB
RAM tier, so a 64 MiB effective Lua limit) repeats the large-row calls with
24 MiB rows. Any refusal and the Functions VM's memory
(`used_memory_vm_functions`; `used_memory_lua` measures the EVAL VM) are
recorded.

## Decision rule

Enable only if batch reads are faster in every measured shape, with no new
refusal or shard stall and identical results. Otherwise keep the refusal and
record the evidence.

## Risks

- One local host: client and server share a 16-CPU Docker VM, and "flash" is a
  file in the VM, cached by the VM and the Mac. Absolute rates are not EC2
  NVMe rates; the comparison is between modes on the same fixture.
- Host memory pressure distorts timings; runs alternate modes (A B B A A B)
  and record the host compressor.
