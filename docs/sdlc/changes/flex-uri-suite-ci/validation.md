# Validation

2026-12-05; see [intent](intent.md), [spec](spec.md) and [plan](plan.md).

## Local checks (macOS)

- `python3 -m unittest discover -s scripts -p test_flex_uri_suite.py`: 15 tests pass.
- `bash -n go/flex-uri-suite.sh go/flex-setup.sh`; `gofmt -l` prints nothing, and `go vet ./...` passes for the changed test file.

## EC2 runs

Two dedicated EC2 m7i.4xlarge hosts (x86_64, 16 cores, 61 GiB, us-west-2, Ubuntu 24.04.5, Docker 29.1.3, Go 1.27.4) each started a single-node Redis Software 8.2.6-58 Flex fixture with `flex-setup.sh`. The runner ran on the same host and reached the database through the container's published port. Each run's `database.json` showed:
- Redis 8.8.0 and Search 8.8.8, 1 shard, TLS;
- `bigstore_version` 2 and `search_on_bigstore` (Flex v2 with Search on disk), noeviction;
- active 4x QPF (6 Search workers, mnp routing, 32 connections).

### Baseline: `main` `7706e8fc` before #850, 256 MiB of RAM

The runner and checker were copied into `main`'s tree, and the fixture had `flex-setup.sh`'s default size, 1 GiB with 256 MiB in RAM. The run took 89.4 minutes, 03:56–05:25 UTC. 1,571 top-level tests passed, 602 skipped and 9 failed. 184 refusals were asserted.

| Failure | Cause |
|---|---|
| `TestSQLCatalogOIDLifecycle`, `TestSQLEmptyReadsNothing`, `TestSQLRowValuePushdown`, `TestSQLGroupingSetsPushdown` | #828, #829 and #830, which #850 fixed |
| `TestSQLTagLongValues` | the upstream Search on Flex TAG defect, listed |
| `TestSQLAlterType` | test bug: `attrTypes` counted Flex TAG key mirrors (#823) as columns; fixed on `main` since |
| `TestSQLWideHashFetchBothAPIs` | the Flex shard crashed (signal 11, `rocksdb::DBImpl::WriteBufferManagerStallWrites` on the main thread) during its setup INSERT |
| `TestSQLRekeyKilled/committed` | its child process never reached the native crash boundary |
| `TestACLSweep` | `direct permission probe changed forbidden rows` after a denied DEL |

The last two passed in two other full runs of the same base that day (#839's and #840's records), and in the final run below; they are not listed.

Two more full runs on the same base, with other changes, showed the fixture-size problem (see [#839's record](../flex-refusal-sqlstate/validation.md)):
- The shard crash recurred in `TestSQLWideHashFetchBothAPIs` in both runs, and twice more in the #842 group B tests.
- In one run, the server log showed 51 indexes live at 04:17:01 while the indexes of dropped tables were still being reclaimed. For 23 seconds after that, index creation failed with `SEARCH_DISK_CREATION Cannot create disk index: write-buffer budget exceeds Search disk maximum memory`. 11 tests failed then, and two later tests found what they left behind.

The server's log line `maximum_memory_percentage=60 … wbm_budget_per_index_mb=3` gives the budget: 3 MB per index within 60% of RAM, about 51 indexes at 256 MiB. So the runner now creates its fixture with 2 GiB and 512 MiB in RAM, and refuses a reused one with less RAM.

### This branch on `main` `1b995195`, a fresh 512 MiB fixture

The fixture was new, so the run also tested `flex-setup.sh`'s retried bootstrap: it created the cluster and the database (2048 MB, 512 MB in RAM) without a timeout. The runner verified `Redis 8.8.0, bigstore_version 2, search_on_bigstore, 1 shard(s), 2048 MiB with 512 MiB in RAM, 4x QPF; Software 8.2.6-58`.

The run took 63.7 minutes, 04:45–05:49 UTC, and the runner exited 0. 1,581 top-level tests passed, 605 skipped and 1 failed (3,564, 1,108 and 1 with subtests). 186 refusals were asserted. The only failure was the listed `TestSQLTagLongValues`, so the checker passed the run.
- `TestSQLAlterType` reached its asserted ALTER refusal with this branch's helper fix, which the rebase below replaced with `main`'s.
- The #828–#830 tests passed or reached their asserted refusals.
- `TestSQLWideHashFetchBothAPIs` passed its setup INSERT without a crash and ended at its asserted ALTER refusal.
- The index count, sampled every 5 seconds, peaked at 43. No index creation failed.

The run used commit `8ae5ba04`. Afterwards, the test binary's default timeout went from 90 to 150 minutes and the job's limit from 150 to 200 minutes. The baseline's 89.4 minutes nearly reached the old limit, and a hosted runner can be slower.

## Rebase onto `main` `94850932`

Before review, the branch was rebased onto `main` `94850932`, which had fixed two of the same problems in `13b16454`:
- `flex-setup.sh` now installs and verifies the management API certificate, so the runner's own copy of that step was removed;
- `TestSQLAlterType` expects the Flex key mirrors, so this branch's `attrTypes` change was dropped.

The checker tests, `bash -n` and `go vet .` were rerun on the rebased tree. The pull request's own workflow run covers the rebased runner on GitHub's amd64 runner.

## Cost and ownership

The baseline host ran 1.8 hours and the final run's host 2.2 hours, about $1.45 and $1.77 of on-demand m7i.4xlarge. The final run's host also ran the #839 and #842 RAM suites. Both hosts were tagged with the company's ownership tags at creation and were terminated after their runs were copied back.
