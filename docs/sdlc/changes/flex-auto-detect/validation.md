# Validation

2026-12-02; see [intent](intent.md), [spec](spec.md), [plan](plan.md).

## Fixture

- One local single-node Redis Software 8.2.6-58 cluster (Redis 8.8.0, Search
  8.8.8) in Docker Desktop on an Apple-silicon Mac, with verified active 4x
  QPF (six Search workers, `mnp`), TLS, ACL users and `noeviction`.
- Clients ran in Linux containers in the server's network namespace.
- Two disposable test databases:
  - **Flex test**: 1 GiB with 256 MiB in RAM, `bigstore_version` 2,
    `search_on_bigstore` true.
  - **RAM test**.

## The probe's replies

Sent by hand with `redis-cli` on the two test databases, with and without
`SKIPINITIALSCAN`:

| Database | `FT.CREATE <name> ON HASH PREFIX 1 <name>: SCHEMA n NUMERIC SORTABLE` |
|---|---|
| Flex test | `SEARCH_QUERY_BAD Disk index does not support SORTABLE fields` |
| RAM test | `OK`; `FT.DROPINDEX` then replied `OK` |

`SKIPINITIALSCAN` didn't change either reply, so the probe omits it.

## Read-only signals checked

On the same two databases, with and without one identical plain index:

- `COMMAND LIST`, every `INFO` section and `MODULE LIST` show no field or
  command that says Flex or Search on Flex.
  - The Flex test database has no TimeSeries module. Upstream records that as
    a gap for Flex databases created through the REST API, not a Flex signal.
  - With an index, the Flex database's `INFO search` lacks the
    `search_memory`, `search_gc` and `search_fields_statistics` sections. A
    missing section isn't positive evidence, and with no index both
    databases show only `search_number_of_indexes`.
- `FT.INFO` on a disk index adds `disk_num_keys` and `disk_total_bytes`, which
  the RAM index lacks. That is read-only, positive evidence, but it needs an
  existing index, so it can't decide on an empty database. The driver doesn't
  use it.

## Failing first

The new integration test, copied into an unmodified main (`7c399af9`) and run on
the Flex test database, failed at its first assertion:

```
flex_detect_integration_test.go:63: Not Found: [redis] Unknown connection option 'adbc.redis.flex'
--- FAIL: TestFlexAutoDetectOnFlex
```

Main has no auto mode: without the option it connects in default mode, and its
first CREATE TABLE fails on `SORTABLE`, as the intent describes.

## Tests

| Command | Result |
|---|---|
| `gofmt -l`, `go vet ./...` | clean |
| `env -u REDIS_URI … go test -count=1 -p 1 ./...` (no server) | pass |
| New unit tests: `TestFlexOptionValues`, `TestFlexDetectionReplies` (13 reply cases), `TestFlexDetectionRemembered`, `TestFlexDetectedWorkerDefaults`; updated `TestFlexQueryWorkerDefaults` | pass |
| `run-tests.sh -run 'TestFlexAutoDetect\|TestFlexStopgap$'` on the Flex test database | `TestFlexAutoDetectOnFlex` and `TestFlexStopgap` pass; the RAM test skips (rerun after the blocker removal below) |
| `FLEX_TEST_KIND=ram run-tests.sh -run TestFlexAutoDetect` on the RAM test database | `TestFlexAutoDetectOnRAM` passes; the Flex test skips |

## Full package runs

Each ran `build/flex-test-db/run-tests.sh -count=1 -p 1 -timeout 40m ./...`
without `-v`, so skips weren't counted.

| Run | Result |
|---|---|
| RAM test database (`FLEX_TEST_KIND=ram`) | Every package `ok` (523 s for the root package) |
| Flex test database (`REDIS_FLEX_URI`, `REDIS_SNAPSHOT_URI`, `REDIS_SNAPSHOT_FLEX=true`, no `REDIS_URI`) | 94 tests fail; every other package `ok` |

The whole package can't pass on the Flex test database yet: #786 records 101
failures on main in the same configuration (harness gaps, features the
stopgap refuses, RAM-only plan assertions). Main (`7c399af9`) was run on the 94
names: 93 fail there too.

- **Fewer failures than main.** Main's harness drops the Flex option for tests
  that pass their own options or open another handle (#786's first group), so
  they fail on `SORTABLE`. Detection selects Flex mode for them.
- **One failed only on this branch:** `TestSnapshotImportRejectsLegacyStorage`.
  A first version of this change added a Flex blocker to the managed-import
  checklist, on the stopgap doc's word that Flex mode refuses managed-copy
  imports. A probe on main showed that isn't so: with `adbc.redis.flex=true`, a
  managed-copy import of three HASHes applied, read back `3|6` and filtered
  correctly. So the blocker would have removed a working path, and the
  legacy-storage test hit it before its own refusal.
  - `TestFlexAutoDetectOnFlex` now asserts no Flex blocker and a working
    managed-copy import. With the blocker in place it failed: `checklist
    sql_in_place has a Flex blocker`.
  - The blocker was removed, and the stopgap doc and driver reference were
    corrected.
- **`TestFlexReadRobustness/timeout`** fails on main and on this branch, also
  when rerun alone: its 50 ms read timeout expires during a full read on this
  host. #786 lists it.

After removing the blocker:

| Run | Result |
|---|---|
| Flex test database: the 94 names plus `TestFlexAutoDetectOnFlex`, `TestFlexAutoDetectOnRAM`, `TestFlexStopgap` (`-v`) | 91 fail, all of them on main too. Passing now: `TestSnapshotImportRejectsLegacyStorage`, `TestFlexAutoDetectOnFlex`, `TestFlexStopgap`, and two that fail on main: `TestSnapshotHashImportBeyondCandidateQuota` and `TestSnapshotImportStartsBesideExternalData`. `TestFlexAutoDetectOnRAM` skips. |
| RAM test database: `-run '^Test(.*Hash.*\|.*Adopt.*\|.*Import.*\|.*Inspect.*\|.*Copy.*\|FlexAutoDetect.*)$' -v ./...` | 112 pass, 0 fail, 14 skip: 9 need `REDIS_SNAPSHOT_CLUSTER_URI`, 1 needs `REDIS_FLEX_URI`, 2 (`TestACLAdopt`, `TestACLHashTools`) can't read `../docs/driver-reference.md` in the test container, 1 opt-in profile, 1 subprocess helper |
| `env -u REDIS_URI -u REDIS_FLEX_URI -u REDIS_SNAPSHOT_URI -u REDIS_SNAPSHOT_FLEX go test -count=1 -p 1 ./...` | pass |
| `gofmt -l`, `go vet .` | clean |

## Limitations

- Skips in the full runs weren't counted.
- Search on Flex was tested on one single-node Redis Software 8.2.6-58
  cluster. Redis Cloud Flex, multi-shard Flex and a Flex v2 database with RAM
  Search weren't tested.
- No benchmark ran: the project owner deferred TPC-H, SSB and TPC-DS.
