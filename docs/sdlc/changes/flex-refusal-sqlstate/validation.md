# Validation

2026-12-05; see [intent](intent.md), [spec](spec.md) and [plan](plan.md). The tested commit is `1d831e32`, on `main` `7706e8fc`.

## Local checks (macOS, no Redis)

- `TestFlexRefusalSQLState` fails with `main`'s `go/flex.go`: `flexUnsupported: adbc.Error{Msg:"[redis] Flex mode does not support ALTER TABLE", Code:0x2, … SqlState:[5]uint8{0x0, 0x0, 0x0, 0x0, 0x0}}`. It passes with the fix.
- `gofmt -l` prints nothing for the changed files, and `go vet ./...` passes.
- Unit-only pass, `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`: every package `ok`. Integration tests skip there, as expected; they prove nothing about Redis.

## EC2 Flex runs

One dedicated EC2 m7i.4xlarge (x86_64, 16 cores, 61 GiB, us-west-2, Ubuntu 24.04.5, Docker 29.1.3, Go 1.27.4) hosted a single-node Redis Software 8.2.6-58 Flex fixture from `flex-setup.sh`. The test client ran on the same host and reached the database through the container's published port. The management API showed:
- database `adbc-flex`, Redis 8.8.0, Search 8.8.8, 1 GiB with 256 MiB in RAM, 1 shard, TLS;
- `bigstore_version` 2 with `search_on_bigstore` (Flex v2 with Search on disk), noeviction;
- active 4x QPF (6 Search workers, mnp routing, 32 connections).

**Run 1, the root package's `REDIS_URI` suite** (03:56–05:05 UTC, 69.6 minutes), with #841's runner (`flex-uri-suite.sh` and its known-failures check, copied into the tree, not part of this change):
- 1,561 top-level tests passed, 602 skipped and 20 failed (3,544, 1,105 and 20 with subtests).
- 184 refusal assertions passed. Each now checks NotImplemented, `0A000` and the message. No failure involved a refusal or a SQLSTATE.

The 20 failures, compared with a run of the unchanged base (`7706e8fc`) on another host with an identical fixture that day:

| Failure | Cause | Base run |
|---|---|---|
| `TestSQLCatalogOIDLifecycle`, `TestSQLEmptyReadsNothing`, `TestSQLRowValuePushdown`, `TestSQLGroupingSetsPushdown` | #828, #829, #830, fixed on `main` after this base | fail |
| `TestSQLTagLongValues` | the upstream Search on Flex TAG defect | fail |
| `TestSQLAlterType` | a test bug, fixed in #841 | fail |
| `TestSQLWideHashFetchBothAPIs` | the Flex shard crashed (signal 11) during its setup INSERT | fail |
| 11 tests in 04:16:58–04:17:21 (`TestSQLFlexTagKeyMirror`, five `TestSQLFlex*` parallel and union tests, `TestSQLForeignIndexName`, `TestSQLLeftoverIndexOwnership`, `TestACLForeignIndexName`, `TestFourIssueDropPreflight`, `TestArrayStorage`) | `SEARCH_DISK_CREATION Cannot create disk index: write-buffer budget exceeds Search disk maximum memory` | pass |
| `TestHashDiscover`, `TestACLHashTools` (04:18:45–04:19:09) | discovery found the private outputs those failures left behind (snapshot row prefixes without a table) | pass |

The server log's index creations and drops put 51 indexes live at 04:17:01, the most the 256 MiB fixture's Search on disk budget allows (3 MB per index within 60% of RAM), while the indexes of dropped tables were still being reclaimed. The base run, on its own host, never failed to create an index. The limit comes from the fixture's size, not this change; #841 gives the suite's fixture 512 MiB of RAM.

The base run also failed `TestSQLRekeyKilled/committed` (the child never reached its crash boundary) and `TestACLSweep` (a forbidden-row count after a denied DEL). They passed in this run and in #840's run of the same base.

**Run 2, the `REDIS_FLEX_URI` Flex tests** (`go test -race -run '^TestFlex'`, root package, same fixture, after run 1): passed. 77 top-level tests passed and 15 skipped (157 and 26 with subtests). `TestFlexMode` checks its ALTER refusal with the stricter helper. The skips are tests that need a fixture this run didn't provide, such as restart, failover, profile and large-HASH fixtures.

## EC2 RAM run

On a second dedicated m7i.4xlarge (same OS, Docker and Go), `COMPOSE_PROJECT_NAME=r839 GO_TEST_TIMEOUT=60m make -C go test-software` ran on this commit. It used a new Redis Software 8.2.6-58 RAM database from `software-setup.sh`: Redis 8.8.0, 3 shards, with Search. The database passed `software-setup.sh`'s 4x QPF and noeviction gates before the retained-control declaration. Every package was `ok`, the root package in 1,084 s, and the run exited 0. That covers default mode, where the refusal helpers fail on any error, as before.

## Cost and ownership

The host ran from 03:46 UTC. It hosted these runs until 05:09 UTC, then #842's run. That is about 1.4 hours of on-demand m7i.4xlarge for this change, about $1.15. The RAM run took about 20 minutes on #841's final-run host. Both hosts were tagged with the company's ownership tags at creation and were terminated after their runs were copied back.
