# Validation

2026-12-08 (UTC). Base: main `c5871a8a`. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result:** the reported hang of `TestSQLFlexPartitionedAggregateHavingInLists` is slow progress on the server, not a driver hang. It reproduced on a dedicated local Flex fixture by limiting the fixture's block device to an EBS gp3 volume's default IOPS, and without the driver by repeated read-only HMGET passes. On the same empty 512 MiB database, the I/O limit alone turned a 33 s run into a 650 s one. The driver and its tests are unchanged.

## Fixture and host

- **Fixture:** created by `go/flex-setup.sh` for this record, with its own Compose project (`adbc-fpa-hang`), container (`redis-adbc-flex-fpa-hang`) and published ports (API 19543, database 19612). Its database 1 listens on port 12000 inside the container only; the host's local benchmark database (host port 12000) was not used.
- **Software:** Redis Software 8.2.6-58, one node, trial license; Redis 8.8.0 (`redis-server-8.8-big2`), Search 8.8.8.
- **Databases**, both Flex v2 (`bigstore_version` 2) with `search_on_bigstore`, `noeviction`, one shard and TLS. The management API reported active 4x QPF for both (6 Search workers, `mnp` routing, 32 connections):

  | Database | Size | RAM (`bigstore_ram_size`) | Use |
  |---|---|---|---|
  | `adbc-flex` (1) | 1 GiB | 256 MiB | the fixture's own database, as in the reported runs |
  | `adbc-flex-512` (2) | 2 GiB | 512 MiB | added for this record: the Flex suite's size, empty before each run |

- **Flex settings:** `big_use_async_io` no, `bigredis-num-io-threads` 8, `bigredis-max-io-ops` 64; keyspace Speedb with `no_block_cache=true` and `use_direct_reads=false`.
- **Host:** macOS 26.7.3 on arm64, Docker 29.10.1 (linux/arm64 VM, about 23.4 GiB and 16 CPUs), Go 1.27.4. The test binary was built from this worktree's base with `go test -c`.
- **Client routes:**
  - On database 1, a macOS binary through the published port.
  - On database 2, a linux/arm64 binary in the fixture container's network namespace (`docker run --network container:…`).
  - The slow mode shows in the server's own counters (HMGETs, prefetches, evictions and device I/O per second), whatever the route.
- **I/O limit:** cgroup v2 `io.max` on the container's device (`254:0`): `riops=3000 wiops=3000 rbps=131072000 wbps=131072000`. That is gp3's 3,000 IOPS and 125 MiB/s, applied to reads and writes separately.
- **Sampling** (scripts outside the repository):
  - every 5 s: INFO everything, per-thread state and CPU, SLOWLOG, FT.INFO, docker stats and host `vm_stat`;
  - every 2 s: the container's cgroup `io.stat` and `memory.stat`, with the shard's HMGET, prefetch, eviction and Speedb counters.
- **Watchdog:** the shard's 2 s software watchdog was on.

## EC2 runs (the reporting session's logs)

All on one m7i.4xlarge host (x86_64, 64 GiB), each fixture 1 GiB with 256 MiB in RAM. Times are when each test ended (UTC, 2026-12-07/08).

| Run | Partitioned­Aggregate | Having­InLists | Candidates |
|---|---|---|---|
| `fa`, full suite | 21.62 s (20:46) | 24.20 s | fail, 12.90 s |
| `base`, full suite | 53.15 s (20:54) | 24.22 s | 31.89 s |
| `pair2/fa`, full suite | 21.43 s (22:40) | 24.21 s | 39.57 s |
| `pair2/base`, full suite | 301.08 s (22:50) | 610.57 s | 337.95 s |
| `slice/fa` | 98.25 s (00:01) | killed by the 11-minute binary timeout | not run |
| `slice/base` | 110.56 s (00:12) | killed by the 11-minute binary timeout | not run |

- Only the partitioned-aggregate tests, which read 196,608 rows each, slowed down. Both trees slowed, so the difference between them is not the cause.
- In the slice runs' timeout dumps, the goroutines in `Pipeline.Exec` were in `[IO wait]` without a duration. Go adds one after a goroutine has waited a minute, so no reply had been awaited that long. The test had run for 8m08s and 8m19s.
- The index count sampled during the slice stall was 1.
- The paired full-suite runs (`fa` with `base`, and `pair2/fa` with `pair2/base`) ran at the same time on the host, so they shared its storage. The slice runs ran one after the other. The host's volume type was not recorded.

## Local runs

`TestSQLFlexPartitionedAggregateHavingInLists`, alone unless noted. The query phase is the stretch with more than 1,000 HMGET/s. Its rates come from the 2 s samples. `max_ram_by_data_ratio` comes from the 5 s INFO samples.

