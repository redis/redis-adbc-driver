# Validation

2026-12-02 (UTC). Driver: this change on #768's head `560643ff`. See [intent](intent.md), [spec](spec.md), [plan](plan.md). Issue: [#767](https://github.com/redis/redis-adbc-driver/issues/767).

**Result.**
- **DuckDB `READ_ONLY` attachments now record diagnostics.** With the option set in `ATTACH`, a `READ_ONLY` attachment writes one planning file and one file per partition read, and each partition's counters cover its whole stream. With #768 alone it wrote none.
- **Tests.** The new test failed on #768 and passes. The partition, retained, stream, live-hash, unmanaged, layout and diagnostics suites pass on RAM with no failures. The Flex suites have no failures. The unit-only pass is clean.

## Environment

- **Databases.** Two dedicated, disposable Software databases on the local Redis Software 8.2.6-58 cluster, Redis 8.8.0, each 1 shard, TLS, `noeviction` and verified active 4x QPF (6 Search workers, `mnp`, 32 connections):
  - **Flex:** `adbc-flex-test`, 1 GiB with 256 MiB of RAM, Search on Flex, run with `REDIS_SNAPSHOT_FLEX=true`.
  - **RAM:** `adbc-ram-test`, 1 GiB, no replication, persistence disabled. Like `go/software-setup.sh`, the RAM runs declare `REDIS_RETAINED_CONTROL_PERSISTENCE=guaranteed`, only after those settings were checked through the management API.
- **Test runner.** `golang:1.27.4-bookworm` in the server's network namespace, with only that database's URIs set.
- **DuckDB.** DuckDB 2.0.1 and `adbc_scanner` `ec1f2c2c06`, from the signed Query.Farm repository, in `adbc-olap-release-client:20261123`.
  - Library: Linux ARM64 from this change, SHA-256 `7bd3d1d88c0676c152e72d38e8487ac787cefc6f64be4dbcc844e42a89cf3535`.
  - Data: the TPC-DS SF1 Flex database, read only.

## Failing first (#768's head)

`TestPartitionExecutionDiagnostics` on the Flex test database failed with `planning wrote 0 files for 4 partitions`.

## After the fix

- **New test:** `TestPartitionExecutionDiagnostics` passes on Flex (0.26 s) and on RAM. It checks, for 5,000 rows in 4 partitions:
  - one `execute_returned` planning file;
  - one `stream_closed` file per partition read, with processed rows summing to exactly 5,000;
  - a reader released after its first 16-row batch: `stream_closed`, fewer rows;
  - a stream cancelled after its first batch: `stream_failed`;
  - an invalid descriptor: `execute_failed`;
  - a statement's exact planning path, which writes nothing in the directory;
  - a connection with `""`, which writes nothing.
- **Every final status is written before `Release` returns.** An earlier draft that ended asynchronously failed this test with `running`.
- **RAM suites:** `-run '^(TestPartition|TestStream|TestRetained|TestExecutionDiagnostics|TestDiagnostics|TestArrowLayout|TestLiveHashPartition|TestUnmanagedPartition)'` gave 123 passed, 0 failed, 12 skipped.
  - The skips are:
    - process helpers: `TestLiveHashPartitionProcessHelper`, `TestRetainedPartitionAPIProcessHelper`, `TestRetainedPartitionAPICoordinatorDeathHelper`, `TestRetainedPartitionReaderProcessHelper`, `TestUnmanagedPartitionProcessHelper`;
    - opt-in profiles: `TestLiveHashPartitionProfile`, `TestUnmanagedPartitionProfile`;
    - Software manages ACL users outside the Redis protocol: `TestRetainedPartitionAPIIndependentProcessAndMinimalACL`, `TestRetainedPartitionIndependentACL`, `TestPartitionReaderPermissions`;
    - an owned unlimited standalone-policy fixture is required: `TestRetainedPartitionAPIControlPolicyAdmission`;
    - permission to change Search configuration is required: `TestPartitionRuntimeCapDiscovery`.
  - A first run without the retained-control declaration failed 9 retained-result tests at their policy gate ("retained quotas require ... partition_control_persistence=guaranteed"). That is an environment requirement, not this change.
- **Flex suites:** `-run '^(TestPartitionExecutionDiagnostics|TestExecutionDiagnostics|TestDiagnostics|TestSnapshotFlex|TestSnapshotDirectoryAggregate)'` gave 21 passed, 0 failed, 2 skipped (the Flex 2^53 limit and an opt-in profile).
- **Unit-only pass:** `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...` exited 0.
- **gofmt and vet:** `gofmt` is clean for the changed files. `go vet` reports only `live_ingest_creation_integration_test.go:235`, unchanged from main.

## DuckDB: three SELECTs per attachment

The attachments ran `COUNT(*) FROM tpcds.store`, a grouped `store` count, and `COUNT(*) FROM tpcds.web_sales WHERE ws_quantity > 50`. The results were identical (12; `TN`/12; 359,506).

| Attachment | Files | Planning | Partition reads |
| --- | --- | --- | --- |
| read-write (one stream per scan) | 3 | n/a | n/a (three `execute_returned` statement files) |
| `READ_ONLY` (partitioned reads) | 27 | 3 × `execute_returned`, phase `partition_planning` | 24 × `stream_closed`, 8 per query |

**The counters add up to whole tables:**
- the 8 `store` partitions processed 1 or 2 rows each, 12 in all, the whole table;
- the 8 `web_sales` partitions processed 89,923 rows each, 719,384 in all, the whole table (DuckDB applies the filter, since `query_pushdown` is false).

All files are owner-only, in a directory the driver created with mode 0700.

## Not covered

- **The harness's `duckdb_adbc` route** does not yet set the directory or record the files. That is a follow-up.
- **A reader type the transport does not track** ends its file when `ReadPartition` returns. All partition readers observed here were tracked.
