# Validation

2026-12-02 (UTC). Driver: this change on main `7d6a4631`. See [intent](intent.md), [spec](spec.md), [plan](plan.md). Issue: [#743](https://github.com/redis/redis-adbc-driver/issues/743).

**Result.**
- **TPC-DS fixture:** an unfiltered `COUNT(*)` on each of the 48 TPC-DS tables (SF1 and SF 0.1) on the Software Flex fixture is answered from the pinned descriptor. It reads 0 rows with 17–24 Redis commands, and every count equals DuckDB's.
- **Before:** `web_sales` alone read 719,384 rows with 719,738 commands.
- **Harness setup:** the `--reuse-loaded` setup, whose count check #743 measured at 21–32 minutes, finished in about 1 s.
- **Tests:** the new integration test failed on main and passes. The focused Flex suites have no new failures: the four that fail do so identically on main. The unit-only pass is clean.

## Environment

- **Test database.** A dedicated, disposable Software Flex database, `adbc-flex-test`, on the local fixture's cluster (Redis Software 8.2.6-58). It was used for every test; the snapshot suites flush their database.
  - Redis 8.8.0, 1 shard, 1 GiB with 256 MiB of RAM, Search on Flex, TLS, `noeviction`.
  - Active 4x QPF (6 Search workers, `mnp`, 32 connections), verified through the management API before testing.
  - Tests ran in `golang:1.27.4-bookworm`, in the server's network namespace (Linux namespace route), with only the test database's URIs set (`REDIS_SNAPSHOT_URI`, `REDIS_SNAPSHOT_FLEX=true`, `REDIS_FLEX_URI`).
- **Measurement database.** The TPC-DS benchmark database on the same cluster (Redis 8.8.0 Flex, 1 shard, 64 GiB with an 8 GiB RAM tier, verified 4x QPF), freshly loaded by the OLAP harness on 2026-12-01 with one Arrow `create` ingest per table.
  - Only `COUNT(*)` queries and the harness's read-only `--reuse-loaded` setup were run against it.
  - Client: `adbc-olap-release-client:20261123`, 4 CPUs and 8 GiB, in the server's network namespace.
- **Libraries.** Both are Linux ARM64, built with `go/build-linux.sh arm64` in `redis-adbc-linux-builder:1.27.4-arm64`.
  - Before: main `a3ed3db0`, driver code equal to main `7d6a4631` (only a test file differs). SHA-256 `f7a798f55318e273ed605af6eee18662c6637419931c6483035130427f9d5e86`.
  - After: this change. SHA-256 `deb49942ce3f055d76d429f7561e09fdceb3a2e1eb6ed5c7c997da6d636a0005`.
- **Host.** macOS Docker Desktop, where host memory compression limits timings (see [mac-host-memory-timing](../mac-host-memory-timing/validation.md)). Durations here are not performance evidence. Rows read and command counts are.

## Failing first (main `7d6a4631`)

`TestSnapshotFlexMetadataCount` on the test database failed at its first check:

```text
snapshot_metadata_count_integration_test.go:87: SELECT COUNT(*) FROM loaded: phase parallel_aggregate plan map[... kind:typed_aggregate_inputs ...], metadata count expected true
```

## After the fix

- **New test:** `TestSnapshotFlexMetadataCount` passes (0.44 s). It covers:
  - an Arrow `create` ingest in five batches (5,000 rows);
  - a SQL `INSERT` into an empty table (37 rows), and an empty table;
  - `COUNT(*),COUNT(*)+1` and `HAVING COUNT(*)>1`, all without row reads;
  - `WHERE`, `COUNT(*),MAX(id)`, `COUNT(id)` and `COUNT(*) FILTER (...)`, which keep the scan;
  - a statement pinned before a `DELETE`, which still counts 5,000;
  - after `DELETE`, `UPDATE`, a second `INSERT` and compaction, exact scans with the right counts. The first `INSERT` into an empty table is still counted from metadata.
- **Focused Flex suites:** `-run '^(TestSnapshotFlex|TestSnapshotDirectoryAggregate|TestDirectoryAggregate|TestSnapshotCandidates|TestSnapshotArrowIngest|TestSnapshotAppend|TestSnapshotDelta|TestSnapshotCompaction)'` selected 83 tests, with `-count=1 -p 1 -timeout 30m`: 72 passed, 7 skipped, 4 failed.
  - **The 4 failures fail identically on unmodified main,** run the same way on the same database. None of them reaches the changed path:
    - `TestSnapshotCandidatesFilterBeforeHashFetch`: "selective query did not use bounded index candidates: searches=0 fetched=4098". This is a filtered `SELECT`.
    - `TestSnapshotCandidatesRejectMissingShadowingVersion`: "test did not exercise candidate visibility".
    - `TestSnapshotCompactionQueueSustainsTwoTablesWithoutCallerRetries`: `SEARCH_DISK_CREATION Cannot create disk index: write-buffer budget exceeds Search disk maximum memory`. That is the 1 GiB test database's Search disk budget, on an `UPDATE`.
    - `TestSnapshotDeltaExactRowIDsBeyondDoublePrecision`: "experimental Flex mode does not support row IDs beyond 2^53". That is the Flex allocator's limit.
  - **The 7 skips are opt-in profiles or the Flex row-ID limit:** `TestSnapshotAppendIndexProfile`, `TestSnapshotCompactionCombinedDirectoryProfile`, `TestSnapshotCompactionPhaseProfile`, `TestSnapshotCompactionReleaseProfile`, `TestSnapshotCompactionWideProfile`, `TestSnapshotDirectoryAggregateProfile`, and `TestSnapshotDirectoryAggregateHighRowIDs` (Flex 2^53).
- **Unit-only pass:** `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...` exited 0, and the 7 packages with tests passed. Integration tests skip there.
- **Formatting and vet:** `gofmt -l` reports nothing for the changed files. `go vet .` reports one warning, in `live_ingest_creation_integration_test.go:235`, which is unchanged from main.

## TPC-DS fixture: COUNT(*) per table

One `SELECT COUNT(*) FROM <table>` per table, with a per-statement `adbc.redis.execution_diagnostics_file`.

| Library | Tables | Phase | Rows read | Redis commands | Counts equal to DuckDB |
| --- | --- | --- | --- | --- | --- |
| before | `web_sales` (719,384 rows) | `parallel_aggregate` | 719,384 | 719,738 | yes |
| before | `promotion` (300 rows) | `serial_aggregate` | 300 | 331 | yes |
| after | all 24 SF1 tables (19,557,375 rows) | `snapshot_metadata_count` | 0 | 415 in all (17–24 each) | 24 of 24 |
| after | all 24 SF 0.1 tables (1,176,170 rows) | `snapshot_metadata_count` | 0 | 415 in all | 24 of 24 |

The full before run was not repeated for every table: it reads every row, about 20M at SF1.

**Harness setup.** `run.py tpcds --load-only --reuse-loaded` for SF1, with the after library:
- It exited 0 in about 1 s.
- The 24 count checks (`load_done`) summed to 0.086 s.
- The compaction gate was ready on its first poll.

#743 measured this setup at 21–32 minutes per run on the same kind of fixture.

## Not covered

- **Multi-shard and cluster Flex:** not run. The test database has one shard.
- **The RAM (non-Flex) path:** not run. The shortcut requires the Flex store (`scalarCohortSource`), so RAM is unchanged by construction. It already counts a non-overlay baseline with one Search aggregate.
- **Overlay tables:** still scanned exactly. Counting them from metadata is left for a later change (see [intent](intent.md)).
