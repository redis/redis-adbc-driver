# Validation

2026-12-07, on `main` `4a641e2f` plus this change's test edits (uncommitted at the time of the runs). The driver code under test is `main`'s. See [intent](intent.md), [spec](spec.md) and [plan](plan.md).

## Local (macOS, no Redis)

| Check | Result |
|---|---|
| `gofmt -l .` in `go/` | no files |
| `go vet .` | clean |
| Relative links and heading anchors in the changed Markdown | all resolve (a local script). The docs site build and `scripts/check_docs.py` were not run: their dependencies can't be installed here. |

## Hosts and fixtures

- **Hosts.** Two AWS EC2 m7i.4xlarge hosts (us-west-2), Ubuntu 24.04, Docker, one for RAM fixtures and one for Flex fixtures. The tests ran on the hosts, against Docker published ports.
- **RAM.** `software-setup.sh`: Redis 8.8.0, three shards, Search. Setup refuses to finish without effective 4x QPF (active, scaling factor 4, 6 Search workers, `mnp` routing, 32 connections) and noeviction.
- **Flex.** `flex-setup.sh` on image `redislabs/redis` `679d117a56fc` (Software 8.2.6-58): Redis 8.8.0, `bigstore_version` 2 with `search_on_bigstore`, one shard, 1 GiB with 512 MiB in RAM. The same 4x QPF check (`software_qpf_4x`) passed before setup finished. A fresh fixture was created for the Go run and another for the Python run.

## Results

| Run | Result |
|---|---|
| RAM: `go test -count=1 -p 1 -run '^TestSharedSnapshot' -v .` with `REDIS_SNAPSHOT_URI` (21:17Z–21:21Z) | `ok`, 159 s: 12 passed, 1 skipped (`TestSharedSnapshotProcessHelper`, which runs only as `ProcessDeath`'s child process). `TestSharedSnapshotLeaseRenewal` passed (30.3 s), as did `TestSharedSnapshotMetadataAndSequentialReads` with its ALTER. |
| Flex: `go test -count=1 -p 1 -race -run '^TestSharedSnapshot' -v .` with `REDIS_SNAPSHOT_URI` on the Flex fixture and `REDIS_SNAPSHOT_FLEX=true` (22:00Z–22:03Z) | `ok`, 167 s: 11 passed, 2 skipped. |
| Flex: `python -m pytest -v python/tests/test_shared_snapshot.py` (Python 3.14.10, the driver built with `make build`, `REDIS_URI` on a fresh Flex fixture, `adbc.redis.flex` left at `auto`) | 1 passed |
| Flex: `main`'s `test_shared_snapshot.py`, same setup | 1 failed, as expected: `NOT_IMPLEMENTED: [redis] Flex mode does not support ALTER TABLE. SQLSTATE: 0A000`, raised at the ALTER the view's writer runs |

In the Flex Go run:
- `TestSharedSnapshotMetadataAndSequentialReads` passed. Flex mode refused its ALTER, then it ran the reads, metadata calls, view change and release that `main` skipped.
- `TestSharedSnapshotLeaseRenewal` passed (31.0 s): the pin's `expires` advanced while the 300 s view lived, the view kept its generation through another connection's UPDATE, and release removed the pin.
- `TestSharedSnapshotSurvivesCompactionAndOptionContext` passed: nine UPDATEs on another connection, with compaction drained after each, while the view stayed on its generation.
- `TestSharedSnapshotFailureAndCancellation` (lease loss and expiry), `TestSharedSnapshotProcessDeath` (121.7 s), `TestSharedSnapshotUnavailableObjects`, `TestSharedSnapshotStreamOwnership`, `TestSharedSnapshotRejectsUnsupportedUse`, `TestSharedSnapshotQuota`, `TestSharedSnapshotAdmissionDoesNotHoldBindingMutex` and `TestSharedSnapshotDescribesUnmanagedTables` passed.
- Skipped: `TestSharedSnapshotProcessHelper`, as on RAM, and `TestSharedSnapshotDiscoveryWithLiveTables`, after checking Flex mode's refusal of live tables (`Flex mode does not support live HASH tables (0A000)`).

The Python test detected Flex mode on its own, got the ALTER refusal it expects there, and checked the pinned view's rows and schemas through TRUNCATE and DROP on the writer.

So the shared view is documented as supported in Flex mode, with no early refusal.

## Not covered

- Multi-shard Flex databases and Redis Cloud Flex: every Flex fixture had one shard.
- The Airbyte connector's own `shared_snapshot` mode. These are the driver's acceptance tests, not the connector's.
- `main`'s Go tests on Flex were not rerun. That `TestSharedSnapshotMetadataAndSequentialReads` skipped there is read from its code (`execOrSkipFlex` at the ALTER).
