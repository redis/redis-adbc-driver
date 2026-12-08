# Plan

2026-12-07/08 (UTC), base main `c5871a8a`; see [intent](intent.md), [spec](spec.md), [validation](validation.md).

1. Read the code path in the goroutine dump and the client's timeout and retry settings, to tell a dead connection from slow progress.
2. Start a dedicated fixture with `go/flex-setup.sh` (own Compose project, container name and ports; 1 GiB with 256 MiB in RAM) and verify Flex v2, Search on disk, `noeviction` and active 4x QPF through the management API.
3. Run the test alone, then the 189-test slice (`TestSQLExactSums` through `TestSQLFunctionsArgCounts`), sampling the shard every 5 s: INFO (memory, Flex/Speedb and Search sections, command stats), per-thread CPU state, SLOWLOG and FT.INFO, with the shard's software watchdog on.
4. Reread the 2026-12-07 EC2 logs of the session that reported the stall: per-test timings by wall-clock time, goroutine wait durations and its index-count samples.
5. Measure the container's block-device I/O (cgroup `io.stat`) per HMGET. Then rerun the test under a gp3-like device limit (cgroup `io.max`: 3,000 read and 3,000 write IOPS, 125 MiB/s each), on the 256 MiB database and on an added, empty 512 MiB one, and unthrottled again on the 512 MiB one.
6. Reproduce without the driver: `redis-cli --pipe` HSET load and read-only HMGET passes on the 512 MiB database, unthrottled and throttled.
7. Write this record and an internal ticket draft (kept outside the repository), and check every number against the logs.
