# Validation

Evidence from 2026-12-01 (UTC), recorded 2026-12-02. See [intent](intent.md), [spec](spec.md), [plan](plan.md).

**Result.**
- **Q16 slowed with host compression.** It was 12.6–15.0 s in the early morning and 24–211 s later in the day, on the same fixture, settings and driver. That afternoon, every sampled run decompressed 383–1,437 MiB/s on the host during the query.
- **No remedy restored the morning's timings.** Lowering the VM's memory, rebooting the Mac and doing a fresh load each helped. After all three, Q16 took 92.6 s while the host decompressed 464 MiB/s.
- **Q16's rows matched DuckDB in every probe.** The slowdown changed time, not results.

## Environment

- **Host.** Apple M5 Max, 36 GiB, macOS 26.7.3 (25G342).
  - Docker Desktop 4.100.1 (engine 29.9.3, 16 CPUs), after the app updated itself at 20:10. The earlier version was not recorded.
  - VM memory: 32,950 MiB until 20:10, then 24,576 MiB.
- **Server.** Redis Software 8.2.6-58 in one container (memory limit 20 GiB): Redis 8.8.0 Flex, 1 shard, 64 GiB with an 8 GiB RAM tier.
  - Active 4x QPF verified through the management API (6 Search workers), `noeviction`, TLS, AOF every second.
  - Data: TPC-DS SF1, with the SF 0.1 schema also loaded.
- **Client.** `adbc-olap-release-client:20261123`, 4 CPUs and 8 GiB without swap. It ran in the server's network namespace (`--network container:`), the Linux namespace route, not the macOS published-port route.
- **Driver.** A Linux ARM64 library built from main `a3ed3db0`, the same driver code as `f6dc832b`. SHA-256 `f7a798f55318e273ed605af6eee18662c6637419931c6483035130427f9d5e86`.
- **Probe.** A local helper, not committed, that runs one query once through the Redis ADBC driver with a 300 s deadline, fetches every row and compares the rows with DuckDB's. It is not the harness's warm-up plus three timed runs.
  - Q78's comparison uses the raw DuckDB reference, without the harness's correction from [#749](https://github.com/redis/redis-adbc-driver/issues/749). So its `equal: false` is expected, and its rows were not validated; its times are timing only.
  - Host rates are `vm_stat` `Decompressions`/`Compressions` deltas × 16 KiB over the stated span.

## Timeline

| UTC | State | VM (MiB) | Host idle before (decompress / compress MiB/s; swap) | Q16 (s) | Host during Q16 | Q78 (s) | Host during Q78 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| 00:52–02:13 | Harness pass (`run.py`, 60 s deadline) | 32,950 | not sampled | refused at 60 s | not sampled | 24.95, 25.60, 30.00 timed (warm-up 26.58) | not sampled |
| 02:17–02:21 | Six probes right after it | 32,950 | not sampled | 12.64–15.00 (12.84 and 13.20 with this driver build) | not sampled | — | — |
| 16:27–17:08 | Same database; compressor 16.5 GiB, swap 8.9 of 10 GB | 32,950 | 105 / 0.2 | 201.5, 191.1 | 383 / 433 (the 191.1 s run) | 159.7, then 76.4, 79.8, 72.3, 73.6 | not sampled |
| 19:52 | Database recreated and freshly loaded (18:31–19:41) | 32,950 | 352 / 438; swap 9.9 of 11 GB | 210.5 | 1,437 / 1,458 | 103.9 | 1,752 / 1,827 |
| 20:01 | Re-probe | 32,950 | 273 / 169; swap 9.6 of 10 GB | 24.3 | 1,356 / 1,388 | 42.6 | 1,673 / 1,737 |
| 22:13 | Docker Desktop restarted (its update); VM reduced; shard reloaded from its AOF base | 24,576 | 120 / 129; swap 5.9 of 7 GB | 171.6 | 794 / 827 | 80.4 | 1,062 / 1,065 |
| 23:33 | Mac rebooted; database recreated and freshly loaded (22:52–23:31) | 24,576 | 25 / 71; no swap | 92.6 | 464 / 521 | 42.0 | 1,210 / 1,292 |

Notes:
- **Morning Q16 was not consistently fast.** The morning harness pass refused Q16 at its 60 s statement deadline. The six probes right after it took 12.6–15.0 s. Neither was sampled for host compression.
- **Inside the VM nothing looked wrong at 17:04.** The shard was idle, with 17 GB RSS and 18.7 GB of Search index memory, unchanged since the day before. Only about 5 GiB of the VM was resident on the host.
- **The VM process was half resident after the 24 GiB change.** Just after the 22:13 probes it had 12.5 GiB resident of its 24 GiB, with 11.7 GiB in the host compressor. The largest other processes used under 0.6 GiB each.
- **After the reboot, the load alone brought the compression back.** Host compressor and swap, sampled every minute during the fresh load:

| UTC | Compressor (GiB) | Swap used |
| --- | --- | --- |
| 22:52 (load start) | 1.68 | 0 |
| 23:01 | 16.20 | 0 |
| 23:11 | 11.68 | 0 |
| 23:21 | 9.51 | 0 |
| 23:30 | 12.42 | 0 |
| about 23:36, after the probe | 15.64 | 0 |

## Not established

- **Why macOS compresses a VM that fits in RAM.** It keeps compressing a 24 GiB VM on a 36 GiB host with no swap in use. One untested explanation: the VM's disk reads also fill the host's file cache. The container read 334 GB in the two hours after it started at 20:12.
- **The threshold.** No valid run was sampled. The 100 MiB/s line in the [spec](spec.md) is a proposal: it sits below every sampled slow run (383 MiB/s and up) and near the 105 MiB/s idle reading of the bad state.
- **Q78's results** in these probes (see Probe above).