| Run | Database | I/O limit | Result | Query phase | Device reads per HMGET | Evictions per HMGET (dirty) | `max_ram_by_data_ratio` |
|---|---|---|---|---|---|---|---|
| 189-test window[^window] | 1 | none | pass, test 44.66 s | — | — | — | 25.6–157.0 MiB over the window |
| alone (`io1`) | 1 | none | pass, 38.06 s | 52,335 HMGET/s for 24.6 s | 0.20 (1.5 KB) | 1.70 (0.78) | — |
| alone, interrupted[^restart] | 1 | gp3-like | fail at 300.45 s, `EOF` | 3,044 HMGET/s for 182.4 s (median of samples 1,554); reads at 3,000 IOPS | 0.99 (7.8 KB) | 1.06 (0.52) | 111.8–118.3 MiB |
| alone, with leftover data[^leftover] | 1 | gp3-like | pass, 17.75 s | 145,903 HMGET/s for 6.7 s, none evicted | 0.01 | 0 | up to 182.1 MiB |
| alone, empty 512 MiB | 2 | gp3-like | pass, 650.31 s | 2,688 HMGET/s for 552.0 s (median of samples 2,375); reads at 3,000 IOPS | 1.12 (8.1 KB) | 1.79 (0.88) | 127.7–139.9 MiB (42.7 MiB empty) |
| alone, emptied 512 MiB[^flush] | 2 | none | pass, 33.39 s | 59,374 HMGET/s for 24.7 s | 0.15 (1.1 KB) | 1.41 (0.60) | 85.0–136.8 MiB |

[^window]: The window was the 189 tests from `TestSQLExactSums` through `TestSQLFunctionsArgCounts` in suite order. 159 passed, 30 skipped and none failed, in 140 s. In it, `TestSQLFlexPartitionedAggregate` took 11.87 s and `TestSQLFlexPartitionedAggregateCandidates` 24.87 s.
[^restart]: This failure was self-inflicted. Five minutes into the run, a management API update of database 2 (QPF settings) restarted the node's proxy, which closed every client connection. The test and its cleanup `DROP` failed with `EOF`. The rates are from before the restart.
[^leftover]: The interrupted run left its table and indexes behind for later reclamation, so this run started with 405,788 keys. They raised the limit, and the table stayed in RAM.
[^flush]: After the throttled run, database 2 still held 194,830 keys of the dropped table, which was awaiting reclamation, and no indexes. They were removed with `FLUSHALL` (`DBSIZE` 0), so this run started like the throttled one.

The last two rows are the same empty database and test, and differ only in the I/O limit: 33.39 s without it, 650.31 s with it, 19.5 times longer. In both, most rows missed RAM.

In thrash mode:
- **Most reads went to flash.** Prefetches were 0.84–0.95 per HMGET in the completed runs, and 0.67 in the interrupted one. Throttled, device reads stayed at the 3,000 IOPS limit.
- **The scan wrote to flash.** On database 1 unthrottled, 6.1 MB/s of memtable flushes and 14.6 MB/s of compaction input. Speedb's write stall counters (`rocks_flush_writes_stop`, `rocks_flush_writes_slowdown`) stayed 0.
- **The page cache didn't help.** The container's file pages stayed at 63–426 MB across the runs, while the VM had about 18 GiB free (`MemFree`, read after the runs). `workingset_refault_file` stayed 0, and major faults didn't grow.

## Driver-free reproduction

A script run inside the fixture container on database 2 (no driver, no Search index):
1. It loads N hashes with `redis-cli --pipe`: `HSET repro:thrash:<i> id <i> g <i % 4096> q <i % 4096> rowid <i as 20 digits>`.
2. It runs read-only passes of `HMGET repro:thrash:<i> rowid id g q` over every key.
3. It deletes the keys.

Each pass's figures are deltas of the shard's counters and the container's `io.stat`:

| Keys | I/O limit | Per pass | Prefetches | Evictions (dirty) | Device reads | `max_ram_by_data_ratio` |
|---|---|---|---|---|---|---|
| 50,000 | none | 0.1 s | 0 | 0 | 0 | 53 MiB |
| 100,000 | none | 0.2 s | 0 | 0 | 0 | 56 MiB |
| 150,000 | none | 2.2 s | every key | 293,335–301,077 (142,075–150,534) | 5,491–6,105 | 51–52 MiB |
| 196,608 (8 passes) | none | 2.8 s | every key | 391,803–394,830 (190,221–197,516) | 10,501–13,825 | 56–57 MiB |
| 196,608 (2 passes) | gp3-like | 16.3 s | every key | 392,077–398,824 (190,122–196,171) | 44,569–46,354 | 55 MiB |

