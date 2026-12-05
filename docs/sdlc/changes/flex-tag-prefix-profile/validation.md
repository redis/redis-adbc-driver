# Validation

2026-12-05; see [intent](intent.md), [spec](spec.md) and [plan](plan.md). The tested commit is `44c0dab3`, on `main` `7706e8fc`.

## Local checks (macOS, no Redis)

- `TestFlexTagPrefixNotProfiled` fails with `main`'s `go/tags.go` (`flex=true: 1 commands, want 0`) and passes with the fix.
- `gofmt -l` prints nothing, and `go vet ./...` passes.
- The unit-only pass, `cd go && env -u REDIS_URI go test -count=1 -p 1 ./...`, passes. Integration tests skip there, as expected.

## EC2 runs

One dedicated EC2 m7i.4xlarge (x86_64, 16 cores, 61 GiB, us-west-2, Ubuntu 24.04.5, Docker 29.1.3, Go 1.27.4) hosted both fixtures. The test client ran on the same host and reached each database through its container's published port.

- **Flex:** a single-node Redis Software 8.2.6-58 fixture from `flex-setup.sh`. The management API showed Redis 8.8.0 and Search 8.8.8, 1 GiB with 256 MiB in RAM, 1 shard and TLS. It is Flex v2 with Search on disk (`bigstore_version` 2, `search_on_bigstore`), with noeviction and active 4x QPF (6 Search workers, mnp routing, 32 connections).
- **RAM:** a Redis Software 8.2.6-58 database from `software-setup.sh`, which passed its 4x QPF gate: Redis 8.8.0, 3 shards, with Search.

The Flex runs used #841's runner (`flex-uri-suite.sh` and its known-failures check), copied into the tree but not part of this change.

| Run | Tests | Result |
|---|---|---|
| Flex, TAG tests (`-run '^(TestSQLTag\|TestFlexTag)'`), 03:57–03:58 UTC | 9 | 6 passed, including `TestSQLTagPrefixExpansion` with no `FT.PROFILE` in Flex mode. `TestSQLTagLevels` and `TestSQLTagOlderTables` end at their asserted ALTER refusals (#842). `TestSQLTagLongValues` failed, the known upstream Search on Flex defect. |
| Flex, the root package's `REDIS_URI` suite, 04:12–05:31 UTC (78.7 minutes) | 1,574 passed, 602 skipped, 7 failed (top level) | The failures match the expected list (below), so the run passed. |
| RAM, the same 9 TAG tests in default mode, 05:31 UTC | 9 | all passed; `TestSQLTagPrefixExpansion` sent at least one profile per prefix statement |

The whole Flex run's 7 failures all also fail on the unchanged base `7706e8fc`, in a run on another host with an identical fixture that day:
- `TestSQLCatalogOIDLifecycle`, `TestSQLEmptyReadsNothing`, `TestSQLRowValuePushdown` and `TestSQLGroupingSetsPushdown`: #828, #829 and #830, fixed on `main` after this base;
- `TestSQLTagLongValues`: the upstream TAG defect;
- `TestSQLAlterType`: a test bug, fixed in #841;
- `TestSQLWideHashFetchBothAPIs`: the Flex shard crashed (signal 11) during its setup INSERT, at 05:30:53 UTC.

No TAG test failed except `TestSQLTagLongValues`.

## Cost and ownership

The host ran from 03:46 to 05:33 UTC, about 1.8 hours of on-demand m7i.4xlarge, about $1.45. It was tagged with the company's ownership tags at creation and was terminated after its runs were copied back.
