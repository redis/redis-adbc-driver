# Specification

2026-12-08 (UTC), base main `c5871a8a`; see [intent](intent.md), [plan](plan.md), [validation](validation.md).

## Determination

The stall is server-side. The test makes slow progress and never hangs, and the driver's commands are the same in fast and slow runs. Neither the driver nor its tests change. The evidence is in [validation](validation.md).

- **Not a dead connection.** The client gives each pipeline one read deadline of 5 minutes (`defaultReadTimeout`; go-redis sets it once per `Pipeline.Exec`). The execution pool sets `MaxRetries` to -1, so a timed-out or dropped pipeline is never resent ([`transport.go`](../../../../go/transport.go)). In the reported EC2 dumps, the goroutines waiting in `Pipeline.Exec` were in `[IO wait]` with no duration. Go adds one once a goroutine has waited a minute, so no pipeline waited that long. The test was still running when the 11-minute binary timeout fired.
- **The driver reads each row once per query.** Each partition seeks its exact row-ID directory range ([`snapshot_delta.go`](../../../../go/snapshot_delta.go)) and reads the rows with HMGET in pipelines of 1,000. The test runs its query 8 times over 196,608 rows, so 1.57 million HMGETs.
- **The server decides whether those HMGETs come from RAM or from flash.** Flex v2 keeps values in RAM only up to `max_ram_by_data_ratio`, which follows the database's data size, not `bigstore_ram_size`. While the test thrashed on the 256 MiB database (its own table, metadata and indexes), the limit was 112–118 MiB. On an otherwise empty 512 MiB database it was 128–140 MiB, and the test thrashed there too. With only a driver-free reproduction's keys, that database's limit was 51–57 MiB. When a scanned keyspace is a little above that limit, a repeated full scan misses on every key. Of the reproduction's keys, 100,000 stayed in RAM, while 150,000 and 196,608 were all read from flash on every pass. Each miss is a flash read plus about two evictions, one of them dirty, so a read-only scan also writes to flash and keeps Speedb flushing and compacting.
- **In that mode, the speed is the storage's.** On the Mac fixture's fast virtual disk, the test ran at about 52,000 HMGET/s and took 38 s. Limited to an EBS gp3 volume's defaults (3,000 IOPS, 125 MiB/s), it averaged 2,700–3,000 HMGET/s, with device reads at the limit (2 s samples mostly 1,200–3,500 HMGET/s). On the empty 512 MiB database it then took 650 s. The EC2 runs' 611 s and more than 8 minutes fit that rate.
- **Why EC2 runs differed.** The limit grows with the database's other data. In full-suite runs, earlier tests' tables, and dropped tables still awaiting reclamation, can raise it above the test's table. The slice runs started on fresh databases, with little other data. The same happened locally: a run that started with 405,788 leftover keys had a limit of up to 182 MiB, kept the table in RAM at about 146,000 HMGET/s and took 17.75 s under the same I/O limit. The EC2 logs don't record the limit, so this explains their spread without proving it for each run.

## Server state during the slow mode

- **Not blocked.** The shard's main thread was asleep, at about 5–7% CPU, and the 2 s software watchdog never fired. `node_wd` took no action, and Speedb reported no write stalls (`rocks_flush_writes_stop` and `rocks_flush_writes_slowdown` were 0).
- **Waiting on flash reads.** In most samples `io_job_count_in_thread` was 64, which is `bigredis-max-io-ops`, with up to 318 keys waiting (`io_keys_waiting`). The I/O threads were in uninterruptible disk wait (`D`).
- **Hidden from latency diagnostics.** SLOWLOG had no HMGET entries, and HMGET's `usec_per_call` stayed at 0–1 µs: the wait for the prefetch isn't counted.
- **Search was idle.** No active queries and no disk-GC cycles (`search_gc_total_cycles` 0).

## Contract left unchanged

- The 5-minute per-reply read deadline, the no-retry execution pool and the 1,000-row HMGET pipelines stay as they are. A longer wait is the storage's and doesn't need a client change.
- The test keeps its 8 runs and its 196,608 rows. It needs 3 partitions, and it needs repeated statements to catch the HAVING cache race of [aggregate-merge-having-cache](../aggregate-merge-having-cache/validation.md). Changing them would weaken that regression test.
- [`flex-uri-suite.sh`](../../../../go/flex-uri-suite.sh) keeps its 512 MiB floor. That floor is about Search's index write buffers, and this record shows that more RAM alone does not lift the value limit of a mostly empty database.

## Documentation

- [Flex scope](../../../redis-flex.md) notes that a managed table above the server's value limit is read from flash on every scan, so the scan's speed follows the storage's IOPS, and that the limit follows the database's data size, not its RAM.
- No ticket keys appear in this repository. The internal ticket text is kept outside it.