- From 150,000 keys up, the scan misses on every key and on every pass, with about two evictions per read, one of them dirty.
- The first pass of 150,000 keys already missed on 149,999 of them.
- The limit fell back to 43–45 MiB after each run deleted its keys.

## Server state during the slow mode

From the 5 s samples of the throttled runs (database 1's before the proxy restart, and database 2's):
- **No blocking.** The shard's main thread was sleeping (`S`) at about 5–7% CPU, and the watchdog never fired. `node_wd.log` has only routine entries and the creation of database 2. The shard logs have no watchdog or stall reports.
- **Waiting on flash reads.** `io_job_count_in_thread` was at 64 (`bigredis-max-io-ops`) in 14 of database 1's 19 busy samples and 78 of database 2's 86, with up to 318 keys waiting (`io_keys_waiting`). The I/O threads were mostly in state `D`.
- **No latency signal.** SLOWLOG had FT.SEARCH, FT.CREATE, FCALL and FT.DROPINDEX entries, but no HMGET. `cmdstat_hmget`'s `usec_per_call` stayed at 0–1 µs.
- **Search idle.** No queries ran during the scan. `search_gc_total_cycles` was 0, and `search_used_memory_indexes` was about 77 MB.

## Driver code read

- [`timeout.go`](../../../../go/timeout.go): `defaultReadTimeout` is 5 minutes. go-redis v9.24.0 sets one read deadline per `Pipeline.Exec`, so a dead connection fails after 5 minutes.
- [`transport.go`](../../../../go/transport.go): the execution pool sets `MaxRetries` to -1, so a timed-out pipeline is not resent.
- [`partitioned_aggregate.go`](../../../../go/partitioned_aggregate.go): partitions of 65,536 rows. [`snapshot_delta.go`](../../../../go/snapshot_delta.go): each partition seeks its exact row-ID directory range. [`store.go`](../../../../go/store.go): rows are read with pipelined HMGET.
- [`flex_parallel_reads_integration_test.go`](../../../../go/flex_parallel_reads_integration_test.go): the test has 196,608 rows in 4,096 groups and runs its query 8 times, with 4 query workers.

## Limitations

- The EC2 host's volume type and IOPS were not recorded, and the local limit only resembles gp3. gp3's IOPS are a combined budget, while this limit has separate read and write budgets of 3,000 each.
- The Mac's Docker VM has fast virtual storage, so unthrottled timings there are not EC2 timings.
- The Mac host was under memory pressure. macOS's compressor held 5.9–7.2 GiB, and free memory fell as low as 78 MiB at times, but swapouts didn't grow during the runs. Classifying a run as fit or thrash rests on the server's counters, which don't depend on host speed. The timings are single runs, not repeated measurements, and only indicative.
- `max_ram_by_data_ratio` is a server field whose formula isn't documented. This record reports what it was during each run, not how the server computes it.
- The driver-free script used one connection and 5-field hashes, not the driver's rows with their hidden fields, 4 connections and Search indexes.

## Commands

Run from `go/` (the sampling, throttle and reproduction scripts are outside the repository):

```bash
COMPOSE_PROJECT_NAME=adbc-fpa-hang FLEX_CONTAINER_NAME=redis-adbc-flex-fpa-hang FLEX_API_PORT=19543 FLEX_DB_PORT=19612 FLEX_MEMORY_MB=1024 FLEX_RAM_MB=256 ./flex-setup.sh
```

```bash
go test -c -o root.test .
```

```bash
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go test -c -o root.linux-arm64.test .
```

- **Database 1 runs:** `root.test -test.run '^TestSQLFlexPartitionedAggregateHavingInLists$' -test.count=1 -test.v`, with the fixture's `REDIS_URI` and `SSL_CERT_FILE`.
- **The 189-test window:** `root.test` under `go tool test2json`, with an anchored `-test.run` of those names.
- **Database 2:**
  - created with `POST /v1/bdbs`: 2 GiB, `bigstore_ram_size` 512 MiB, `bigstore`, `search_on_bigstore`, `noeviction`, TLS, port 12001, one shard;
  - then `sched_policy` `mnp` and `conns` 32 were set, the update that restarted the proxy;
  - its runs used `root.linux-arm64.test` with the same flags, in `docker run --network container:redis-adbc-flex-fpa-hang`.

## Cleanup

- The I/O limit was removed (`io.max` back to `max`).
- The driver-free script deleted its keys. Database 2 was emptied before the unthrottled control run.
- After the last run, the fixture's server logs were saved, and the fixture was removed with `docker compose --profile flex down redis-flex` under its own Compose project. It left no volumes.
