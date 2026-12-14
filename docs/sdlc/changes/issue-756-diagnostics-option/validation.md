# Validation

2026-12-02 (UTC). Driver: this change on main `c0cddbae`. See [intent](intent.md), [spec](spec.md), [plan](plan.md). Issue: [#756](https://github.com/redis/redis-adbc-driver/issues/756).

**Result.**
- **Precedence:** `adbc.redis.execution_diagnostics_file` is accepted at database and connection level, and the precedence works as specified.
- **DuckDB, one stream per scan:** a DuckDB read-write attachment with the option set in `ATTACH` writes one diagnostics file per scanner query.
- **Not yet covered: `READ_ONLY` attachments.** The scanner reads those through the driver's partitioned reads (`ExecutePartitions`/`ReadPartition`), and those record no diagnostics at any level. [#767](https://github.com/redis/redis-adbc-driver/issues/767) tracks it. So #756's DuckDB "done when" is met for single-stream scans only.

## Failing first (main `c0cddbae`)

`TestExecutionDiagnosticsOptionPrecedence` on the dedicated Flex test database failed at harness setup with `Not Implemented: [redis] Unknown database option 'adbc.redis.execution_diagnostics_file'`. A DuckDB `ATTACH` with the option and the main library failed the same way.

## After the fix

- **Environment.** A dedicated, disposable Software Flex test database: Redis Software 8.2.6-58, Redis 8.8.0, 1 shard, verified 4x QPF, TLS. Tests ran in `golang:1.27.4-bookworm` in the server's network namespace, with only the test database's URIs set.
- **Unit tests:** `TestDiagnosticsExecutionFileNames` and `TestDiagnosticsDirectoryOptionValues` pass. They need no Redis.
- **Precedence test:** `TestExecutionDiagnosticsOptionPrecedence` passes, with REDIS_SNAPSHOT_FLEX=true. It checks:
  - three executions write three files into a database directory the driver created;
  - the directory is mode 0700 and the files are owner-only `execute_returned` sidecars;
  - a connection value replaces the database's;
  - a statement path replaces both;
  - a statement `""` disables only that statement;
  - a connection `""` disables the database's directory for it;
  - a new connection starts from the database's value;
  - an existing file is refused as a directory at both levels.
- **Focused Flex suites:** `-run '^(TestExecutionDiagnostics|TestDiagnostics|TestSnapshotFlexMetadataCount|TestSnapshotDirectoryAggregate|TestSnapshotFlex)'` gave 20 passed, 0 failed, 2 skipped. The skips are `TestSnapshotDirectoryAggregateHighRowIDs` (the Flex 2^53 limit) and `TestSnapshotDirectoryAggregateProfile` (opt-in).
- **Unit-only pass:** `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...` exited 0.
- **gofmt and vet:** `gofmt` is clean for the changed files. It lists `infoschema_test.go`, which is unchanged from main. `go vet` reports only `live_ingest_creation_integration_test.go:235`, also unchanged from main.

## DuckDB ATTACH

**Setup.**
- DuckDB 2.0.1 in `adbc-olap-release-client:20261123`, with `adbc_scanner` revision `ec1f2c2c06`. With the user's approval, it was installed from the signed Query.Farm repository inside a removed container.
- The library is built from this change (Linux ARM64, SHA-256 `d777e1f68c27a41a2819d5ada9e69f26be4b856a1e7de51b7b752446d91caa28`).
- Each attachment gets the harness's Redis options plus `"adbc.redis.execution_diagnostics_file" '<dir>'`. Each runs `SELECT COUNT(*) FROM tpcds.store`, a grouped `store` count and a filtered `web_sales` count against the TPC-DS SF1 Flex database.

| Attachment | Scanner read path | Results | Diagnostics files |
| --- | --- | --- | --- |
| read-write | one stream per scan (`ExecuteQuery`) | 12, `TN`/12, 359,506 | 3: owner-only `execute_returned`, phase `select_scan`, in a directory the driver created with mode 0700 |
| `READ_ONLY` | partitioned reads | the same | none: the directory was never created |

**About the `web_sales` sidecar.** It records 131,328 processed rows at `execute_returned`, against the query's 359,506 matches. That is by design: sampling stops when execute returns, and DuckDB keeps fetching the stream afterwards.

## Not covered

- **Partitioned reads.** `ExecutePartitions` planning and each `ReadPartition` stream record no diagnostics, so DuckDB `READ_ONLY` attachments, including the OLAP harness's `duckdb_adbc` route, still have none. Recording them needs diagnostics that last for the stream reader's lifetime and finish from its close path. That is left to [#767](https://github.com/redis/redis-adbc-driver/issues/767).
- **Overlapping executions on one connection** undercount the connection-level byte and command counters. This is documented.
